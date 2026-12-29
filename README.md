<div align="center">

# 🌱 deed

`Effortless targeted database seeding for query optimization & performance testing`

[![License: AGPL v3](https://img.shields.io/github/license/Bhupesh-V/deed)](LICENSE)
[![Go version](https://img.shields.io/github/go-mod/go-version/Bhupesh-V/deed)](go.mod)

[Key Features](#why) • [How deed Compares](#how-deed-compares) • [Ideal Workflow](#ideal-workflow) • [Configuration](#deed-config) • [Performance](#performance) • [Engineering](#engineering)



https://github.com/user-attachments/assets/0561f295-efcf-465a-8884-c131c934ed08


</div>

---

## Why?

* **Zero Prod Data Access:** You don't have access to production databases due to strict compliance, privacy, or security regulations.
* **Optimizing at Scale:** Your app is growing and your database is pulling heavy weight. You need realistic volume to continuously benchmark and refine your **SQL queries** and **indexes**.
* **Realistic Load Testing:** You need a quick, painless way to generate massive datasets locally without spending hours writing custom seed scripts.

> [!IMPORTANT]
> `deed` only ever talks to the database connection you give it. No telemetry. No account. No API key. Your schema and generated data stay on your own infrastructure.

## Why not?

* You already have unrestricted access to a fully populated, compliant production database dump.
* Your workflow relies entirely on strict double-validation of business logic at the UI/API layer for test data.

## How deed Compares

| | Hand-rolled scripts / Faker | Anonymized prod dump | Commercial data-gen tools | `deed` |
| :--- | :---: | :---: | :---: | :---: |
| Real data leaves your infra | — | Sometimes (export/dump) | Depends on the tool — some stay local, others are cloud-only unless you pay for enterprise-tier self-hosting | Never |
| Foreign-key & relationship aware | Manual, per-script | Yes (it's real data) | Depends on the tool — some auto-detect from a real schema, others need every relationship wired by hand | Automatic, from your schema |
| Scales with rows requested | Depends on the script | Limited to what prod already has | Varies widely by vendor and pricing tier | Θ(N) <br> 4x rows costs ~3.8x time (see [Performance](#performance)) |
| Setup | Custom code, every project | Compliance review, every time | Ranges from self-serve signup to sales-contact-only | Single CLI + a config file |

Commercial tools split into two groups:
- the ones that keep data on your own infrastructure need every relationship wired up by hand, and 
- the ones that auto-detect foreign keys from a real schema only do that as a hosted service, unless you pay for enterprise self-hosting.

<!--
Named comparison, sourced — uncomment when ready to name specific tools publicly.

| Tool | Data stays on your infra | Foreign keys read automatically from a real schema | Setup |
| :--- | :---: | :---: | :--- |
| [Mockaroo](https://www.mockaroo.com) | Yes — fields are defined by hand in their UI; no live database ever connects | No — relationships are wired manually via `from_dataset()` | Self-serve at every tier, including a self-hosted Docker image at the $7,500/yr Enterprise tier. Free tier caps at 1,000 rows/file ([pricing](https://www.mockaroo.com/pricing)) |
| [Tonic.ai](https://www.tonic.ai) Structural | No, unless you're on the Enterprise tier (self-hosting is Enterprise-only) — Standard/Professional run on Tonic's cloud | Yes — reads real foreign keys from your schema, and can detect relationships only enforced in application code | Sales contact required; no public self-serve pricing for this product ([pricing](https://www.tonic.ai/pricing)) |
| [ShadowTraffic](https://shadowtraffic.io) | Yes — ships as a container you run in your own infrastructure by design | No — relationships are defined by hand in a JSON config | Self-serve (free trial, then $399/yr Developer tier); Enterprise is custom-priced ([docs](https://docs.shadowtraffic.io/overview/)) |
-->


## 📦 Installation

macOS/Linux, one line (detects your OS/arch, verifies the download's
checksum, installs to `/usr/local/bin`):

```bash
curl -fsSL https://raw.githubusercontent.com/Bhupesh-V/deed/main/install | sh
```

Or grab a binary directly from the [releases page](https://github.com/Bhupesh-V/deed/releases), or build from source with Go installed:

```bash
go install github.com/Bhupesh-V/deed@latest
```

## 🗄️ Database Coverage

Full column-type and constraint support matrix: [docs/database-coverage.md](docs/database-coverage.md).

## 🚀 Usage

### Ideal Workflow

> [!NOTE]
> **Targeted Ingestion:** Because SQL queries and index strategies change alongside your UI/UX features, **`deed` is built for targeted iterations**—not for dumping generic data into your entire schema once and forgetting about it.

1. **Spin up a clean DB container** with your latest migrations applied.
2. **Identify target tables** involved in the specific query or feature you are optimizing.
3. **Seed mock data** into those specific tables (and their required parent dependencies) using `deed`.
4. **Benchmark & rewrite** your SQL queries and indexes against realistic data scales.
5. **Destroy the container** and repeat for the next iteration.

### Deed Config

To customize how mock data is generated, create a `deed.json` file in your project directory. The fastest way to start one is to generate it directly from a live schema:

```bash
deed config init --dsn "postgres://postgres:my_secure_password@127.0.0.1:5433/postgres" --output deed.json
```

This connects to your database and writes a starter config with sensible defaults already filled in per column — 10% `nullPercentage` for every nullable column, a 50/50 `true`/`false` split for booleans, an empty `{}` `spec` for `json`/`jsonb` columns, and `schema_migrations` auto-added to `ignore`. From there, edit it by hand to add `pattern`/`weights` rules or adjust row counts:

```jsonc
{
  "version": "1",
  "ignore": [
    "schema_migrations"
  ],
  "tables": {
    "users": {
      // Row count here overrides the CLI flag for this table
      "count": 200,
      "columns": {
        "username": {
          // Business-logic shape using Go's RE2 regex dialect (no
          // backreferences or lookaround — see docs/config-reference.md)
          "pattern": "^[a-zA-Z0-9_-]{3,30}$"
        },
        "password_hash": {
          "pattern": "^\\$2[ayb]\\$[0-9]{2}\\$[A-Za-z0-9./]{53}$"
        },
        "last_login_at": {
          // 15% of rows get NULL for this column; applies to any column type
          "nullPercentage": 15
        }
      }
    },
    "countries": {
      "count": 50
    },
    "orders": {
      "columns": {
        "status": {
          // Picks a value per row with probability proportional to its weight
          // (here: ~60% PAID, ~20% SHIPPED, ~10% PENDING, ~10% CANCELLED).
          // Mutually exclusive with "pattern" on the same column.
          "weights": {
            "PAID": 60,
            "SHIPPED": 20,
            "PENDING": 10,
            "CANCELLED": 10
          }
        },
        "is_gift": {
          // Boolean columns only: set one of truePercentage/falsePercentage,
          // the other is inferred as the remainder (see docs/config-reference.md
          // for exactly how this combines with nullPercentage)
          "truePercentage": 30
        }
      }
    },
    "product_variants": {
      "columns": {
        "attribute_json": {
          // Raw JSON used verbatim for every row of a json/jsonb column
          "spec": { "color": "generated", "size": "generated" }
        }
      }
    }
  }
}
```

Every column rule field is optional, and `deed` falls back to a sensible type-based default for anything you don't configure — `pattern`/`weights` are the only two that are mutually exclusive on the same column. Full field-by-field reference, the exact precedence order when several rules could apply to one column, and every default `config init` fills in: [docs/config-reference.md](docs/config-reference.md).

> [!TIP]
> Commit your primary `deed.json` to Git so your team shares base generator rules. When working locally, copy it over, adjust row counts/patterns as needed, and feed your local config to `deed`.

### Seeding Data

Ingest 1,000,000 rows into the `app` and `users` tables (along with any required foreign-key parent dependencies):

```bash
deed seed \
  --dsn "postgres://postgres:my_secure_password@127.0.0.1:5433/postgres" \
  --tables=app,users \
  --count=1000000 \
  --config=deed.json
```


## Performance

Ingestion throughput is impacted by four core variables:
1. **Dependency depth** (number of parent tables requiring resolved FK relationships).
2. **Column complexity** (mix of standard scalars vs. regex/custom types).
3. **Total column count** per table.
4. **Database host system specifications**.

The scaling behind these numbers is explained, derived, and checked against real measured data in [docs/time-complexity-audit.md](docs/time-complexity-audit.md).

### Summary from test runs

| Target Dataset | Tables Ingested | Columns per Table | Total Rows | Execution Time |
| :--- | :---: | :---: | :---: | :---: |
| **Complex Relational Tree** | 10 tables | 3–8 (56 total) | **5.00M+** | **16.70s** |
| **Single Table** | 1 table | 6 | **20.00M** | **58.58s** |
| **Massive Flat Ingestion** | 1 table | 4 | **67.00M** | **63.34s** |

<details>
<summary><b>View Test Run Output</b></summary>

#### Test 1: 1M rows across 5 root tables (10 total resolved dependencies)

10 tables, 3–8 columns each (56 columns total), spanning UUID and `INT IDENTITY` primary keys, a Postgres enum, and multiple `CHECK`-constrained columns.

```bash
Dependencies for proof_verifications

proof_verifications
╰─(M:1)─▶ delivery_proofs
          ╰─(1:1)─▶ shipment_tracking_events
                    ╰─(M:1)─▶ shipments
                              ├─(M:1)─▶ orders
                              │         ╰─(M:1)─▶ users
                              ├─(M:1)─▶ shipping_carriers
                              ╰─(M:1)─▶ user_addresses
                                        ├─(M:1)─▶ users (see above)
                                        ╰─(M:1)─▶ countries

Dependencies for system_event_logs

system_event_logs

Seeding Data (10 tables)

 countries                     50 / 50      [━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━] 100 %       500000 rows/s  DONE
 users                        200 / 200     [━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━] 100 %        2.00M rows/s  DONE
 orders                       300 / 300     [━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━] 100 %        3.00M rows/s  DONE
 system_event_logs        1000000 / 1000000 [━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━] 100 %       417960 rows/s  DONE
 shipping_carriers        1000000 / 1000000 [━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━] 100 %       318200 rows/s  DONE
 user_addresses           1000000 / 1000000 [━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━] 100 %       246854 rows/s  DONE
 shipments                    100 / 100     [━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━] 100 %        1.00M rows/s  DONE
 shipment_tracking_events 1000000 / 1000000 [━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━] 100 %       290678 rows/s  DONE
 delivery_proofs          1000000 / 1000000 [━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━] 100 %       229975 rows/s  DONE
 proof_verifications          100 / 100     [━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━] 100 %        1.00M rows/s  DONE

✨ Ingestion complete across all tables. Took 16.70 seconds

```

#### Test 2: 20 Million rows in 1 table

6 columns: a UUID PK, a Postgres enum, two VARCHAR/TEXT fields, a boolean, and a timestamp.

```bash
Dependencies for system_event_logs

system_event_logs

Seeding Data (1 tables)

 system_event_logs        20000000 / 20000000 [━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━] 100 %       341407 rows/s  DONE

✨ Ingestion complete across all tables. Took 58.58 seconds

```

#### Test 3: 67 Million rows in 1 table

4 columns, two of them integer arrays — the thinnest schema of the three tests. Generation cost scales with column count ($\Theta(N\cdot C)$), so this is the one that hits 1.06M rows/s, well above Test 1 and Test 2.

```bash
Dependencies for warehouse_shelf_grid

warehouse_shelf_grid

Seeding Data (1 tables)

 warehouse_shelf_grid     67000000 / 67000000 [━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━] 100 %      1057784 rows/s  DONE

✨ Ingestion complete across all tables. Took 63.34 seconds

```

</details>

## Engineering

Every generation path in `deed` — deterministic UUIDs, collision-free unique values, weighted distributions, FK-correlated columns — is built on a named algorithm, analyzed for its actual time complexity, and checked against real measured data:

* [**Algorithms**](docs/algorithms.md) — every non-trivial algorithm `deed` uses, explained from first principles, with worked examples and citations (Feistel ciphers, combinatorial unranking, hash joins, Vose's alias method, and more).
* [**Design**](docs/design.md) — the high/low-level design: components, data flow, and the sequence of what happens on `deed seed`.
* [**Time Complexity Audit**](docs/time-complexity-audit.md) — a method-by-method complexity audit of the codebase, the overall $\Theta(N\cdot C)$ bound derived from it, and real measured data checked against that bound.
