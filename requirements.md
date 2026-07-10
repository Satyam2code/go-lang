# Requirements Document

## Introduction

The `finops-go-backend` is a Go REST API that exposes AWS Athena-backed FinOps analytics data
(cost trends, Reserved Instance coverage, Savings Plan utilization, and fleet inventory) through
9 JSON endpoints. The service follows a strict layered architecture
(handler → service → repository → Athena SDK), uses stdlib-only routing via Go 1.22's
`net/http.ServeMux`, and is paired with a `learn-go-backend/` sibling folder of concept-by-concept
Go lessons. Security controls rely on regex-validated billing period parameters and a compile-time
`source_env` allowlist to prevent SQL injection against AWS Athena.

Cost-domain endpoints (`/costs/daily`, `/costs/top-services`, `/costs/wow`, `/costs/mom`) accept a
billing period range via `billing_period_start` + `billing_period_end` query parameters, enabling
multi-month queries for the frontend UI. Commitment and fleet endpoints accept a single
`billing_period` parameter, as month-level aggregation makes range queries unnecessary there.

---

## Glossary

- **System**: The `finops-go-backend` Go HTTP server process.
- **AthenaRepository**: The concrete repository struct that owns all AWS Athena SDK interactions.
- **AthenaSdkClient**: The interface wrapping `StartQueryExecution`, `GetQueryExecution`, and `GetQueryResults` so tests can inject a fake without real AWS calls.
- **QueryRunner**: The interface (`RunQuery(ctx, sql) ([]map[string]string, error)`) that service layer components depend on.
- **CostService**: The service struct handling cost-related business logic and SQL construction for the cost domain.
- **CommitmentService**: The service struct handling RI/SP commitment business logic and SQL construction.
- **FleetService**: The service struct handling running fleet inventory business logic and SQL construction.
- **CostHandler**: The HTTP handler struct that routes cost-domain HTTP requests to CostService methods.
- **CommitmentHandler**: The HTTP handler struct that routes commitment HTTP requests to CommitmentService methods.
- **FleetHandler**: The HTTP handler struct that routes fleet HTTP requests to FleetService methods.
- **Config**: The immutable configuration struct populated at startup from environment variables.
- **LoadFromEnv**: The function that reads environment variables and returns a validated Config.
- **billingPeriodRE**: The compiled regular expression `^\d{4}-\d{2}$` used to validate any `billing_period`, `billing_period_start`, or `billing_period_end` value.
- **sourceEnvAllowlist**: The compile-time map of valid `source_env` string values: `sandbox`, `aws_lower_env`, `maximus_pcf_tools`, `mahc`, `fhk_non_prod`, and `perf_testing`.
- **Middleware**: A function of type `func(http.Handler) http.Handler` used to wrap handlers with cross-cutting concerns.
- **Chain**: The function that applies a list of Middleware wrappers to a base handler in outermost-first order.
- **QueryFailedError**: The typed error returned when Athena reports a FAILED or CANCELLED query state.
- **ValidationError**: The typed error returned by handlers for invalid request parameters.
- **billing_period**: A required query parameter in `YYYY-MM` format used by commitment and fleet endpoints to prune Athena partitions to a single month.
- **billing_period_start**: The start month of a billing period range query, in `YYYY-MM` format. Required on cost-domain endpoints (`/costs/daily`, `/costs/top-services`, `/costs/wow`, `/costs/mom`).
- **billing_period_end**: The optional end month of a billing period range query, in `YYYY-MM` format. Defaults to the value of `billing_period_start` when absent, producing a single-month query. Used on cost-domain endpoints.
- **billingPeriodRange**: The ordered list of `YYYY-MM` month strings generated from `billing_period_start` to `billing_period_end` inclusive, used to construct a `WHERE billing_period IN (...)` predicate in SQL. Each element individually matches `billingPeriodRE` before inclusion.
- **source_env**: An optional query parameter identifying one of six valid AWS account environments.
- **learn-go-backend**: The sibling folder containing concept-by-concept Go backend lessons tied to the implementation.

---

## Requirements

### Requirement 1: Project Scaffolding

**User Story:** As a developer, I want a well-structured Go workspace, so that I can build, test, and run the FinOps backend service with standard Go tooling.

#### Acceptance Criteria

