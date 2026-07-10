# Design Document: finops-go-backend

## Overview

The `finops-go-backend` is a Go REST API that sits between an AWS Athena view layer
(9 validated views in the `cur_sandbox` Glue database) and a frontend UI. It exposes
JSON endpoints for cost trends, RI/SP commitment analytics, and fleet inventory by
delegating every query through a strict layered architecture: HTTP handler → service →
repository → Athena SDK. The project is split into two sibling folders: `finops-go-backend/`
(the runnable service) and `learn-go-backend/` (concept-by-concept Go backend lessons tied
to the code being built).

The design is opinionated about Go idioms: interfaces everywhere for testability, `context.Context`
propagated from the HTTP request down to every AWS SDK call, no global state, and table-driven
tests as the standard test pattern. Every architectural decision below traces directly back to
the FinOps domain constraints (Athena async execution, partition pruning, multi-account data).

---

## Architecture

### System Context

```mermaid
graph TD
    FE["Frontend UI\n(browser)"]
    GW["(optional) API Gateway / LB"]
    BE["finops-go-backend\n(Go HTTP server :8080)"]
    ATH["AWS Athena\n(cur_sandbox workgroup)"]
    S3["S3 Data Lake\ns3://cur-report-sbx/"]
    GLUE["AWS Glue\nData Catalog"]

    FE -->|"HTTP JSON"| GW
    GW -->|"HTTP JSON"| BE
    BE -->|"StartQueryExecution\nGetQueryExecution\nGetQueryResults"| ATH
    ATH -->|"reads partitioned Parquet"| S3
    ATH -->|"resolves views"| GLUE
    S3 -->|"query results"| ATH
```

### Layer Architecture

```mermaid
graph LR
    subgraph "finops-go-backend/internal"
        H["handler/\n(http.HandlerFunc)"]
        S["service/\n(business logic,\nSQL construction)"]
        R["repository/\n(Athena SDK,\nasync polling)"]
        C["config/\n(env vars → Config struct)"]
        M["model/\n(domain structs)"]
    end

    Router["cmd/server/main.go\n(router wiring,\nmiddleware stack)"]
    SDK["AWS SDK v2\nAthena client"]

    Router --> H
    H --> S
    S --> R
    R --> SDK
    C --> Router
    M --> H
    M --> S
    M --> R
```

### Request Lifecycle

```mermaid
sequenceDiagram
    participant Browser
    participant Router as net/http Router
    participant MW as Middleware Stack
    participant Handler
    participant Service
    participant Repo as AthenaRepository
    participant Athena as AWS Athena API

    Browser->>Router: GET /api/v1/costs/daily?billing_period_start=2025-04&billing_period_end=2025-06
    Router->>MW: CORS → RequestID → Logger → Timeout(30s)
    MW->>Handler: ServeHTTP(w, r)
    Handler->>Handler: validate query params
    Handler->>Service: GetDailyCosts(ctx, DailyCostParams{BillingPeriodStart:"2025-04", BillingPeriodEnd:"2025-06", ...})
    Service->>Service: buildBillingPeriodRange → ["2025-04","2025-05","2025-06"]
    Service->>Service: build SQL with WHERE billing_period IN ('2025-04','2025-05','2025-06')
    Service->>Repo: RunQuery(ctx, sql)
    Repo->>Athena: StartQueryExecution(sql, workgroup, outputBucket)
    Athena-->>Repo: QueryExecutionId
    loop poll until SUCCEEDED | FAILED | ctx.Done()
        Repo->>Athena: GetQueryExecution(id)
        Athena-->>Repo: status
    end
    Repo->>Athena: GetQueryResults(id)
    Athena-->>Repo: ResultSet (rows + column metadata)
    Repo-->>Service: []map[string]string
    Service-->>Service: parse rows → []DailyCostRow
    Service-->>Handler: []DailyCostRow, nil
    Handler-->>Browser: 200 JSON array
```

---

## Workspace Structure

```
mars-finops/
├── finops-go-backend/          ← runnable Go service
│   ├── cmd/
│   │   └── server/
│   │       └── main.go         ← entry point: wires config, router, server
│   ├── internal/
│   │   ├── config/
│   │   │   └── config.go       ← Config struct, LoadFromEnv()
│   │   ├── handler/
│   │   │   ├── health.go
│   │   │   ├── costs.go        ← daily, top-services, wow, mom
│   │   │   ├── commitments.go  ← ri-coverage, sp-coverage, sp-inventory
│   │   │   ├── fleet.go
│   │   │   └── middleware.go   ← CORS, request-id, logger, timeout
│   │   ├── service/
│   │   │   ├── costs.go
│   │   │   ├── commitments.go
│   │   │   └── fleet.go
│   │   ├── repository/
│   │   │   └── athena.go       ← AthenaRepository, polling loop
│   │   └── model/
│   │       ├── costs.go        ← DailyCostRow, TopServiceRow, WoWRow, MoMRow
│   │       ├── commitments.go  ← RICoverageRow, SPCoverageRow, SPInventoryRow
│   │       └── fleet.go        ← FleetRow
│   ├── go.mod
│   └── go.sum
│
└── learn-go-backend/           ← concept-by-concept learning folder
    ├── 01-http-basics/
    │   └── README.md           ← net/http, ListenAndServe, HandlerFunc
    ├── 02-routing/
    │   └── README.md           ← path routing, method dispatch, ServeMux patterns
    ├── 03-handlers/
    │   └── README.md           ← request parsing, JSON encoding, error responses
    ├── 04-service-repository/
    │   └── README.md           ← layered architecture, interfaces, dependency injection
    └── 05-athena-async/
        └── README.md           ← async query execution, polling, context cancellation
```

---

## Components and Interfaces

### Component 1: Config (`internal/config`)

**Purpose**: Load all runtime configuration from environment variables at startup and expose
a single immutable `Config` value through the dependency chain.

