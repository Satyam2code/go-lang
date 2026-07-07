# 🚀 Go Backend Engineering Notes - Day 1

> **Goal:** Build strong programming fundamentals before learning production-grade Go backend development.

---

# 1. What is a Program?

A **program** is a set of instructions that tells the computer **what to do** step by step.

### Example

```text
Make Tea

1. Boil water
2. Add tea leaves
3. Add milk
4. Serve
```

**Think:** A program is like a recipe.

---

# 2. What is a Programming Language?

A **programming language** is used to write programs.

Examples:

- Go
- Python
- Java
- C++

The computer **does not understand Go directly**.

```text
Go Code
    │
    ▼
Compiler
    │
    ▼
Machine Code
    │
    ▼
CPU Executes
```

---

# 3. `main()` Function

Every Go program starts from:

```go
func main() {

}
```

### Remember

- `main()` is the **entry point**.
- The CPU always starts execution from `main()`.

---

# 4. Functions

A **function** is a named group of instructions.

```go
func greet() {
    fmt.Println("Hello")
}
```

A function **does nothing until it is called**.

```go
greet()
```

### CPU Execution

```text
Current Function
      │
      ▼
Call Function
      │
      ▼
Execute Function
      │
      ▼
Return
      │
      ▼
Continue Previous Function
```

### Golden Rule

> **A function always returns to the function that called it.**

---

# 5. `fmt.Println()`

`fmt.Println()` is **also a function**.

You didn't write it—the Go team did.

The CPU treats:

```go
greet()
```

and

```go
fmt.Println()
```

exactly the same.

```text
Jump
   │
Execute
   │
Return
```

---

# 6. Variables

A **variable** is a named memory location that stores a value.

```go
city := "Bengaluru"
```

### Mental Model

```text
Variable Name
      │
      ▼
 Memory Box
      │
      ▼
    Value
```

Example:

```text
city

┌──────────────┐
│ Bengaluru    │
└──────────────┘
```

---

# 7. `:=` vs `=`

### `:=`

Creates a **new variable**.

```go
x := 10
```

📦 **Think:** Create a new box.

---

### `=`

Updates an **existing variable**.

```go
x = 20
```

✏️ **Think:** Update the existing box.

### Golden Rule

```text
:=  → Create New Box 📦

=   → Update Existing Box ✏️
```

---

# 8. Value Copying

```go
x := 10
y := x
```

Memory:

```text
x          y

10         10
```

Updating `x`:

```go
x = 50
```

Result:

```text
x = 50

y = 10
```

### Golden Rule

> Variables store **values**, not other variables.

---

# 9. CPU Execution

The CPU executes **one instruction at a time**.

When it sees:

```go
greet()
```

It does:

```text
Pause Current Function
        │
        ▼
Jump to Function
        │
        ▼
Execute
        │
        ▼
Return
        │
        ▼
Continue
```

---

# 10. RAM vs SSD

## SSD

- Permanent storage
- Stores applications/files
- Slower

## RAM

- Temporary memory
- Stores running programs
- Much faster

Execution Flow:

```text
SSD
 │
 ▼
Load Program
 │
 ▼
RAM
 │
 ▼
CPU Executes
```

---

# 11. Call Stack (Basic)

Function calls are stored in the **Call Stack**.

Example:

```text
main()
   │
   ▼
one()
   │
   ▼
two()
   │
   ▼
three()
```

Deepest Stack:

```text
TOP

three()

two()

one()

main()

BOTTOM
```

When `three()` finishes:

```text
TOP

two()

one()

main()

BOTTOM
```

### Golden Rule

> **Last function called is the first function to return (LIFO).**

---

# 12. Think Like an Engineer

Instead of asking:

> ❌ "What syntax should I write?"

Ask:

- Where is this stored?
- Who executes it?
- What changes in memory?
- Which function is currently running?
- Where does execution return?

---

# 📌 Golden Rules

✅ Every Go program starts in `main()`

✅ Functions execute only when called

✅ A function always returns to its caller

✅ `:=` creates a new variable

✅ `=` updates an existing variable

✅ Variables store values

✅ RAM stores running programs

✅ SSD stores programs permanently

✅ CPU performs calculations

✅ RAM stores data

---

# 🧠 Mental Model

```text
Write Go Code
        │
        ▼
Compiler
        │
        ▼
Machine Code
        │
        ▼
Load into RAM
        │
        ▼
CPU Starts at main()
        │
        ▼
Calls Functions
        │
        ▼
Uses Variables
        │
        ▼
Returns to Caller
        │
        ▼
Program Ends
```

---

## 🎯 Learning Philosophy

> **Don't memorize syntax.**
>
> Understand what the **CPU**, **RAM**, and **memory** are doing.
>
> Once you understand the computer, learning Go becomes much easier.