1. THE System SHALL be organized into two sibling directories within the workspace: `finops-go-backend/` (the runnable service) and `learn-go-backend/` (Go concept lessons).
2. THE `finops-go-backend/` directory SHALL contain a `go.mod` file declaring the module path and specifying Go version 1.22 or higher.
3. THE `finops-go-backend/` directory SHALL contain a `go.sum` file that records the cryptographic checksums of all direct and indirect module dependencies so that builds are reproducible.
4. THE `finops-go-backend/` directory SHALL contain the internal package layout: `cmd/server/main.go`, `internal/config/`, `internal/handler/`, `internal/service/`, `internal/repository/`, and `internal/model/`.
5. THE `learn-go-backend/` directory SHALL contain five lesson subdirectories: `01-http-basics/`, `02-routing/`, `03-handlers/`, `04-service-repository/`, and `05-athena-async/`, each containing a `README.md` file.

---

### Requirement 2: Configuration Layer

**User Story:** As an operator, I want all runtime configuration loaded from environment variables at startup, so that the service fails fast on misconfiguration and never has hardcoded credentials or settings.

#### Acceptance Criteria

1. THE Config SHALL contain the following fields: `AWSRegion` (string), `AthenaDatabase` (string), `AthenaWorkgroup` (string), `AthenaOutputBucket` (string), `ServerPort` (string), `QueryTimeout` (time.Duration), and `CORSAllowedOrigins` ([]string).
2. WHEN `LoadFromEnv` is called and `AWS_REGION` is absent from the environment, THEN THE System SHALL return a non-nil error without populating a Config value.
3. WHEN `LoadFromEnv` is called and `ATHENA_WORKGROUP` is absent from the environment, THEN THE System SHALL return a non-nil error without populating a Config value.
4. WHEN `LoadFromEnv` is called and optional environment variables are absent, THE System SHALL apply the following defaults: `ATHENA_DATABASE` → `"cur_sandbox"`, `ATHENA_OUTPUT_BUCKET` → `"s3://cur-report-sbx/athena-query-results/"`, `PORT` → `"8080"`, `QUERY_TIMEOUT_SECONDS` → `30` (30-second duration), and `CORS_ALLOWED_ORIGINS` → `["*"]`.
5. WHEN `LoadFromEnv` is called and `CORS_ALLOWED_ORIGINS` is set to a non-empty string, THE System SHALL parse the value by splitting on `","` (comma), trimming no surrounding whitespace, and storing the resulting slice as `CORSAllowedOrigins`; a single origin with no comma SHALL produce a one-element slice.
6. THE Config struct SHALL be passed by value through the dependency chain after `LoadFromEnv` returns, with no field mutated after `main()` hands it to the dependency graph.
7. THE `LoadFromEnv` function SHALL perform no I/O other than reading environment variables via `os.Getenv`.

---

### Requirement 3: Repository Layer — Athena Async Execution

**User Story:** As a developer, I want the repository layer to own all Athena SDK interactions with proper async polling and context propagation, so that queries execute reliably without goroutine leaks.

#### Acceptance Criteria

1. THE AthenaRepository SHALL implement the QueryRunner interface, exposing a single `RunQuery(ctx context.Context, sql string) ([]map[string]string, error)` method.
2. THE System SHALL provide a `NewAthenaRepository(client AthenaSdkClient, cfg config.Config) *AthenaRepository` constructor that accepts the AthenaSdkClient interface and a Config value, and returns a fully initialized `*AthenaRepository`.
3. WHEN `RunQuery` is called, THE AthenaRepository SHALL call `StartQueryExecution` with `Database`, `WorkGroup`, and `OutputLocation` always set from the Config values supplied to the constructor.
4. WHEN `StartQueryExecution` returns an error, THE AthenaRepository SHALL return that error wrapped with `fmt.Errorf("start query: %w", err)` and SHALL NOT enter the polling loop.
5. WHEN the Athena query is in QUEUED or RUNNING state, THE AthenaRepository SHALL poll `GetQueryExecution` with exponential backoff starting at 500 ms and capped at 5 s, doubling the interval on each iteration.
6. WHEN the polling loop is active, THE AthenaRepository SHALL evaluate `ctx.Done()` on every iteration so the loop terminates when the context is cancelled or its deadline is exceeded.
7. WHEN `ctx.Done()` fires during polling, THE AthenaRepository SHALL return an error wrapping `ctx.Err()` and leave zero additional goroutines running after the call returns.
8. WHEN `GetQueryExecution` returns an error during polling, THE AthenaRepository SHALL return that error wrapped with `fmt.Errorf("get query execution %s: %w", execID, err)` and terminate the polling loop.
9. WHEN Athena reports SUCCEEDED state, THE AthenaRepository SHALL call `GetQueryResults` and collect all pages by following `NextToken` until it is nil.
10. WHEN `GetQueryResults` returns an error on any page, THE AthenaRepository SHALL return that error wrapped with `fmt.Errorf("get query results %s: %w", execID, err)`.
11. WHEN Athena reports FAILED or CANCELLED state, THE AthenaRepository SHALL return a `*QueryFailedError` containing the execution ID, the string representation of the state, and the `StateChangeReason`.
12. WHEN `GetQueryResults` returns the first page, THE AthenaRepository SHALL skip row index 0 (the column header row) and use it only as the column name source; subsequent pages SHALL NOT skip any rows.
13. THE AthenaRepository SHALL expose an `AthenaSdkClient` interface wrapping `StartQueryExecution`, `GetQueryExecution`, and `GetQueryResults`, so that tests can inject a fake without making real AWS calls.