**Interface**:
```go
// Config holds all runtime configuration. Passed by value; no global state.
type Config struct {
    AWSRegion           string        // AWS_REGION (required)
    AthenaDatabase      string        // ATHENA_DATABASE (default: "cur_sandbox")
    AthenaWorkgroup     string        // ATHENA_WORKGROUP (required)
    AthenaOutputBucket  string        // ATHENA_OUTPUT_BUCKET (default: "s3://cur-report-sbx/athena-query-results/")
    ServerPort          string        // PORT (default: "8080")
    QueryTimeout        time.Duration // QUERY_TIMEOUT_SECONDS (default: 30s)
    CORSAllowedOrigins  []string      // CORS_ALLOWED_ORIGINS (default: ["*"])
}

// LoadFromEnv reads environment variables and returns a validated Config.
// Returns an error if any required variable is missing.
func LoadFromEnv() (Config, error)
```

**Responsibilities**:
- Validate required env vars at startup (fail fast before any request)
- Apply defaults for optional vars
- Parse composite values (comma-separated origins, duration strings)
- No I/O other than `os.Getenv`; fully testable without mocks

### Component 2: Repository (`internal/repository`)

**Purpose**: Own every Athena SDK interaction. Accept SQL strings, execute them asynchronously,
poll for completion, and return raw rows. Nothing above this layer touches the AWS SDK.

**Interface**:
```go
// QueryRunner is the interface the service layer depends on.
// Defined here so handlers/services never import the concrete type.
type QueryRunner interface {
    RunQuery(ctx context.Context, sql string) ([]map[string]string, error)
}

// AthenaRepository implements QueryRunner using AWS SDK v2.
type AthenaRepository struct {
    client         AthenaSdkClient  // interface wrapping athena.Client for testability
    database       string
    workgroup      string
    outputBucket   string
    pollInterval   time.Duration    // base polling interval (default: 500ms)
    maxPollBackoff time.Duration    // max backoff cap (default: 5s)
}

// AthenaSdkClient is a minimal interface over the AWS Athena client,
// so tests can inject a fake without starting real AWS calls.
type AthenaSdkClient interface {
    StartQueryExecution(ctx context.Context, in *athena.StartQueryExecutionInput, ...) (*athena.StartQueryExecutionOutput, error)
    GetQueryExecution(ctx context.Context, in *athena.GetQueryExecutionInput, ...)    (*athena.GetQueryExecutionOutput, error)
    GetQueryResults(ctx context.Context, in *athena.GetQueryResultsInput, ...)        (*athena.GetQueryResultsOutput, error)
}

func NewAthenaRepository(client AthenaSdkClient, cfg config.Config) *AthenaRepository

// RunQuery is the single public method. It blocks until the query
// succeeds, fails, or ctx is cancelled.
func (r *AthenaRepository) RunQuery(ctx context.Context, sql string) ([]map[string]string, error)
```

**Responsibilities**:
- `StartQueryExecution` with `Database`, `WorkGroup`, and `OutputLocation` always set
- Poll `GetQueryExecution` with exponential backoff (500ms → 5s cap)
- Detect `ctx.Done()` on every poll tick — no goroutine leaks
- Parse `GetQueryResults` column metadata + rows → `[]map[string]string`
- Return typed errors (`QueryFailedError`, `QueryCancelledError`) for upstream handling

### Component 3: Service (`internal/service`)

**Purpose**: Contain all business logic — which view to query, how to construct SQL safely,
pagination, and row-to-struct conversion. Services know about domain concepts (billing periods,
source_env allowlists); the repository knows only SQL strings.

**Interface**:
```go
// CostService handles cost-related endpoints.
type CostService struct {
    repo repository.QueryRunner
}

func NewCostService(repo repository.QueryRunner) *CostService

func (s *CostService) GetDailyCosts(ctx context.Context, p DailyCostParams)   ([]model.DailyCostRow, error)
func (s *CostService) GetTopServices(ctx context.Context, p TopServiceParams) ([]model.TopServiceRow, error)
func (s *CostService) GetWoW(ctx context.Context, p WoWParams)                ([]model.WoWRow, error)
func (s *CostService) GetMoM(ctx context.Context, p MoMParams)                ([]model.MoMRow, error)

// CommitmentService handles RI/SP commitment endpoints.
type CommitmentService struct {
    repo repository.QueryRunner
}

func NewCommitmentService(repo repository.QueryRunner) *CommitmentService

func (s *CommitmentService) GetRICoverage(ctx context.Context, p RICoverageParams)   ([]model.RICoverageRow, error)
func (s *CommitmentService) GetSPCoverage(ctx context.Context, p SPCoverageParams)   ([]model.SPCoverageRow, error)
func (s *CommitmentService) GetSPInventory(ctx context.Context, p SPInventoryParams) ([]model.SPInventoryRow, error)

// FleetService handles fleet inventory endpoints.
type FleetService struct {
    repo repository.QueryRunner
}

func NewFleetService(repo repository.QueryRunner) *FleetService

func (s *FleetService) GetRunningFleet(ctx context.Context, p FleetParams) ([]model.FleetRow, error)
```

**Responsibilities**:
- Build parameterized SQL using a `SQLBuilder` helper (safe string construction, never raw user input)
- Validate `source_env` against a compile-time allowlist before appending to SQL
- Convert `[]map[string]string` rows to typed model structs (handle NULL → `*float64`)
- Apply `LIMIT` clauses only for validated integer parameters

### Component 4: Handler (`internal/handler`)

**Purpose**: Parse HTTP requests, call the appropriate service method, and write JSON responses.
Handlers own the HTTP contract; they have zero business logic. Every handler follows the same
three-step pattern: validate → call service → encode response.

