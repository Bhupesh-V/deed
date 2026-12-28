<div align="center">

# 🌱 deed

`Effortless targeted database seeding for query optimization & performance testing`

[![License: AGPL v3](https://img.shields.io/github/license/Bhupesh-V/deed)](LICENSE)
[![Go version](https://img.shields.io/github/go-mod/go-version/Bhupesh-V/deed)](go.mod)
[![Go Report Card](https://goreportcard.com/badge/github.com/Bhupesh-V/deed)](https://goreportcard.com/report/github.com/Bhupesh-V/deed)

[Key Features](#why) • [How deed Compares](#how-deed-compares) • [Ideal Workflow](#ideal-workflow) • [Configuration](#deed-config) • [Performance](#performance) • [Engineering](#engineering)



https://github.com/user-attachments/assets/2868301c-572b-4b92-82a9-5de7853e0002


</div>

---

## Why?

* **Zero Prod Data Access:** `deed` reads your schema and generates data that never existed in a real customer record. It's synthetic from the first byte, so there's nothing to leak, review, or get compliance sign-off for.
* **Optimizing at Scale:** Your app is growing and your database is pulling heavy weight. You need realistic volume to continuously benchmark and refine your **SQL queries** and **indexes**.
* **Realistic Load Testing:** You need a quick, painless way to generate massive datasets locally without spending days writing custom seed scripts.

> [!IMPORTANT]
> `deed` only ever talks to the database connection you give it. No telemetry. No account. No API key. Your schema and generated data stay on your own infrastructure.

## Why not?

* You already have unrestricted access to a fully populated, compliant production database dump.
* Your workflow relies entirely on strict double-validation of business logic at the UI/API layer for test data.

## How deed Compares

| | Hand-rolled scripts / Faker | Anonymized prod dump | SaaS synthetic-data generators | `deed` |
| :--- | :---: | :---: | :---: | :---: |
| Real data ever leaves your infra | — | Sometimes (export/dump) | Usually (schema + samples uploaded) | Never |
| Foreign-key & relationship aware | Manual, per-script | Yes (it's real data) | Varies | Automatic, from your schema |
| Weighted / realistic value distributions | Manual | Yes (it's real data) | Varies | Built-in |
| Verified to scale (rows) | Depends on the script | Limited to what prod already has | Varies, often gated by pricing tier | 67M+ (see [Performance](#performance)) |
| Keeps up as schema changes | You maintain it by hand | N/A | Vendor-side | Schema-driven, detected automatically |
| Setup | Custom code, every project | Compliance review, every time | Account + API integration | Single CLI + a config file |


## 📦 Installation

```bash
# TODO: Not ready for a stable release
```

## 🗄️ Database Coverage

### PostgreSQL

#### **Column Types**

| Category | Status | Supported Types |
| :--- | :---: | :--- |
| **Numeric** | ✅ | `int2`, `int4`, `int8`, `numeric`, `decimal`, `float4`, `float8`, `serial`, `bigserial` |
| **Character** | ✅ | `varchar`, `char`, `text`, `bpchar` |
| **Boolean** | ✅ | `boolean` |
| **UUID** | ✅ | `uuid` |
| **Arrays** | ✅ | `text[]`, `int[]`, etc. |
| **Network** | ✅ | `inet`, `cidr`, `macaddr`, `macaddr8` |
| **Enum** | ✅ | Custom `ENUM` types |
| **Date & Time** | ✅ | `date`, `time`, `timetz`, `timestamp`, `timestamptz`, `interval` |
| **JSON** | ⏳ | `json`, `jsonb` *(Planned)* |
| **Binary** | ⏳ | `bytea` *(Planned)* |
| **Ranges** | ⏳ | `int4range`, `numrange`, `tsrange`, `tstzrange`, `daterange` *(Planned)* |
| **Full-Text** | ⏳ | `tsvector`, `tsquery` *(Planned)* |
| **Geometric** | ⏳ | `point`, `line`, `lseg`, `box`, `path`, `polygon`, `circle` *(Planned)* |
| **Bit Strings** | ⏳ | `bit`, `bit varying` *(Planned)* |
| **Composite** | ⏳ | User-defined composite types *(Planned)* |

#### **Constraints & Modifiers**

| Constraint / Feature | Status | Notes / Sub-features |
| :--- | :---: | :--- |
| **Primary Key** | ✅ | Supported |
| **Not Null** | ✅ | Supported |
| **Unique** | ✅ | Supported |
| **Default Expressions** | ✅ | Supported |
| **Generated Columns** | ✅ | `GENERATED AS IDENTITY`, `GENERATED ALWAYS AS (...) STORED` |
| **Simple Foreign Key** | ✅ | Resolved across parent dependencies |
| **Composite Foreign Key** | ⏳ | *(Planned)* |
| **Self-Referencing FK** | ⏳ | *(Planned)* |
| **Check Constraints** | ⏳ | *(Planned)* |
| **Exclusion Constraints** | ⏳ | *(Planned)* |
| **Timing Modifiers** | ⏳ | `DEFERRABLE`, `INITIALLY DEFERRED / IMMEDIATE` *(Planned)* |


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

To customize how mock data is generated, create a `deed.json` file in your project directory:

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
          // Define business logic requirements using RE2-compatible regex
          "pattern": "^[a-zA-Z0-9_-]{3,30}$"
        },
        "password_hash": {
          "pattern": "^\\$2[ayb]\\$[0-9]{2}\\$[A-Za-z0-9./]{53}$"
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
        }
      }
    }
  }
}
```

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

### Summary from test runs

| Target Dataset | Tables Ingested | Total Rows | Execution Time |
| :--- | :---: | :---: | :---: |
| **Complex Relational Tree** | 10 tables | **5.00M+** | **16.70s** |
| **Single Table** | 1 table | **20.00M** | **58.58s** |
| **Massive Flat Ingestion** | 1 table | **67.00M** | **63.34s** |

<details>
<summary><b>View Test Run Output</b></summary>

#### Test 1: 1M rows across 5 root tables (10 total resolved dependencies)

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

```bash
Dependencies for system_event_logs

system_event_logs

Seeding Data (1 tables)

 system_event_logs        20000000 / 20000000 [━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━] 100 %       341407 rows/s  DONE

✨ Ingestion complete across all tables. Took 58.58 seconds

```

#### Test 3: 67 Million rows in 1 table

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
