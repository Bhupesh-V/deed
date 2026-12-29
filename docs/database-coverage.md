# Database Coverage

What `deed` supports today, broken down by database engine, column type, and constraint/modifier. Entries marked *(Planned)* aren't implemented yet.

## PostgreSQL

### Column Types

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
| **JSON** | ✅ | `json`, `jsonb` |
| **Binary** | ✅ | `bytea` (deterministic placeholder bytes, not randomized binary content) |
| **Ranges** | ⏳ | `int4range`, `numrange`, `tsrange`, `tstzrange`, `daterange` *(Planned)* |
| **Full-Text** | ⏳ | `tsvector`, `tsquery` *(Planned)* |
| **Geometric** | ⏳ | `point`, `line`, `lseg`, `box`, `path`, `polygon`, `circle` *(Planned)* |
| **Bit Strings** | ⏳ | `bit`, `bit varying` *(Planned)* |
| **Composite** | ⏳ | User-defined composite types *(Planned)* |

### Constraints & Modifiers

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
| **Check Constraints** | ✅ | Common shapes only — value ranges, `IN`/enum lists, `end > start`-style column comparisons. Arithmetic-blended, `OR`, and `NOT IN`/`NOT BETWEEN` clauses fall back to ordinary generation. See `docs/algorithms.md` §9 |
| **Exclusion Constraints** | ⏳ | *(Planned)* |
| **Timing Modifiers** | ⏳ | `DEFERRABLE`, `INITIALLY DEFERRED / IMMEDIATE` *(Planned)* |

## MySQL

Not yet supported. `deed`'s `database.Database` interface is engine-agnostic (see `database/database.go`), so adding a MySQL adapter doesn't require changes to the generation/resolution logic — only a new implementation under `database/mysql`, mirroring `database/postgres`.