**Interface**:
```go
// CostHandler wires HTTP routes to CostService methods.
type CostHandler struct {
    svc *service.CostService
}

func NewCostHandler(svc *service.CostService) *CostHandler

// Each method satisfies http.HandlerFunc signature.
func (h *CostHandler) DailyCosts(w http.ResponseWriter, r *http.Request)
func (h *CostHandler) TopServices(w http.ResponseWriter, r *http.Request)
func (h *CostHandler) WoW(w http.ResponseWriter, r *http.Request)
func (h *CostHandler) MoM(w http.ResponseWriter, r *http.Request)

// CommitmentHandler wires HTTP routes to CommitmentService.
type CommitmentHandler struct {
    svc *service.CommitmentService
}

func NewCommitmentHandler(svc *service.CommitmentService) *CommitmentHandler

func (h *CommitmentHandler) RICoverage(w http.ResponseWriter, r *http.Request)
func (h *CommitmentHandler) SPCoverage(w http.ResponseWriter, r *http.Request)
func (h *CommitmentHandler) SPInventory(w http.ResponseWriter, r *http.Request)

// FleetHandler wires HTTP routes to FleetService.
type FleetHandler struct {
    svc *service.FleetService
}

func NewFleetHandler(svc *service.FleetService) *FleetHandler

func (h *FleetHandler) RunningFleet(w http.ResponseWriter, r *http.Request)

// Health is a standalone handler, no service dependency.
func Health(w http.ResponseWriter, r *http.Request)

// Helper used by every handler to write JSON responses consistently.
func writeJSON(w http.ResponseWriter, status int, v any)
func writeError(w http.ResponseWriter, status int, msg string)
```

**Responsibilities**:
- Parse and validate query parameters (billing_period regex, limit range, source_env allowlist)
- Return HTTP 400 for invalid input before any service call
- Return HTTP 502 for Athena errors; HTTP 200 with `[]` for zero rows
- Set `Content-Type: application/json` on every response
- Never construct SQL or know about Athena

### Component 5: Middleware (`internal/handler/middleware.go`)

**Purpose**: Apply cross-cutting concerns (CORS, request tracing, logging, timeouts) as a
composable middleware chain wired once in `main.go`.

**Interface**:
```go
// Middleware is the standard adapter type: wraps one handler with another.
type Middleware func(http.Handler) http.Handler

// Chain applies middlewares in order (outermost first).
func Chain(h http.Handler, middlewares ...Middleware) http.Handler

// Specific middleware constructors:
func CORS(allowedOrigins []string) Middleware          // sets Access-Control-* headers
func RequestID() Middleware                             // injects X-Request-ID into ctx + response
func Logger(logger *slog.Logger) Middleware             // logs method, path, status, duration_ms
func Timeout(d time.Duration) Middleware                // wraps request ctx with WithTimeout
```

**Responsibilities**:
- CORS: set allow-origin from config allowlist; handle preflight OPTIONS
- RequestID: generate UUID v4 per request; attach to `slog` context for log correlation
- Logger: wrap `http.ResponseWriter` to capture status code after handler returns
- Timeout: call `context.WithTimeout(r.Context(), d)` and replace `r` before passing down

---

## Data Models

### Cost Domain (`internal/model/costs.go`)

```go
// DailyCostRow maps to v_cost_daily: one row per (account, service, day).
type DailyCostRow struct {
    AccountID   string  `json:"account_id"`
    ServiceName string  `json:"service_name"`
    UsageDate   string  `json:"usage_date"`   // YYYY-MM-DD
    BilledCost  float64 `json:"billed_cost"`
    EffCost     float64 `json:"effective_cost"`
    ListCost    float64 `json:"list_cost"`
}

// TopServiceRow maps to v_top_services: cost per (account, service, month).
type TopServiceRow struct {
    AccountID    string  `json:"account_id"`
    ServiceName  string  `json:"service_name"`
    BillingMonth string  `json:"billing_month"` // YYYY-MM
    EffCost      float64 `json:"effective_cost"`
}

// WoWRow maps to v_cost_wow. GrowthPct is nullable (new/removed services).
type WoWRow struct {
    ServiceName      string   `json:"service_name"`
    CurrentWeekCost  float64  `json:"current_week_cost"`
    PriorWeekCost    float64  `json:"prior_week_cost"`
    DeltaCost        float64  `json:"delta_cost"`
    GrowthPct        *float64 `json:"growth_pct"`   // null for new/removed
    Label            *string  `json:"label"`         // "new", "removed", or null
}

// MoMRow maps to v_cost_mom. Same nullable pattern as WoWRow.
type MoMRow struct {
    ServiceName       string   `json:"service_name"`
    CurrentMonthCost  float64  `json:"current_month_cost"`
    PriorMonthCost    float64  `json:"prior_month_cost"`
    DeltaCost         float64  `json:"delta_cost"`
    GrowthPct         *float64 `json:"growth_pct"`
    Label             *string  `json:"label"`
}
```

### Commitments Domain (`internal/model/commitments.go`)

```go
// RICoverageRow maps to v_ri_coverage.
// CoveragePct is *float64 because it is NULL when demand_nu = 0.
type RICoverageRow struct {
    DbEngine                  string   `json:"db_engine"`
    InstanceFamily            string   `json:"instance_family"`
    Region                    string   `json:"region"`
    DemandNU                  float64  `json:"demand_nu"`
    CoveredNU                 float64  `json:"covered_nu"`
    CoveragePct               *float64 `json:"coverage_pct"`
    RecommendedUnitsToReserve float64  `json:"recommended_units_to_reserve"`
}

// SPCoverageRow maps to v_sp_coverage: account-level SP coverage.
type SPCoverageRow struct {
    AccountID              string  `json:"account_id"`
    CoveragePct            float64 `json:"coverage_pct"`
    RealizedSavingsDollars float64 `json:"realized_savings_dollars"`
    RealizedSavingsPct     float64 `json:"realized_savings_pct"`
    UpfrontFee             float64 `json:"upfront_fee"`
}

// SPInventoryRow maps to v_sp_inventory: per-SP utilization + status.
type SPInventoryRow struct {
    SpArn          string  `json:"sp_arn"`
    UtilizationPct float64 `json:"utilization_pct"`
    DaysRemaining  int     `json:"days_remaining"`
    Status         string  `json:"status"` // "active" | "expired" | "future"
}
```