---

### Requirement 4: Cost Service

**User Story:** As a developer, I want the CostService to build safe SQL and parse Athena results for all cost-domain endpoints, so that cost data is returned correctly to callers across single or multi-month ranges.

#### Acceptance Criteria

1. WHEN `GetDailyCosts` is called, THE CostService SHALL build a SQL query targeting `v_cost_daily` that always includes a `WHERE billing_period IN (<month_list>)` predicate, where `<month_list>` is the `billingPeriodRange` derived from the validated `BillingPeriodStart` and `BillingPeriodEnd` values in `DailyCostParams`.
2. WHEN `GetDailyCosts` is called with a non-empty `SourceEnv` parameter, THE CostService SHALL append an `AND source_env = '<value>'` clause using that value, which the handler layer has already confirmed to be present in `sourceEnvAllowlist`.
3. WHEN `GetDailyCosts` receives rows from the repository, THE CostService SHALL parse each row into a `DailyCostRow` struct with `account_id`, `service_name`, `usage_date`, `billed_cost`, `effective_cost`, and `list_cost` fields populated from the corresponding map keys.
4. WHEN `GetTopServices` is called, THE CostService SHALL build a SQL query targeting `v_top_services` that always includes a `WHERE billing_period IN (<month_list>)` predicate, where `<month_list>` is the `billingPeriodRange` derived from the validated `BillingPeriodStart` and `BillingPeriodEnd` values in `TopServiceParams`.
5. WHEN `GetTopServices` is called with a `Limit` value in the range 1–100, THE CostService SHALL append a `LIMIT <value>` clause to the SQL query; WHEN `Limit` is 0, THE CostService SHALL omit the `LIMIT` clause.
6. WHEN `GetTopServices` receives rows from the repository, THE CostService SHALL parse each row into a `TopServiceRow` struct with `account_id`, `service_name`, `billing_month`, and `effective_cost` fields populated.
7. WHEN `GetWoW` is called, THE CostService SHALL build a SQL query targeting `v_cost_wow` that always includes a `WHERE billing_period IN (<month_list>)` predicate, where `<month_list>` is the `billingPeriodRange` derived from the validated `BillingPeriodStart` and `BillingPeriodEnd` values in `WoWParams`.
8. WHEN `GetMoM` is called, THE CostService SHALL build a SQL query targeting `v_cost_mom` that always includes a `WHERE billing_period IN (<month_list>)` predicate, where `<month_list>` is the `billingPeriodRange` derived from the validated `BillingPeriodStart` and `BillingPeriodEnd` values in `MoMParams`.
9. WHEN a `WoWRow` or `MoMRow` is parsed and the `growth_pct` column value is the empty string (representing SQL NULL from Athena), THE CostService SHALL set the `GrowthPct` field to `nil` so that the field serialises as JSON `null` rather than `0`.
10. WHEN a `WoWRow` or `MoMRow` is parsed and the `label` column value is the empty string (representing SQL NULL from Athena), THE CostService SHALL set the `Label` field to `nil` so that the field serialises as JSON `null` rather than `""`.

---

### Requirement 5: Commitment Service

**User Story:** As a developer, I want the CommitmentService to build safe SQL and parse Athena results for RI and Savings Plan endpoints, so that commitment analytics are returned correctly.

#### Acceptance Criteria

