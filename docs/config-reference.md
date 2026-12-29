# deed.json Config Reference

Every field `deed.json` supports, exactly how they interact, and what
`deed config init` fills in automatically. See the README's
[Deed Config](../README.md#deed-config) section for a quick-start example —
this doc is the complete reference.

## Generating a starter config

```bash
deed config init --dsn "postgres://user:pass@host:port/db" --output deed.json
```

Connects to the database, reads the real schema, and writes one `ColumnRule`
per column that needs one — columns that would generate identically with no
config at all are left out entirely, keeping the generated file short. The
defaults it fills in (`internal/config/generate.go`):

| Column shape | Auto-filled rule |
| :--- | :--- |
| Any nullable column | `nullPercentage: 10` |
| `boolean` | `truePercentage: 50, falsePercentage: 50` |
| `json` / `jsonb` | `spec: {}` |
| `schema_migrations` table | added to the top-level `ignore` list |

Everything else is left for you to add by hand — `pattern`, `weights`, and
row `count` overrides aren't inferable from the schema alone.

## Top-level fields

| Field | Type | Required | Notes |
| :--- | :--- | :---: | :--- |
| `version` | string | yes | Always `"1"` today — a placeholder reserved for a future format change. `deed` currently ignores its value entirely. |
| `ignore` | array of strings | no | Table names excluded from generation entirely, even if requested via `--tables` or pulled in as a dependency. |
| `tables` | object | yes | Map of table name → [`TableRule`](#tablerule). |

Config files are parsed strictly (`internal/config/config.go`'s
`DisallowUnknownFields`): an unrecognized top-level or column-rule field
surfaces immediately as a JSON load-time error. If `deed` refuses to start
with a parse error, check for a misspelled field name first.

## `TableRule`

| Field | Type | Notes |
| :--- | :--- | :--- |
| `count` | integer | Row count for this table, overriding the CLI's `--count` flag. Omit to use the CLI default. May be reduced automatically below what you asked for if a `UNIQUE` column's value space can't fit that many rows — `deed` warns when this happens. |
| `columns` | object | Map of column name → [`ColumnRule`](#columnrule). Columns you don't mention get `deed`'s ordinary type-based generation with no rule applied. |

## `ColumnRule`

| Field | Type | Applies to | Notes |
| :--- | :--- | :--- | :--- |
| `pattern` | string | any string-like column | A Go `regexp` (RE2 dialect — no backreferences, no lookaround) describing every value this column may take. `deed` picks a different matching string for every row with no collision check needed; see `docs/algorithms.md` §5 for how. Mutually exclusive with `weights`. |
| `weights` | object (string → number) | any column | Picks one key per row with probability proportional to its value — `{"PAID": 60, "PENDING": 10}` skews roughly 6x toward `"PAID"`. Weights don't need to sum to 100; they're normalized internally. Mutually exclusive with `pattern`. |
| `nullPercentage` | number (0–100) | any nullable column | Percent of rows that get `NULL` for this column. Checked before every other rule below — if a row rolls `NULL`, nothing else in this table applies to it for that column. |
| `truePercentage` | number (0–100) | `boolean` only | Percent of *all* rows that get `true` — the same basis `nullPercentage` uses. See [boolean columns](#boolean-columns-truepercentage--falsepercentage--nullpercentage) below for exactly how this combines with `falsePercentage` and `nullPercentage`. |
| `falsePercentage` | number (0–100) | `boolean` only | Only used to compute `truePercentage` when `truePercentage` is left at 0 — see below. If both are set explicitly, this value is ignored and `false`'s share is whatever's left over instead. |
| `spec` | raw JSON | `json` / `jsonb` only | Used verbatim as the value for every row of this column. Ignored on any other column type. |

### Precedence: what happens when more than one thing could apply

For a given column, `deed` decides what to generate in this order, stopping
at the first match:

1. **`nullPercentage` roll** — if it fires, the row gets `NULL` and nothing
   below is consulted.
2. **`weights`**, if set.
3. **`pattern`**, if set (and `weights` wasn't).
4. **Foreign key** — if the column references another table, that
   relationship is always resolved automatically; this isn't configurable.
5. **`CHECK` constraint** — if the database schema has a `CHECK` on this
   column that `deed` understands (value ranges, `IN`-style lists,
   column-vs-column comparisons — see `docs/algorithms.md` §9) and no rule
   above already claimed the column, the generated value automatically
   satisfies it.
6. **Type-based default** — a sequential integer, a shuffled UUID, an
   incrementing timestamp, and so on, with no configuration needed.

Steps 4–6 need no entry in `deed.json` at all — they're automatic. The only
genuine conflict to watch for is `pattern` vs. `weights` on the same column
(step 2 silently wins if both happen to be set).

### Boolean columns: `truePercentage` / `falsePercentage` / `nullPercentage`

These three combine into one three-way split of every row for that column,
in this order: `NULL` first, then `true`, then `false` fills whatever
percentage is left over. All three are percentages of the **same total row
count** — three adjacent slices of one 0–100% range, each measured against
the full row count:

- **`nullPercentage`** claims its slice first (defaults to 0 if omitted).
- **`truePercentage`**, if set, claims the next slice directly, measured
  against that same full row count — the same basis `nullPercentage` uses.
- **`falsePercentage`** is only ever used as a fallback to *compute*
  `truePercentage` when `truePercentage` is left at 0 (`truePercentage =
  100 - nullPercentage - falsePercentage`). **If you set both
  `truePercentage` and `falsePercentage` explicitly, `falsePercentage`'s
  value is silently ignored** — `deed` uses `truePercentage` as given and
  computes `false`'s share as whatever's left over (`100 - nullPercentage -
  truePercentage`), never the number you typed into `falsePercentage`.
- Leaving both unset (even with `nullPercentage` set) falls back to a plain
  alternating `true`/`false` pattern with no null-aware splitting.

Example: `nullPercentage: 10, truePercentage: 60` → 10% `NULL`, 60% `true`, 30% `false`.

## Example: every field in use

```jsonc
{
  "version": "1",
  "ignore": [
    "schema_migrations",
    "audit_log"
  ],
  "tables": {
    "orders": {
      "count": 5000,
      "columns": {
        "order_number": {
          "pattern": "^ORD-[0-9]{8}$"
        },
        "status": {
          "weights": {
            "PAID": 60,
            "SHIPPED": 20,
            "PENDING": 10,
            "CANCELLED": 10
          }
        },
        "is_gift": {
          "truePercentage": 30,
          "nullPercentage": 5
        },
        "notes": {
          "nullPercentage": 80
        },
        "metadata": {
          "spec": {
            "source": "web"
          }
        }
      }
    }
  }
}
```