### Fleet Domain (`internal/model/fleet.go`)

```go
// FleetRow maps to v_running_fleet: running RDS/OpenSearch instance inventory.
type FleetRow struct {
    ServiceName   string `json:"service_name"`
    InstanceType  string `json:"instance_type"`
    Region        string `json:"region"`
    ResourceCount int    `json:"resource_count"`
    UsageType     string `json:"usage_type"` // "Usage" | "DiscountedUsage"
}
```

### Request Param Structs (used by service layer)

```go
// Cost-domain params use billing period ranges (multi-month support).
type DailyCostParams struct {
    BillingPeriodStart string  // required, YYYY-MM; handler-validated
    BillingPeriodEnd   string  // required, YYYY-MM; defaults to BillingPeriodStart; handler-validated
    SourceEnv          string  // optional, validated against allowlist
}

type TopServiceParams struct {
    BillingPeriodStart string  // required, YYYY-MM
    BillingPeriodEnd   string  // required, YYYY-MM; defaults to BillingPeriodStart
    Limit              int     // 0 = no limit; 1-100 validated range
}

type WoWParams struct {
    BillingPeriodStart string  // required, YYYY-MM
    BillingPeriodEnd   string  // required, YYYY-MM; defaults to BillingPeriodStart
}

type MoMParams struct {
    BillingPeriodStart string  // required, YYYY-MM
    BillingPeriodEnd   string  // required, YYYY-MM; defaults to BillingPeriodStart
}

// Commitment and fleet params retain single-month billing_period.
type RICoverageParams  struct { BillingPeriod string }
type SPCoverageParams  struct { BillingPeriod string }
type SPInventoryParams struct { BillingPeriod string }
type FleetParams       struct { BillingPeriod string }
```

---

## Algorithmic Pseudocode

### Athena Async Polling (Core Repository Algorithm)

This is the most important algorithm in the system. Every endpoint goes through it. Understanding
it unlocks the entire backend.

```go
// RunQuery submits sql to Athena, polls until done, and returns rows.
// This is the heart of the repository layer.
func (r *AthenaRepository) RunQuery(ctx context.Context, sql string) ([]map[string]string, error) {
    // PRECONDITION: ctx is not already cancelled
    // PRECONDITION: sql is a valid Athena SQL string (caller's responsibility)

    // Step 1: Submit the query. Athena immediately returns an execution ID.
    // The query runs asynchronously — we do NOT have results yet.
    startOut, err := r.client.StartQueryExecution(ctx, &athena.StartQueryExecutionInput{
        QueryString: &sql,
        QueryExecutionContext: &types.QueryExecutionContext{
            Database: &r.database,
        },
        WorkGroup: &r.workgroup,
        ResultConfiguration: &types.ResultConfiguration{
            OutputLocation: &r.outputBucket,
        },
    })
    if err != nil {
        return nil, fmt.Errorf("start query: %w", err)
    }
    execID := *startOut.QueryExecutionId

    // Step 2: Poll until terminal state.
    // LOOP INVARIANT: execID identifies a query whose current state is non-terminal
    //                 (QUEUED or RUNNING) on every iteration entry.
    backoff := r.pollInterval // starts at 500ms
    for {
        select {
        case <-ctx.Done():
            // Context cancelled (client disconnect, timeout, test teardown).
            // Log warning, return — no goroutines remain after this return.
            return nil, fmt.Errorf("query %s cancelled: %w", execID, ctx.Err())

        case <-time.After(backoff):
            // Grow backoff exponentially, capped at maxPollBackoff (5s).
            backoff = min(backoff*2, r.maxPollBackoff)
        }

        statusOut, err := r.client.GetQueryExecution(ctx, &athena.GetQueryExecutionInput{
            QueryExecutionId: &execID,
        })
        if err != nil {
            return nil, fmt.Errorf("get query execution %s: %w", execID, err)
        }

        state := statusOut.QueryExecution.Status.State
        switch state {
        case types.QueryExecutionStateSucceeded:
            // Terminal: proceed to fetch results.
            goto fetchResults

        case types.QueryExecutionStateFailed, types.QueryExecutionStateCancelled:
            reason := aws.ToString(statusOut.QueryExecution.Status.StateChangeReason)
            return nil, &QueryFailedError{ExecID: execID, Reason: reason, State: string(state)}

        // QUEUED or RUNNING: continue polling loop.
        }
    }

fetchResults:
    // Step 3: Page through results. Athena paginates at ~1000 rows per page.
    // POSTCONDITION: all rows collected, no partial result sets.
    var rows []map[string]string
    var nextToken *string
    firstPage := true

    for {
        resultsOut, err := r.client.GetQueryResults(ctx, &athena.GetQueryResultsInput{
            QueryExecutionId: &execID,
            NextToken:        nextToken,
        })
        if err != nil {
            return nil, fmt.Errorf("get query results %s: %w", execID, err)
        }

        // First page row[0] is the column header row — skip it.
        resultRows := resultsOut.ResultSet.Rows
        colNames := extractColumnNames(resultsOut.ResultSet.ResultSetMetadata)

        start := 0
        if firstPage {
            start = 1 // skip header
            firstPage = false
        }
        for _, row := range resultRows[start:] {
            rows = append(rows, zipColumnsToRow(colNames, row.Data))
        }

        if resultsOut.NextToken == nil {
            break
        }
        nextToken = resultsOut.NextToken
    }

    return rows, nil
    // POSTCONDITION: len(rows) >= 0; each map key is a column name from the view
}
```

### SQL Builder Pattern (Service Layer)

Athena does not support prepared statements or query parameters — it executes raw SQL strings.
The safety strategy is: only inject values that have been validated against a compile-time allowlist
or a strict regex. Never interpolate raw user input.