1. WHEN `GetRICoverage` is called, THE CommitmentService SHALL build a SQL query targeting `v_ri_coverage` that always includes a `WHERE billing_period = '<value>'` predicate.
2. WHEN `GetRICoverage` receives rows from the repository, THE CommitmentService SHALL parse each row into an `RICoverageRow` struct with `db_engine`, `instance_family`, `region`, `demand_nu`, `covered_nu`, `coverage_pct`, and `recommended_units_to_reserve` fields populated from the corresponding map keys.
3. WHEN an `RICoverageRow` is parsed and the `coverage_pct` column value is the empty string (representing SQL NULL from Athena), THE CommitmentService SHALL set the `CoveragePct` field to `nil` so that the field serialises as JSON `null`.
4. WHEN `GetSPCoverage` is called, THE CommitmentService SHALL build a SQL query targeting `v_sp_coverage` that always includes a `WHERE billing_period = '<value>'` predicate.
5. WHEN `GetSPCoverage` receives rows from the repository, THE CommitmentService SHALL parse each row into an `SPCoverageRow` struct with `account_id`, `coverage_pct`, `realized_savings_dollars`, `realized_savings_pct`, and `upfront_fee` fields populated.
6. WHEN `GetSPInventory` is called, THE CommitmentService SHALL build a SQL query targeting `v_sp_inventory` that always includes a `WHERE billing_period = '<value>'` predicate.
7. WHEN `GetSPInventory` receives rows from the repository, THE CommitmentService SHALL parse each row into an `SPInventoryRow` struct with `sp_arn`, `utilization_pct`, `days_remaining`, and `status` fields populated.

---

### Requirement 6: Fleet Service

**User Story:** As a developer, I want the FleetService to build safe SQL and parse Athena results for fleet inventory endpoints, so that running instance data is returned correctly.

#### Acceptance Criteria

1. WHEN `GetRunningFleet` is called, THE FleetService SHALL build a SQL query targeting `v_running_fleet` that always includes a `WHERE billing_period = '<value>'` predicate.
2. WHEN `GetRunningFleet` receives rows from the repository, THE FleetService SHALL parse each row into a `FleetRow` struct with `service_name`, `instance_type`, `region`, `resource_count`, and `usage_type` fields populated from the corresponding map keys.

---

### Requirement 7: Handler Layer — Request Validation and Response Encoding

**User Story:** As an API consumer, I want handlers that validate inputs and return consistent JSON responses, so that I receive clear errors for invalid requests and well-formed data for valid ones.

#### Acceptance Criteria

1. WHEN a request arrives at any cost-domain endpoint (`/costs/daily`, `/costs/top-services`, `/costs/wow`, `/costs/mom`) without a `billing_period_start` query parameter, THE System SHALL return HTTP 400 with a JSON body `{"error":"billing_period_start is required and must match YYYY-MM"}`.
2. WHEN a request arrives at any cost-domain endpoint with a `billing_period_start` value that is present but does not match `^\d{4}-\d{2}$`, THE System SHALL return HTTP 400 with a JSON body `{"error":"billing_period_start must match YYYY-MM"}`.
3. WHEN a request arrives at any cost-domain endpoint with a `billing_period_end` value that is present but does not match `^\d{4}-\d{2}$`, THE System SHALL return HTTP 400 with a JSON body `{"error":"billing_period_end must match YYYY-MM"}`.
4. WHEN a request arrives at any cost-domain endpoint with a `billing_period_end` value that is present and valid but is chronologically earlier than `billing_period_start`, THE System SHALL return HTTP 400 with a JSON body `{"error":"billing_period_end must be greater than or equal to billing_period_start"}`.
5. WHEN a request arrives at any cost-domain endpoint with a valid `billing_period_start` and `billing_period_end` whose range spans more than 12 months, THE System SHALL return HTTP 400 with a JSON body `{"error":"billing period range must not exceed 12 months"}`.
6. WHEN a request arrives at any cost-domain endpoint with a valid `billing_period_start` and no `billing_period_end`, THE System SHALL treat `billing_period_end` as equal to `billing_period_start`, producing a single-month `billingPeriodRange`.
7. WHEN a request arrives at any commitment or fleet endpoint (`/commitments/ri-coverage`, `/commitments/sp-coverage`, `/commitments/sp-inventory`, `/fleet`) without a `billing_period` query parameter, THE System SHALL return HTTP 400 with a JSON body `{"error":"billing_period is required and must match YYYY-MM"}`.
8. WHEN a request arrives at any commitment or fleet endpoint with a `billing_period` value that is present but does not match `^\d{4}-\d{2}$`, THE System SHALL return HTTP 400 with a JSON body `{"error":"billing_period must match YYYY-MM"}`.
9. WHEN a request arrives with a non-empty `source_env` value that is not present in `sourceEnvAllowlist`, THE System SHALL return HTTP 400 with a JSON body `{"error":"source_env \"<value>\" is not a recognised environment"}` before any SQL is constructed.
10. WHEN a request to `GET /api/v1/costs/top-services` arrives with a `limit` parameter that is present but cannot be parsed as an integer or is outside the range 1–100, THE System SHALL return HTTP 400 with a JSON body `{"error":"limit must be between 1 and 100"}`.
11. WHEN the service or repository returns an error, THE Handler SHALL return HTTP 502 with body `{"error":"upstream query failed"}` and SHALL NOT include Athena execution IDs, SQL text, or AWS error details in the response body.
12. WHEN a query returns zero rows, THE Handler SHALL return HTTP 200 with body `[]` (not `null`, `{}`, or HTTP 404).
13. THE Handler SHALL set `Content-Type: application/json` on every response, for both success and error paths, before writing the response body.
14. WHEN a handler calls the service successfully, THE Handler SHALL not construct any SQL string or call any AWS SDK method directly.

