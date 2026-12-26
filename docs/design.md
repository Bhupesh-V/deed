# `deed` — System Design (HLD / LLD)

## Scope

This doc covers system structure: what the components are, how they're
wired together, and the request/data flow through `deed seed`, the core
workflow. It does not re-explain the generation algorithms themselves (see
`algorithms.md`) or their time complexity (see `time-complexity-audit.md`)
— both are linked from the relevant sections below instead of repeated
here.

## 1. High-Level Design

### 1.1 Components

| Component | Package(s) | Responsibility |
|---|---|---|
| CLI | `cmd` | Parses flags, wires config + database + orchestrator together for `seed` and `config init` |
| Config | `internal/config` | Parses `deed.json` into per-table/per-column generation rules; `generate.go` scaffolds a starter config from a live schema |
| Database interface | `database` | Defines the `Database` interface (`GetEntities`, `Ingest`, `GetBounds`, `GetColumnPairs`) that the orchestrator and feeder depend on, not a concrete database |
| Postgres adapter | `database/postgres` | The only current `Database` implementation: schema introspection via `information_schema`/`pg_catalog`, bulk load via `COPY` |
| Resolver | `internal/resolver` | Walks foreign keys to build each table's dependency tree and the deduplicated set of tables required to seed a target; also detects pairs of FK columns that should be generated together (`FindCorrelatedFKGroups`, `algorithms.md` Section 8) |
| Feeder | `internal/feeder` | Resolves row counts (including UNIQUE-FK capping), validates the schema against cardinality limits, builds any correlated-FK index via `GetColumnPairs`, prepares a `Stream` per table |
| Stream | `internal/stream` | Parallel row generation: partitions rows into batches across a worker pool, dispatches each column to the right value generator |
| Value generators | `pkg/calc`, `pkg/fake`, `pkg/uuid` | The algorithms that actually produce column values (covered in `algorithms.md`) |
| Orchestrator | `internal/deed` | `Start()` ties the above together: fetches the schema, resolves dependencies, and runs one seeding goroutine per table with dependency-gated concurrency |
| Models | `internal/models` | Shared `Entity`/`Column`/`Constraint` types that every component above operates on |

The `Database` interface exists specifically so a second backend (MySQL,
SQLite, etc.) could be added without touching the resolver, feeder, or
stream — see the earlier discussion on which database to support next.
Today `database/postgres` is the only implementation.

### 1.2 Component diagram

![Component diagram](images/hld-components.png)
([diagram source](images/hld-components.mmd))

### 1.3 Data flow

A `seed` run flows in one direction, with one value threaded back against
the flow: full schema in, dependency graph computed, each table's rows
generated and bulk-loaded in dependency order, and each table's actual
primary-key bounds fed back to the feeder so tables that reference it can
generate valid foreign keys.

## 2. Low-Level Design: `deed seed`

Split into two diagrams on purpose: setup runs once, the per-table work
runs concurrently per table. Cramming both into one diagram is what caused
the database adapter to be used, ignored for a stretch, then used again —
the earlier single-diagram version had exactly that crossing-lines problem.

### 2.1 Setup

![Seed setup sequence diagram](images/lld-seed-setup-sequence.png)
([diagram source](images/lld-seed-setup-sequence.mmd))

Runs once per `deed seed` invocation, in this order: load config, fetch
schema, resolve dependencies, validate.

`--config` isn't marked as a required flag in `cmd/seed.go`, but loading it
runs unconditionally — an omitted `--config` fails the command before it
ever touches the database.

### 2.2 Per-table seeding

![Seed per-table sequence diagram](images/lld-seed-table-sequence.png)
([diagram source](images/lld-seed-table-sequence.mmd))

Runs once per table in the required set, concurrently, gated by a per-table
`ready` channel each table waits on for its direct dependencies — that
concurrency pattern is covered in Section 2.3 below, not repeated here.
Row generation itself fans out further, within a single table — covered in
Section 2.4.

The final "read back this table's actual id range" step re-derives the row
count with a fresh `COUNT(*)` scan right after the bulk-load step already
returned that same count — flagged as a redundant scan in
`time-complexity-audit.md`.

### 2.3 Concurrency across tables

`users` must finish before `orders` can seed (orders reference users), but
`users` and `countries` have nothing to do with each other and can run at
the same time. `deed` gives every table its own "I'm done" channel; a
table's goroutine only starts once every table it depends on has closed its
channel, but tables with no shared dependency start immediately, in
parallel. It's a kitchen line: you can't plate the dish before the sauce is
ready, but two unrelated dishes can cook on different burners at once.

![Parallel execution diagram](images/parallel-execution.png)
([diagram source](images/parallel-execution.mmd))

This satisfies the same ordering constraint a topological sort would, but
computed implicitly at run time through channel waits rather than as a
precomputed list up front — see `internal/deed/deed.go`'s dependency wait
loop inside `Start`.

**Source:** A. B. Kahn, [*Topological sorting of large networks*](https://doi.org/10.1145/368996.369025),
Communications of the ACM, 1962; pattern reference:
[Go Concurrency Patterns: Pipelines and cancellation](https://go.dev/blog/pipelines)

### 2.4 Parallel row generation within a table

Generating 20 million rows on a single core leaves every other core on the
machine idle. `Stream` splits a table's rows into batches of 5,000 and drops
every batch into a shared queue; every CPU core grabs the next free batch
whenever it finishes its current one — like opening more checkout lanes at
a store so the queue drains roughly as many times faster as there are lanes
open.

![Worker pool diagram](images/worker-pool.png)
([diagram source](images/worker-pool.mmd))

See `internal/stream/stream.go`'s `startWorkerPool`.

**Source:** [Go Concurrency Patterns: Pipelines and cancellation](https://go.dev/blog/pipelines)
(the bounded worker-pool-over-a-channel pattern used here)