```go
// billingPeriodRE is the only regex used for validation. Compiled once at package init.
var billingPeriodRE = regexp.MustCompile(`^\d{4}-\d{2}$`)

// sourceEnvAllowlist is the compile-time list of valid source_env values.
// Any value not in this set is rejected at the handler layer before reaching the service.
var sourceEnvAllowlist = map[string]bool{
    "sandbox":            true,
    "aws_lower_env":      true,
    "maximus_pcf_tools":  true,
    "mahc":               true,
    "fhk_non_prod":       true,
    "perf_testing":       true,
}

// buildBillingPeriodRange generates the ordered inclusive list of YYYY-MM strings
// from start to end. Both inputs must already match billingPeriodRE (handler-validated).
// Each generated month is individually validated against billingPeriodRE before inclusion.
// PRECONDITION: start and end both match billingPeriodRE; end >= start
// POSTCONDITION: len(result) == months_between(start, end) + 1; result[0] == start; result[last] == end
func buildBillingPeriodRange(start, end string) ([]string, error) {
    // parse "YYYY-MM" into year+month integers
    // increment month-by-month, formatting back to "YYYY-MM", validating each
    // handles year boundary: month 12 → month 1 of next year
}

// buildDailyCostSQL constructs the SQL for v_cost_daily.
// PRECONDITION: params.BillingPeriodStart and BillingPeriodEnd are handler-validated
// PRECONDITION: params.SourceEnv is "" or in sourceEnvAllowlist (validated by handler)
// POSTCONDITION: returned SQL contains WHERE billing_period IN (...) with all months in range
func buildDailyCostSQL(params DailyCostParams) (string, error) {
    months, err := buildBillingPeriodRange(params.BillingPeriodStart, params.BillingPeriodEnd)
    if err != nil {
        return "", err
    }
    // Format each month as a quoted SQL string literal; join with commas.
    quoted := make([]string, len(months))
    for i, m := range months {
        quoted[i] = fmt.Sprintf("'%s'", m) // safe: each m was validated against billingPeriodRE
    }
    q := fmt.Sprintf(
        `SELECT account_id, service_name, usage_date,
                billed_cost, effective_cost, list_cost
         FROM v_cost_daily
         WHERE billing_period IN (%s)`,
        strings.Join(quoted, ", "),
    )
    // Optional source_env filter — safe: validated against allowlist above.
    if params.SourceEnv != "" {
        q += fmt.Sprintf(` AND source_env = '%s'`, params.SourceEnv)
    }
    q += ` ORDER BY usage_date, account_id, service_name`
    return q, nil
}
```

### Handler Three-Step Pattern

Every handler in the system follows the same three-step structure. Learn it once, apply it
everywhere.

```go
// DailyCosts handles GET /api/v1/costs/daily
// Step 1: Validate  →  Step 2: Call service  →  Step 3: Encode response
func (h *CostHandler) DailyCosts(w http.ResponseWriter, r *http.Request) {
    // ── Step 1: Validate inputs ──────────────────────────────────────────
    bpStart := r.URL.Query().Get("billing_period_start")
    if !billingPeriodRE.MatchString(bpStart) {
        writeError(w, http.StatusBadRequest,
            "billing_period_start is required and must match YYYY-MM")
        return
    }

    bpEnd := r.URL.Query().Get("billing_period_end")
    if bpEnd == "" {
        bpEnd = bpStart // default: single-month query
    } else if !billingPeriodRE.MatchString(bpEnd) {
        writeError(w, http.StatusBadRequest, "billing_period_end must match YYYY-MM")
        return
    }

    if bpEnd < bpStart { // lexicographic comparison is correct for YYYY-MM
        writeError(w, http.StatusBadRequest,
            "billing_period_end must be greater than or equal to billing_period_start")
        return
    }

    // Range length check: reject if > 12 months.
    if monthsBetween(bpStart, bpEnd) > 12 {
        writeError(w, http.StatusBadRequest,
            "billing period range must not exceed 12 months")
        return
    }

    env := r.URL.Query().Get("source_env")
    if env != "" && !sourceEnvAllowlist[env] {
        writeError(w, http.StatusBadRequest,
            fmt.Sprintf("source_env %q is not a recognised environment", env))
        return
    }

    // ── Step 2: Call service (no AWS SDK knowledge here) ─────────────────
    rows, err := h.svc.GetDailyCosts(r.Context(), DailyCostParams{
        BillingPeriodStart: bpStart,
        BillingPeriodEnd:   bpEnd,
        SourceEnv:          env,
    })
    if err != nil {
        // Log at ERROR level; return upstream-safe message to client.
        slog.ErrorContext(r.Context(), "daily costs query failed", "error", err)
        writeError(w, http.StatusBadGateway, "upstream query failed")
        return
    }

    // ── Step 3: Encode response ───────────────────────────────────────────
    // Even zero rows → 200 with [] (not 404).
    if rows == nil {
        rows = []model.DailyCostRow{} // ensures JSON "[]" not "null"
    }
    writeJSON(w, http.StatusOK, rows)
}
```

### Row Parsing: map[string]string → Typed Struct

```go
// parseDailyCostRows converts raw Athena rows into typed structs.
// Athena returns every value as a string, including numbers and NULLs.
// PRECONDITION: rows came from v_cost_daily (column names are known)
// POSTCONDITION: every returned DailyCostRow has valid numeric fields (0.0 on parse error)
func parseDailyCostRows(rows []map[string]string) []model.DailyCostRow {
    result := make([]model.DailyCostRow, 0, len(rows))
    for _, row := range rows {
        result = append(result, model.DailyCostRow{
            AccountID:   row["account_id"],
            ServiceName: row["service_name"],
            UsageDate:   row["usage_date"],
            BilledCost:  parseFloat(row["billed_cost"]),
            EffCost:     parseFloat(row["effective_cost"]),
            ListCost:    parseFloat(row["list_cost"]),
        })
    }
    return result
}

// parseFloat converts an Athena string value to float64.
// Empty string or NULL becomes 0.0. Never panics.
func parseFloat(s string) float64 {
    if s == "" {
        return 0.0
    }
    f, _ := strconv.ParseFloat(s, 64)
    return f
}

// parseNullableFloat converts a potentially-NULL Athena string to *float64.
// Empty string or NULL becomes nil (serialises as JSON null).
func parseNullableFloat(s string) *float64 {
    if s == "" {
        return nil
    }
    f, err := strconv.ParseFloat(s, 64)
    if err != nil {
        return nil
    }
    return &f
}
```