---

### Requirement 8: Health Endpoint

**User Story:** As an operator, I want a health check endpoint, so that load balancers and monitoring systems can verify service liveness.

#### Acceptance Criteria

1. WHEN a `GET /healthz` request is received, THE System SHALL return HTTP 200 with `Content-Type: application/json` and a JSON body that contains a `"status"` field set to `"ok"`.
2. THE Health handler SHALL have no dependency on any service, repository, or AWS SDK component.

---

### Requirement 9: Router Wiring

**User Story:** As a developer, I want all 9 API routes registered on a standard `net/http.ServeMux` using Go 1.22 method+path syntax, so that routing is explicit and uses no third-party frameworks.

#### Acceptance Criteria

1. THE System SHALL register the following routes on a single `net/http.ServeMux`: `GET /healthz`, `GET /api/v1/costs/daily`, `GET /api/v1/costs/top-services`, `GET /api/v1/costs/wow`, `GET /api/v1/costs/mom`, `GET /api/v1/commitments/ri-coverage`, `GET /api/v1/commitments/sp-coverage`, `GET /api/v1/commitments/sp-inventory`, and `GET /api/v1/fleet`.
2. THE System SHALL use the `"METHOD /path"` string syntax introduced in Go 1.22 for all `mux.HandleFunc` registrations.
3. THE System SHALL use no third-party HTTP router or web framework for request routing.

---

### Requirement 10: Middleware Stack

**User Story:** As an operator, I want CORS, request tracing, structured logging, and request timeouts applied as a composable middleware chain, so that cross-cutting concerns are handled uniformly for all endpoints.

#### Acceptance Criteria

1. THE System SHALL provide a `Chain(h http.Handler, middlewares ...Middleware) http.Handler` function that applies middlewares in outermost-first order such that the first middleware in the list is the outermost wrapper.
2. THE CORS middleware SHALL read the `CORSAllowedOrigins` slice from its configuration argument and set the `Access-Control-Allow-Origin`, `Access-Control-Allow-Methods`, and `Access-Control-Allow-Headers` response headers on every response; WHEN the request method is `OPTIONS`, THE CORS middleware SHALL return HTTP 204 with those headers and SHALL NOT pass the request to the next handler.
3. THE RequestID middleware SHALL generate a unique, non-empty request ID string for each request, attach it to the request context under a defined key, and include it as the value of the `X-Request-ID` response header.
4. THE Logger middleware SHALL accept a `*slog.Logger` as a constructor parameter and, after the inner handler returns, log the HTTP method, request path, response status code, and request duration in milliseconds as named structured fields using that logger.
5. THE Timeout middleware SHALL wrap the request's context with `context.WithTimeout` using the `QueryTimeout` value from configuration before passing the request to the next handler in the chain.
6. WHEN the server starts, THE System SHALL wrap the mux with middlewares applied in the order: CORS → RequestID → Logger → Timeout, where CORS is the outermost wrapper and Timeout is the innermost wrapper immediately before the handler.

---

### Requirement 11: Error Types

