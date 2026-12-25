# oniontx <img align="right" src=".github/assets/onion_1.png" alt="drawing"  width="80" />
[![test](https://github.com/kozmod/oniontx/actions/workflows/test.yml/badge.svg)](https://github.com/kozmod/oniontx/actions/workflows/test.yml)
[![lint](https://github.com/kozmod/oniontx/actions/workflows/lint.yml/badge.svg)](https://github.com/kozmod/oniontx/actions/workflows/lint.yml)
[![Release](https://github.com/kozmod/oniontx/actions/workflows/release.yml/badge.svg)](https://github.com/kozmod/oniontx/actions/workflows/release.yml)
![GitHub go.mod Go version](https://img.shields.io/github/go-mod/go-version/kozmod/oniontx)
![GitHub release date](https://img.shields.io/github/release-date/kozmod/oniontx)
![GitHub last commit](https://img.shields.io/github/last-commit/kozmod/oniontx)
[![GitHub MIT license](https://img.shields.io/github/license/kozmod/oniontx)](https://github.com/kozmod/oniontx/blob/main/LICENSE)

`oniontx` enables moving persistence logic control (for example: transaction management) from the `Persistence` (repository) layer 
to the `Application` (service) layer using an owner-defined contract.

The library provides **two complementary approaches** that can be used independently or together:
- **`mtx` package**: Local transaction manager to coordinate database transaction boundaries
- **`saga` package**: Local compensating workflows for multi-resource coordination

Both packages maintain clean architecture principles by keeping transaction control at the application 
level while repositories remain focused on data access.

### 💡 Key Features
- **Clean Architecture First**: Transactions managed at the application layer
- **Flexible approach**:
    - `mtx` package for local ACID transactions (single database)
    - `saga` package for in-process compensating workflows (multiple services/databases)
- **Database Agnostic**: Allows creating implementations for popular databases and libraries
- **Type-Safe**: Full generics support for compile-time safety
- **Context-Aware**: Proper context propagation throughout transaction boundaries
- **Lightweight**: The core library uses only the Go standard library and avoids unnecessary runtime dependencies

### Package `mtx`: Local Transactions

# <img src=".github/assets/clean_arch+uml.png" alt="drawing"  width="700" />
🔴 **NOTE:** Use `mtx` to coordinate multiple repositories that share a
transaction in a **single** database instance. For workflows spanning multiple
independent resources or databases, combine `mtx.Transactor` with
`saga.Saga`[<sup>**ⓘ**</sup>](#saga).

The core entity is **`Transactor`** — it provides a clean abstraction over database transactions and offers:
 - [**simple implementation examples for `stdlib` and popular libraries**](#libs)
 - [**custom implementation contract**](#custom)
 - [**simple testing with testing frameworks**](#testing)

####  <a name="custom"><a/>Custom implementation
If required, `oniontx` provides the ability to 
implement custom algorithms for managing transactions (look at examples).
#### Interfaces:
```go 
type (
	// Mandatory
	TxBeginner[T Tx] interface {
		comparable
		BeginTx(ctx context.Context) (T, error)
	}
	
	// Mandatory
	Tx interface {
		Rollback(ctx context.Context) error
		Commit(ctx context.Context) error
	}

	// Optional - used to put/get transactions from `context.Context`
	// (library contains default `CtxOperator` implementation)
	CtxOperator[T Tx] interface {
		Inject(ctx context.Context, tx T) context.Context
		Extract(ctx context.Context) (T, bool)
	}
)
```
### Usage

For `database/sql`, wrap the database and transaction to implement the `mtx`
interfaces. This is an SQL example; wrappers for other integrations follow the
same approach, adapted to the driver's API and transaction guarantees. The
wrappers below also expose `ExecContext` through their embedded types:

```go
type executor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

type dbWrapper struct{ *sql.DB }
type txWrapper struct{ *sql.Tx }

func (db *dbWrapper) BeginTx(ctx context.Context) (*txWrapper, error) {
	tx, err := db.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	return &txWrapper{Tx: tx}, nil
}

func (tx *txWrapper) Commit(context.Context) error   { return tx.Tx.Commit() }
func (tx *txWrapper) Rollback(context.Context) error { return tx.Tx.Rollback() }

type txKey struct{}

// sqlDB is an initialized *sql.DB.
db := &dbWrapper{DB: sqlDB}
operator := mtx.NewContextOperator[txKey, *txWrapper](txKey{})
transactor := mtx.NewTransactor[*dbWrapper, *txWrapper](db, operator)
```

Application services run business operations inside `WithinTx`:

```go
err := transactor.WithinTx(ctx, func(ctx context.Context) error {
	if err := repoA.Insert(ctx, value); err != nil {
		return fmt.Errorf("insert A: %w", err)
	}
	if err := repoB.Insert(ctx, value); err != nil {
		return fmt.Errorf("insert B: %w", err)
	}
	return nil
})
```

Repositories can reuse an active transaction from context and fall back to the
base connection when no transaction is active:

```go
var exec executor = transactor.TxBeginner()
if tx, ok := transactor.TryGetTx(ctx); ok {
	exec = tx
}
_, err := exec.ExecContext(ctx, "INSERT INTO items (name) VALUES ($1)", name)
```

The placeholder syntax depends on the SQL driver. `database/sql` controls the
transaction lifetime through the context passed to `BeginTx`; its `Commit` and
`Rollback` methods do not accept a context.

Nested `WithinTx` calls reuse the transaction already stored in context, so
multiple use cases can participate in the same transaction without passing the
transaction object through repository APIs.

> **Note:** Nested `WithinTx` calls do not create database save-points or independent
> nested transactions. 
> They participate in the same outer transaction. An inner error triggers rollback
> only if it is propagated to the outermost `WithinTx` callback. If the caller
> handles the inner error and returns `nil`, the outermost call attempts to commit.

<a name="libs"><a/> The [test/integration](https://github.com/kozmod/oniontx/tree/main/test) module contains working `Transactor`
implementations for `stdlib`, `sqlx`, `pgx`, `gorm`, `redis`, `mongo`:

- [stdlib](https://github.com/kozmod/oniontx/tree/main/test/integration/internal/stdlib)
- [sqlx](https://github.com/kozmod/oniontx/tree/main/test/integration/internal/sqlx)
- [pgx](https://github.com/kozmod/oniontx/tree/main/test/integration/internal/pgx)
- [gorm](https://github.com/kozmod/oniontx/tree/main/test/integration/internal/gorm)
- [redis](https://github.com/kozmod/oniontx/tree/main/test/integration/internal/redis)
- [mongo](https://github.com/kozmod/oniontx/tree/main/test/integration/internal/mongo)

### <a name="saga"><a/>Package `saga`: In-Process Workflow Engine (In-Process Saga).

Use `saga` when coordinating operations across **multiple** services, databases,
or external systems. It implements the **In-Process Workflow Engine** (or **In-Process Local Saga**) pattern with compensating actions
to maintain consistency within a single process.

Unlike **Distributed Sagas** that require a centralized orchestrator or choreography
between services, this implementation is designed as an **In-Process Workflow Engine** where:
- The saga execution happens within a single process/monolith
- All steps are defined and executed locally
- Compensations are called within the same process
- No distributed coordination or persistent saga state is required

The `Saga` coordinates the execution of a business process consisting of multiple steps.
Each step contains:
- **Action**: The main operation to execute
- **Compensation**: A rollback operation that undoes the action if later steps fail

Steps execute sequentially. If any step fails, all previous steps are automatically
compensated in reverse completion order.

# <img src=".github/assets/sage_usage_1.png" alt="drawing"  width="700" />

Example:
```go
steps := []saga.Step{
    saga.NewStep("first_step").
        WithAction(
            // Add action with decorators
            saga.NewOperation(func(ctx context.Context, track saga.Track) error {
                err := fmt.Errorf("first_step_Error")
                return err
            }).
                // Recover inside retry so a panic can be retried as an error.
                // Saga.WithPanicRecovery(true) can recover around the complete
                // operation without retrying the panic. It is disabled by default.
                WithPanicRecovery().
                // Add retry for action
                WithRetry(
                    // 2 retry attempts after the initial call, 1s delay before each retry
                    saga.NewBaseRetryPolicy(2, 1*time.Second),
                ),
        ).
        // Add compensation
        WithCompensation(
            saga.NewOperation(func(ctx context.Context, track saga.Track) error {
                // Compensation logic.
                // Get data to understand what failed
                data := track.GetStepData()

                // Log the error that triggered compensation
                if len(data.Action.Errors) > 0 {
                    fmt.Printf("Compensating for error: %v\n", data.Action.Errors[0])
                }
                return performCompensation(ctx)
            }).
                // Compensation can also have retry logic
                WithRetry(
                    saga.NewAdvancedRetryPolicy(
                        2,                            // retry attempts after the initial call
                        1*time.Second,                // initial delay
                        saga.NewExponentialBackoff(), // exponential backoff
                    ).
                        // Jitter prevents "thundering herd" during mass failures
                        WithJitter(
                            saga.NewFullJitter(), // random delay
                        ).
                        // maximum delay cap
                        WithMaxDelay(10*time.Second),
                ),
        ).
        WithCompensationOnActionFailure(),
}

// Execute the saga
//
// With this approach:
// 1. If action fails, it will be retried according to the retry policy
// 2. If all attempts fail, compensations will run
// 3. Compensations will also retry on failure with exponential backoff
// 4. Jitter distributes load during mass failure scenarios
ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
defer cancel()

result, err := saga.NewSaga(steps).
    // Recover action and compensation panics as ErrPanicRecovered errors.
    // Disabled by default. Unlike operation-level recovery inside retry,
    // saga-level recovery does not retry panics.
    WithPanicRecovery(true).
    // Compensations can continue if the action context is canceled.
    WithCompensationContext(context.WithoutCancel).
    Execute(ctx)
if err != nil {
    // Check the saga outcome.
    if errors.Is(err, saga.ErrActionFailed) {
        // At least one action failed.
    }

    if errors.Is(err, saga.ErrCompensationFailed) {
        // At least one compensation failed.
    }

    // Inspect original action and compensation errors.
    for _, executionErr := range result.Errors() {
        if errors.Is(executionErr, yourDomainErr) { // your domain error
            // Handle or log the domain-specific cause.
        }
    }
}
```

More examples:
- [examples](https://github.com/kozmod/oniontx/tree/main/examples)
- [tests](https://github.com/kozmod/oniontx/tree/main/saga)
- [integration tests](https://github.com/kozmod/oniontx/tree/main/test/integration/internal/saga)


## <a name="testing"><a/>Testing

[test](https://github.com/kozmod/oniontx/tree/main/test) package contains useful examples for creating unit test:

- [vektra/mockery **+** stretchr/testify](https://github.com/kozmod/oniontx/tree/main/test/integration/internal/mock/mockery)
- [go.uber.org/mock/gomock **+** stretchr/testify](https://github.com/kozmod/oniontx/tree/main/test/integration/internal/mock/gomock)
- [gojuno/minimock **+** stretchr/testify](https://github.com/kozmod/oniontx/tree/main/test/integration/internal/mock/minimock)