### Router and Dependency Wiring (`cmd/server/main.go`)

```go
func main() {
    // 1. Load config — exits immediately on missing required vars.
    cfg, err := config.LoadFromEnv()
    if err != nil {
        slog.Error("configuration error", "error", err)
        os.Exit(1)
    }

    // 2. Build AWS SDK client (reads AWS_REGION, picks up credentials from
    //    environment / instance profile / ~/.aws automatically).
    awsCfg, err := awsconfig.LoadDefaultConfig(context.Background(),
        awsconfig.WithRegion(cfg.AWSRegion),
    )
    if err != nil {
        slog.Error("AWS config error", "error", err)
        os.Exit(1)
    }
    athenaClient := athena.NewFromConfig(awsCfg)

    // 3. Wire dependency graph (bottom-up: repo → service → handler).
    repo := repository.NewAthenaRepository(athenaClient, cfg)

    costSvc := service.NewCostService(repo)
    commitSvc := service.NewCommitmentService(repo)
    fleetSvc := service.NewFleetService(repo)

    costH := handler.NewCostHandler(costSvc)
    commitH := handler.NewCommitmentHandler(commitSvc)
    fleetH := handler.NewFleetHandler(fleetSvc)

    // 4. Register routes on a plain net/http ServeMux.
    mux := http.NewServeMux()
    mux.HandleFunc("GET /healthz",                              handler.Health)
    mux.HandleFunc("GET /api/v1/costs/daily",                   costH.DailyCosts)
    mux.HandleFunc("GET /api/v1/costs/top-services",            costH.TopServices)
    mux.HandleFunc("GET /api/v1/costs/wow",                     costH.WoW)
    mux.HandleFunc("GET /api/v1/costs/mom",                     costH.MoM)
    mux.HandleFunc("GET /api/v1/commitments/ri-coverage",       commitH.RICoverage)
    mux.HandleFunc("GET /api/v1/commitments/sp-coverage",       commitH.SPCoverage)
    mux.HandleFunc("GET /api/v1/commitments/sp-inventory",      commitH.SPInventory)
    mux.HandleFunc("GET /api/v1/fleet",                         fleetH.RunningFleet)

    // 5. Wrap mux with middleware chain (applied outermost-first).
    logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
    h := handler.Chain(mux,
        handler.CORS(cfg.CORSAllowedOrigins),
        handler.RequestID(),
        handler.Logger(logger),
        handler.Timeout(cfg.QueryTimeout),
    )

    // 6. Start server.
    addr := ":" + cfg.ServerPort
    slog.Info("server starting", "addr", addr)
    if err := http.ListenAndServe(addr, h); err != nil {
        slog.Error("server error", "error", err)
        os.Exit(1)
    }
}
```

---

## Error Handling

### Error Types

```go
// QueryFailedError is returned when Athena reports FAILED or CANCELLED state.
type QueryFailedError struct {
    ExecID string
    State  string // "FAILED" | "CANCELLED"
    Reason string // Athena StateChangeReason
}
func (e *QueryFailedError) Error() string {
    return fmt.Sprintf("athena query %s %s: %s", e.ExecID, e.State, e.Reason)
}

// ValidationError is returned by handlers for bad request parameters.
// It is not a service/repository error — it lives in the handler layer only.
type ValidationError struct {
    Field   string
    Message string
}
func (e *ValidationError) Error() string {
    return fmt.Sprintf("validation error for %s: %s", e.Field, e.Message)
}
```

### Error Scenario Matrix

| Scenario | Where detected | HTTP status | Log level | Client body |
|---|---|---|---|---|
| Missing `billing_period` | Handler | 400 | DEBUG | `{"error":"billing_period is required..."}` |
| Invalid `billing_period` format | Handler | 400 | DEBUG | `{"error":"billing_period must match YYYY-MM"}` |
| Invalid `source_env` value | Handler | 400 | DEBUG | `{"error":"source_env \"xyz\" is not recognised"}` |
| `limit` out of range | Handler | 400 | DEBUG | `{"error":"limit must be 1-100"}` |
| Athena query FAILED | Repository | 502 | ERROR | `{"error":"upstream query failed"}` |
| Athena CANCELLED by AWS | Repository | 502 | ERROR | `{"error":"upstream query failed"}` |
| Context deadline exceeded | Repository | 502 | WARN | `{"error":"upstream query failed"}` |
| Client disconnect (ctx cancelled) | Repository | — (no response) | WARN | — |
| AWS SDK credential error | Repository | 502 | ERROR | `{"error":"upstream query failed"}` |
| Zero rows returned | Service | 200 | — | `[]` |

**Design rule**: Never leak internal error details (Athena execution IDs, SQL snippets,
AWS account IDs) to the HTTP response body. Log them server-side. Return generic upstream
error messages to the client.

---

## Testing Strategy

### Unit Testing Approach

Every layer is tested in isolation by injecting fakes through interfaces.