**User Story:** As a developer, I want typed errors for Athena failures and validation errors, so that error handling is explicit and callers can distinguish error categories.

#### Acceptance Criteria

1. THE System SHALL define a `QueryFailedError` struct with `ExecID` (string), `State` (string), and `Reason` (string) fields, and SHALL implement the `error` interface on a pointer receiver (`*QueryFailedError`).
2. THE System SHALL define a `ValidationError` struct with `Field` (string) and `Message` (string) fields, and SHALL implement the `error` interface on a pointer receiver (`*ValidationError`).
3. WHEN `(*QueryFailedError).Error()` is called, THE System SHALL return a string formatted as `"athena query <ExecID> <State>: <Reason>"`.
4. WHEN `(*ValidationError).Error()` is called, THE System SHALL return a string formatted as `"validation error for <Field>: <Message>"`.

---

### Requirement 12: Context and Timeout Propagation

**User Story:** As a developer, I want the HTTP request context to propagate unbroken from the router down to every AWS SDK call, so that client disconnects and timeouts cancel in-flight Athena queries without leaking resources.

#### Acceptance Criteria

1. WHEN a handler calls a service method, THE Handler SHALL pass `r.Context()` as the context argument and SHALL NOT substitute `context.Background()` or any other independently-created context.
2. WHEN the service calls the repository, THE Service SHALL pass the identical context it received from the handler without creating a new derived context or replacing it.
3. WHEN the repository calls `StartQueryExecution`, `GetQueryExecution`, or `GetQueryResults`, THE AthenaRepository SHALL pass the same context it received in the `RunQuery` call.
4. WHEN the Timeout middleware wraps a request, THE System SHALL derive a new context via `context.WithTimeout(r.Context(), cfg.QueryTimeout)` and replace the request's context with it before the handler chain executes, so that the deadline is in effect for the full handler call stack.

---

### Requirement 13: SQL Safety

**User Story:** As a security engineer, I want all Athena SQL constructed from user inputs to be validated before interpolation, so that no raw user-supplied string ever reaches the Athena query engine.

#### Acceptance Criteria

1. WHEN a service method builds a SQL string for a cost-domain endpoint, THE Service SHALL only interpolate `billing_period` values that are elements of a `billingPeriodRange` generated by the service layer from handler-validated `BillingPeriodStart` and `BillingPeriodEnd` values; no service method SHALL accept or interpolate unvalidated billing period strings.
2. WHEN a service method builds a SQL string for a commitment or fleet endpoint, THE Service SHALL only interpolate the `BillingPeriod` value that has previously been validated against `billingPeriodRE` at the handler layer; no service method SHALL call the regex itself or accept an unvalidated billing_period.
3. WHEN a service method builds a SQL string, THE Service SHALL only interpolate `source_env` values that have previously been confirmed present in `sourceEnvAllowlist` at the handler layer; no service method SHALL perform allowlist lookup itself or accept an unvalidated source_env.
4. THE System SHALL never interpolate any query parameter value other than billing period values and `source_env` directly into an Athena SQL string.
5. THE System SHALL compile `billingPeriodRE` exactly once at package initialisation (package-level `var`), not inside request handlers, service methods, or test helpers.
6. WHEN the service layer generates a `billingPeriodRange` from validated `BillingPeriodStart` and `BillingPeriodEnd` values, THE Service SHALL individually validate each generated month string against `billingPeriodRE` before including it in the SQL `IN` list, so that no month string with an unexpected format can reach the query engine even through internal generation logic.

---

### Requirement 14: Response Consistency

**User Story:** As a frontend developer, I want all API responses to have a consistent JSON structure and headers, so that client-side parsing is predictable.

#### Acceptance Criteria

1. THE System SHALL set `Content-Type: application/json` in every HTTP response before writing the response body, including for HTTP 400, HTTP 502, and HTTP 200 responses.
2. WHEN a handler returns an error to the client, THE System SHALL use a JSON object with a single `"error"` string field as the entire response body.
3. WHEN a handler returns a success response for any collection endpoint, THE System SHALL encode the result as a JSON array; a nil or empty slice SHALL be encoded as `[]`, not `null`.
4. THE System SHALL never include Athena execution IDs, raw SQL strings, AWS account IDs, AWS SDK error messages, or Go stack traces in HTTP response bodies.

---

### Requirement 15: Dependencies and Go Version