```go
// Testing the service layer: inject a fake QueryRunner.
type fakeQueryRunner struct {
    rows []map[string]string
    err  error
}
func (f *fakeQueryRunner) RunQuery(_ context.Context, _ string) ([]map[string]string, error) {
    return f.rows, f.err
}

func TestGetDailyCosts_ReturnsRows(t *testing.T) {
    fake := &fakeQueryRunner{rows: []map[string]string{
        {"account_id": "187696733691", "service_name": "Amazon RDS",
         "usage_date": "2025-06-01", "billed_cost": "120.50",
         "effective_cost": "110.25", "list_cost": "135.00"},
    }}
    svc := service.NewCostService(fake)
    rows, err := svc.GetDailyCosts(context.Background(), DailyCostParams{BillingPeriod: "2025-06"})
    if err != nil { t.Fatalf("unexpected error: %v", err) }
    if len(rows) != 1 { t.Fatalf("expected 1 row, got %d", len(rows)) }
    if rows[0].EffCost != 110.25 { t.Errorf("unexpected effective_cost: %f", rows[0].EffCost) }
}
```

### Table-Driven Test Pattern (project standard)

```go
func TestBillingPeriodValidation(t *testing.T) {
    tests := []struct {
        name  string
        input string
        valid bool
    }{
        {"valid period",       "2025-06",    true},
        {"valid period jan",   "2025-01",    true},
        {"missing hyphen",     "202506",     false},
        {"wrong separator",    "2025/06",    false},
        {"partial year",       "25-06",      false},
        {"with day",           "2025-06-01", false},
        {"empty string",       "",           false},
        {"month 13",           "2025-13",    false}, // regex passes; semantic check needed
    }
    for _, tt := range tests {
        t.Run(tt.name, func(t *testing.T) {
            got := billingPeriodRE.MatchString(tt.input)
            if got != tt.valid {
                t.Errorf("MatchString(%q) = %v, want %v", tt.input, got, tt.valid)
            }
        })
    }
}
```

### Property-Based Testing Approach

**Property Test Library**: `pgregory.net/rapid` (Go-native, no reflection overhead)

Key properties to verify:

```go
// Property: RunQuery never leaks goroutines when context is cancelled.
// Verified by running go test with -count=100 and goleak detector.
func TestRunQuery_NeverLeaksOnContextCancel(t *testing.T) {
    defer goleak.VerifyNone(t)
    rapid.Check(t, func(t *rapid.T) {
        ctx, cancel := context.WithCancel(context.Background())
        // Cancel before or during the poll — both must be leak-free.
        go func() { time.Sleep(time.Duration(rapid.IntRange(0, 10).Draw(t, "ms")) * time.Millisecond); cancel() }()
        repo := newRepoWithSlowFakeClient()
        _, _ = repo.RunQuery(ctx, "SELECT 1")
    })
}

// Property: parseNullableFloat(s) is nil iff s == "".
func TestParseNullableFloat_NilIffEmpty(t *testing.T) {
    rapid.Check(t, func(t *rapid.T) {
        s := rapid.String().Draw(t, "s")
        result := parseNullableFloat(s)
        if s == "" && result != nil {
            t.Fatalf("expected nil for empty string, got %v", *result)
        }
        if s != "" && result == nil {
            // Only nil for non-parseable, which is acceptable — not a property violation.
        }
    })
}
```

### Integration Testing Approach

Integration tests use a real AWS Athena client against the sandbox account. They are gated
behind a build tag so they never run in CI without explicit opt-in:

```go
//go:build integration

func TestAthenaRepository_RealQuery(t *testing.T) {
    // Requires: AWS_REGION, ATHENA_WORKGROUP, ATHENA_OUTPUT_BUCKET set in env.
    // Runs SELECT 1 against Athena to verify connectivity and credentials.
}
```

---

## Correctness Properties

*A property is a characteristic or behavior that should hold true across all valid executions of a system — essentially, a formal statement about what the system should do. Properties serve as the bridge between human-readable specifications and machine-verifiable correctness guarantees.*

These are the invariants the implementation must maintain, expressed as assertions
that hold for all valid inputs:

### Property 1: Partition Pruning

*For any* service method and any valid billing period parameter(s), the SQL string constructed by the service always contains a `WHERE billing_period` predicate that ensures Athena never performs a full table scan across all months and accounts. For cost-domain methods (`GetDailyCosts`, `GetTopServices`, `GetWoW`, `GetMoM`), this predicate is `WHERE billing_period IN ('YYYY-MM', ...)` with the full `billingPeriodRange`. For commitment and fleet methods, this predicate is `WHERE billing_period = 'YYYY-MM'` with the single validated value.

**Validates: Requirements 4.1, 4.4, 4.7, 4.8, 5.1, 5.4, 5.6, 6.1, 13.1, 13.2**

### Property 2: Context Propagation

*For any* HTTP request, the `context.Context` passed to `RunQuery` is derived from `http.Request.Context()` with the Timeout middleware's deadline applied — the same context flows unbroken from the router through the handler, service, and repository to every AWS SDK call.

**Validates: Requirements 12.1, 12.2, 12.3, 12.4**

### Property 3: No Goroutine Leaks

*For any* `RunQuery` call that returns — whether by success, Athena failure, or context cancellation — zero additional goroutines attributable to that call remain running after the function returns. Verified with `goleak.VerifyNone` in tests.

**Validates: Requirements 3.4, 3.5, 18.2**

### Property 4: Polling Termination

*For any* Athena query submitted via `RunQuery`, the polling loop terminates in finite time: either the query reaches a terminal state (SUCCEEDED, FAILED, or CANCELLED), or `ctx.Done()` fires. There is no code path that can loop indefinitely.

**Validates: Requirements 3.3, 3.4**

### Property 5: NULL Fidelity

*For any* Athena result row where a nullable column (e.g., `growth_pct`, `label`, `coverage_pct`) contains an empty string (representing SQL NULL), the parsed model struct serialises that field as JSON `null` via a pointer (`*float64` / `*string`) — never coerced to `0`, `""`, or omitted from the JSON object.

**Validates: Requirements 4.7, 4.8, 5.2**

### Property 6: source_env Injection Safety

*For any* user-supplied `source_env` query parameter value, the SQL strings sent to Athena never contain a `source_env` value that was not first confirmed present in the compile-time `sourceEnvAllowlist`. No user-supplied string reaches Athena SQL without passing allowlist validation at the handler layer.