**User Story:** As a developer, I want the service to use specific, pinned dependencies and Go 1.22+, so that builds are reproducible and the project uses language features required by the design.

#### Acceptance Criteria

1. THE `go.mod` file SHALL specify `go 1.22` or higher as the minimum Go version.
2. THE System SHALL declare dependencies on `github.com/aws/aws-sdk-go-v2`, `github.com/aws/aws-sdk-go-v2/config`, `github.com/aws/aws-sdk-go-v2/service/athena`, and `github.com/aws/aws-sdk-go-v2/aws` in `go.mod`.
3. THE System SHALL declare `pgregory.net/rapid` and `go.uber.org/goleak` as test-only dependencies (listed under `require` in `go.mod` and recorded in `go.sum`).
4. THE System SHALL use no third-party HTTP router, web framework, ORM, or database driver.

---

### Requirement 16: Security Controls

**User Story:** As a security engineer, I want the service to prevent SQL injection, avoid hardcoded credentials, and not leak internal details in HTTP responses, so that the service is safe to operate.

#### Acceptance Criteria

1. WHEN a `source_env` query parameter is provided, THE System SHALL reject the request with HTTP 400 if the value is not present in `sourceEnvAllowlist`; this check SHALL occur before any SQL construction or repository call.
2. WHEN a `billing_period` query parameter is provided, THE System SHALL reject the request with HTTP 400 if the value does not match `^\d{4}-\d{2}$`; this check SHALL occur before any SQL construction or repository call.
3. THE System SHALL not contain any hardcoded AWS credentials, access key IDs, secret access keys, or AWS account IDs in source code or committed configuration files.
4. WHEN an error occurs at the service or repository layer, THE System SHALL log the full internal error details (Athena execution IDs, query text, AWS error messages) to the server-side structured log and SHALL return only a generic error message to the HTTP client.

---

### Requirement 17: Unit Testing

**User Story:** As a developer, I want table-driven unit tests for every layer, so that correctness of individual components can be verified in isolation without external dependencies.

#### Acceptance Criteria

1. THE System SHALL include table-driven unit tests for `billingPeriodRE` covering at least the following cases: valid `YYYY-MM` format, valid January period, missing hyphen, wrong separator (`/`), partial year (two digits), date with day appended (`YYYY-MM-DD`), empty string, and month 13.
2. THE System SHALL include unit tests for the service layer that inject a fake `QueryRunner` implementation (using a struct with controlled `rows` and `err` return values) to verify SQL construction and row parsing without real Athena calls.
3. THE System SHALL include unit tests for handler validation logic using `net/http/httptest`, verifying that HTTP 400 is returned for each class of invalid input on cost-domain endpoints: missing `billing_period_start`, malformed `billing_period_start`, malformed `billing_period_end`, `billing_period_end` earlier than `billing_period_start`, range exceeding 12 months, unrecognised `source_env`, and out-of-range `limit`.
4. THE System SHALL include unit tests for handler validation logic using `net/http/httptest`, verifying that HTTP 400 is returned for each class of invalid input on commitment and fleet endpoints: missing `billing_period` and malformed `billing_period`.
5. THE System SHALL include unit tests for `LoadFromEnv` covering: all required variables present with defaults applied, missing `AWS_REGION` returns error, missing `ATHENA_WORKGROUP` returns error, and `CORS_ALLOWED_ORIGINS` set to a comma-separated string produces the correct `[]string` slice.
6. THE System SHALL include unit tests for `(*QueryFailedError).Error()` and `(*ValidationError).Error()` verifying the exact format strings defined in Requirement 11.

---

### Requirement 18: Property-Based Testing

**User Story:** As a developer, I want property-based tests using `pgregory.net/rapid` and goroutine leak detection using `go.uber.org/goleak`, so that universal invariants are verified across many generated inputs.

#### Acceptance Criteria

1. THE System SHALL include property-based tests using `pgregory.net/rapid` that verify each of the correctness properties defined in the design document: Partition Pruning (Property 1), Context Propagation (Property 2), No Goroutine Leaks (Property 3), Polling Termination (Property 4), NULL Fidelity (Property 5), source_env Injection Safety (Property 6), billing_period Format Invariant (Property 7), Zero Rows Returns Empty Array (Property 8), Content-Type Consistency (Property 9), Config Immutability (Property 10), and Billing Period Range Round-Trip (Property 11).
2. THE System SHALL use `go.uber.org/goleak` in a `defer goleak.VerifyNone(t)` call to verify that no goroutines attributable to `RunQuery` remain running after any `RunQuery` call returns, regardless of whether the call succeeded, returned a `QueryFailedError`, or was cancelled via context.
3. WHEN property tests are run, THE System SHALL execute each property a minimum of 100 iterations (the default `rapid.Check` run count satisfies this requirement; tests SHALL NOT set a lower count).

---

### Requirement 19: Integration Testing

**User Story:** As a developer, I want integration tests that exercise the real Athena client, so that end-to-end connectivity and credential configuration can be verified in a non-CI context.

#### Acceptance Criteria

1. THE System SHALL contain integration test files gated behind a `//go:build integration` build tag at the top of each file.
2. WHEN run with the `integration` build tag, THE integration tests SHALL verify that `AWS_REGION`, `ATHENA_WORKGROUP`, and `ATHENA_OUTPUT_BUCKET` environment variables are set, and SHALL call `t.Skip` with an explanatory message if any are absent.
3. THE integration tests SHALL NOT execute during standard `go test ./...` invocations that omit the `integration` build tag.

---

### Requirement 20: Learn-Go-Backend Lessons

**User Story:** As a Go learner, I want five concept-by-concept README lessons tied to the implementation components, so that I can understand Go backend patterns at the point they are used.

#### Acceptance Criteria

1. THE `01-http-basics/README.md` SHALL explain `net/http`, `ListenAndServe`, `HandlerFunc`, and `ResponseWriter`, with explicit cross-references to `cmd/server/main.go` and `handler/health.go`.
2. THE `02-routing/README.md` SHALL explain Go 1.22 `ServeMux` method+path syntax, the middleware pattern, and the `Chain()` function, with explicit cross-references to route registration in `main.go`.
3. THE `03-handlers/README.md` SHALL explain request parsing via `url.Query()`, JSON encoding with `encoding/json`, and the `writeJSON` and `writeError` helper functions, with explicit cross-references to `handler/costs.go`.
4. THE `04-service-repository/README.md` SHALL explain layered architecture, Go interfaces for testability, dependency injection, and `context.Context` propagation, with explicit cross-references to the `service/` and `repository/` packages.
5. THE `05-athena-async/README.md` SHALL explain async query execution, polling loops, exponential backoff, and goroutine leak prevention with `ctx.Done()`, with explicit cross-references to `repository/athena.go`.

---

### Requirement 21: Billing Period Range Generation

**User Story:** As a developer, I want a pure function in the service layer that converts a validated start and end month into an ordered list of `YYYY-MM` strings, so that cost-domain SQL queries can filter on multiple months using a `WHERE billing_period IN (...)` predicate.

#### Acceptance Criteria

1. THE CostService SHALL provide a `buildBillingPeriodRange(start, end string) ([]string, error)` function (or equivalent) in the service layer that accepts two `YYYY-MM` strings and returns the ordered inclusive list of month strings from `start` to `end`.
2. WHEN `buildBillingPeriodRange` is called with `start` equal to `end`, THE CostService SHALL return a slice containing exactly one element equal to `start`.
3. WHEN `buildBillingPeriodRange` is called with `start` earlier than `end`, THE CostService SHALL return a slice whose first element is `start`, whose last element is `end`, and whose consecutive elements each advance by exactly one calendar month.
4. WHEN `buildBillingPeriodRange` crosses a year boundary (e.g., `start = "2024-11"`, `end = "2025-02"`), THE CostService SHALL correctly produce the month sequence `["2024-11", "2024-12", "2025-01", "2025-02"]` without skipping or duplicating any month.
5. WHEN `buildBillingPeriodRange` generates each month string, THE CostService SHALL individually validate each generated value against `billingPeriodRE` before including it in the returned slice; IF any generated value does not match, THE CostService SHALL return an error.
6. WHEN `GetDailyCosts`, `GetTopServices`, `GetWoW`, or `GetMoM` builds its SQL predicate, THE CostService SHALL call `buildBillingPeriodRange` using the `BillingPeriodStart` and `BillingPeriodEnd` values from the params struct, and SHALL construct a `WHERE billing_period IN ('YYYY-MM', ...)` clause from the returned slice.
7. WHEN the `billingPeriodRange` contains exactly one element, THE CostService SHALL construct `WHERE billing_period IN ('YYYY-MM')` (a single-element IN list), maintaining the same SQL pattern regardless of whether one or multiple months are queried.