**Validates: Requirements 7.3, 13.2, 16.1**

### Property 7: billing_period Format Invariant

*For any* user-supplied `billing_period` query parameter value, the SQL strings sent to Athena only contain values that match `^\d{4}-\d{2}$` — validated by regex before SQL construction in every code path. Any non-matching value is rejected at the handler with HTTP 400 before reaching any service method.

**Validates: Requirements 7.1, 7.2, 13.1, 16.2**

### Property 8: Zero Rows Returns Empty Array

*For any* endpoint and any query that returns zero rows, the handler returns HTTP 200 with a JSON body of `[]` — never `null`, `{}`, or a 404 status. `nil` slices returned by services are coerced to empty slices before JSON encoding.

**Validates: Requirements 7.6, 14.3**

### Property 9: Content-Type Consistency

*For any* HTTP request to any handler — whether the response is a 200 success, a 400 validation error, or a 502 upstream error — the `Content-Type: application/json` header is set before the body is written.

**Validates: Requirements 7.7, 14.1**

### Property 10: Config Immutability

*For any* `Config` value returned by `LoadFromEnv`, passing it by value to any function in the dependency chain leaves the original struct unchanged, because the `Config` type contains no pointer, slice, or map fields that would allow mutation through aliases.

**Validates: Requirements 2.4, 2.5**

### Property 11: Billing Period Range Round-Trip

*For any* valid `billing_period_start` and `billing_period_end` values (both matching `^\d{4}-\d{2}$`, with `end >= start` and the range spanning at most 12 months), `buildBillingPeriodRange(start, end)` returns a list where: the first element equals `start`, the last element equals `end`, the length equals the number of calendar months from `start` to `end` inclusive, every element individually matches `^\d{4}-\d{2}$`, and every consecutive pair of elements differs by exactly one calendar month (including across year boundaries). A call with `start == end` returns a single-element list containing exactly `start`.

**Validates: Requirements 21.1, 21.2, 21.3, 21.4, 21.5**

---

## Performance Considerations

- **Partition pruning is mandatory**: Every Athena query MUST include `WHERE billing_period = 'YYYY-MM'`.
  Omitting it causes a full table scan across all months and all 6 accounts — expensive and slow.
  The SQL builder enforces this structurally (billing_period is a required parameter, not optional).

- **Athena query latency**: Expect 2–10 seconds per query. The default per-request timeout is 30s.
  Polling starts at 500ms and backs off to 5s — this avoids hammering the Athena API for fast queries
  while not burning through API rate limits on slow ones.

- **No connection pooling needed**: Athena is a serverless query engine. There is no persistent
  connection to manage; each `StartQueryExecution` is independent.

- **Pagination**: `GetQueryResults` returns at most 1000 rows per page. The repository handles
  pagination transparently. For views like `v_cost_daily` (up to ~180 rows/account/month across
  6 accounts = ~1080 rows), pagination will be needed. The page loop handles this correctly.

- **Response size**: For a typical `v_cost_daily` response (6 accounts × 30 days × ~10 services =
  ~1800 rows × ~6 fields), uncompressed JSON is ~400KB. This is fine for a backend-to-frontend call.
  Add `gzip` middleware if compression is needed later.

---

## Security Considerations

- **SQL injection prevention**: Athena does not support prepared statements. The security control
  is allowlist validation: `billing_period` is regex-validated, `source_env` is checked against
  a compile-time set. User input NEVER reaches Athena without passing one of these gates.

- **AWS credentials**: Never hardcoded. The AWS SDK v2 credential chain picks up credentials from
  environment variables (`AWS_ACCESS_KEY_ID`, etc.), EC2 instance profile, or ECS task role —
  whichever is present. No credential handling in application code.

- **CORS**: In production, `CORS_ALLOWED_ORIGINS` must be set to the specific frontend origin.
  Wildcard `*` is only for local development convenience.

- **Error leakage**: Internal details (Athena execution IDs, AWS account IDs, raw SQL, stack traces)
  are only written to server logs, never to HTTP responses. Clients receive generic error messages.

- **No auth**: This design does not include authentication/authorization. For production, place
  an authenticated API Gateway or ALB in front of this service.

---

## Dependencies

```
github.com/aws/aws-sdk-go-v2                  v1.30.x   AWS SDK core
github.com/aws/aws-sdk-go-v2/config           v1.27.x   credential/region loading
github.com/aws/aws-sdk-go-v2/service/athena   v1.44.x   Athena API client
github.com/aws/aws-sdk-go-v2/aws              v1.30.x   helper utilities (aws.ToString etc.)
pgregory.net/rapid                             v1.1.x    property-based testing (test only)
go.uber.org/goleak                             v1.3.x    goroutine leak detection (test only)
```

Go version: **1.22+** (required for `http.ServeMux` method+path routing syntax `"GET /path"`)

No web framework. No ORM. No database driver. The entire routing layer is `net/http` standard library.
This is intentional — it matches the pedagogical goal of teaching Go idioms at the point of need,
and the stdlib router in Go 1.22 is expressive enough for this API surface.

---

## Learn-Go-Backend Folder Map

Each `learn-go-backend/` module ties directly to a backend component being built:

| Lesson | Concept | Tied to |
|---|---|---|
| `01-http-basics/` | `net/http`, `ListenAndServe`, `HandlerFunc`, `ResponseWriter` | `cmd/server/main.go`, `handler/health.go` |
| `02-routing/` | `ServeMux` method+path syntax (Go 1.22), middleware chain, `Chain()` | `main.go` route registration |
| `03-handlers/` | Request parsing, `url.Query()`, JSON encoding, `writeJSON`/`writeError` | `handler/costs.go` |
| `04-service-repository/` | Layered architecture, interfaces for testability, dependency injection, `context.Context` propagation | `service/`, `repository/` |
| `05-athena-async/` | Async query execution, polling loops, exponential backoff, goroutine leak prevention with `ctx.Done()` | `repository/athena.go` |
