# `deed` — Time Complexity Audit

_Audited: 2026-12-25. All four "Optimize" findings fixed: 2026-12-26._

## Overall

**Symbols:**

- $N$ — total rows requested, across every table
- $C$ — columns per row
- $V$, $E$ — tables / FK edges in the dependency graph
- $M$ — total bridge-table rows read while building correlated-FK indexes
- $L$ — longest FK dependency chain between tables
- $P$ — CPU cores in the worker pool

**Total work**, composing the per-method findings below:

- Dependency walk: $O(V+E)$, once per run
- Per-table setup: $O(C)$, plus $O(M)$ for correlated FK bridges
- Row generation: $O(1)$ per column
- Insert: $O(N)$ via `COPY`
- In practice $V$, $E$, $M$ stay in the tens to low thousands; $N$ runs into the millions — the row-generation term dominates

$$W = O(V+E) + O(M) + O(N\cdot C) = \Theta(N\cdot C)$$

- Linear in output size, and that's the floor: an algorithm that has to write $N\cdot C$ values can't run faster than $\Omega(N\cdot C)$ — the bound every [output-sensitive algorithm](https://en.wikipedia.org/wiki/Output-sensitive_algorithm) is measured against

**Parallel runtime:**

- Worker-pool parallelism (`runtime.NumCPU()`, `stream.go`) splits $W$ across $P$ cores
- Rows within a table are independent, so the span (the longest chain of work that can't be parallelized away) is just $O(L\cdot C)$
- [Brent's law](https://en.wikipedia.org/wiki/Analysis_of_parallel_algorithms#Execution_on_a_limited_number_of_processors) bounds the runtime on $P$ processors by work-over-processors plus that span:

$$T_P = O\!\left(\frac{N\cdot C}{P} + L\cdot C\right)$$

- $L$ stays small and fixed as $N$ grows, so adding cores keeps paying off at close to linear speedup — the [Gustafson's law](https://en.wikipedia.org/wiki/Gustafson%27s_law) regime, where the parallel portion of the work scales up together with the problem size

## Real-world check

Ran `deed seed --tables=proof_verifications` against the 9-table schema in `tests/postgres` (6-level FK chain), scaling $N$ from 2k to 1M on a throwaway Postgres container, truncating between runs:

| $N$ | total rows | wall time | rows/s |
|---|---|---|---|
| 2,000 | 16,200 | 0.24s | 66,268 |
| 8,000 | 64,200 | 0.53s | 120,845 |
| 32,000 | 256,200 | 1.33s | 192,427 |
| 128,000 | 1,024,200 | 5.01s | 204,380 |
| 512,000 | 4,096,200 | 25.61s | 159,953 |
| 1,024,000 | 8,192,200 | 76.13s | 107,613 |

Log-log slope of wall time vs. total rows (1.0 = $\Theta(N)$):

- 2k–32k rows: slope 0.56–0.66 — fixed process/connection startup cost dominates at this size
- 256k–1M rows: slope **0.96** — matches $\Theta(N)$
- 4M–8M rows: slope climbs to 1.18–1.57 — Postgres' own per-row index maintenance ($O(\log n)$ per B-tree, several `UNIQUE` indexes per table) starts to show, not a change in `deed`'s own generation cost

## Per-method detail

| File:Method | Current | Action / Why |
|---|---|---|
| `calc.go`: `Mod128`, `Permute`, `HashCounter`, `TotalCombinations`, `GetNumericDatasetSize` | O(1) | **Leave as is.** Pure 128-bit arithmetic via `math/bits`, no loops over input size. Already optimal. |
| `calc.go`: `DeterministicRatio` | O(k), k=`len(colKey)` | **Leave as is.** `colKey` is a short fixed string (`"table:col"`) → O(1) in practice. |
| `uuid.go`: `scramble`/`unscramble`/`SeqIdToUUID` | O(1) | **Leave as is.** Fixed 3-round Feistel network. NIST FF1/FF3-1 is the only "research" alternative, but it trades speed for crypto rigor you don't need here — same O(1), bigger constant. |
| `fake.go`: `Regex`/`UniqueRegex` | Was O(N · parse(pattern)) across a column, worse with nested repeats. Now O(parse(pattern)) once + O(1) map lookup per row. | **Fixed.** Added a `patternCache` on `*Fake` keyed by pattern string, storing the parsed AST plus a `map[*syntax.Regexp]int64` capacity memo built once per pattern. `regexCapacity`/`decodeRegex`/`decodeConcat`/`decodeRepeat` now take that memo instead of recomputing — fixes the nested-repeat multiplicative blowup too, not just the per-row re-parse. Verified: 200k `UniqueRegex` calls on the same pattern averaged 368ns/call; clean under `-race` and 10s of fuzzing. |
| `fake.go`: `generateLetterN` | O(n), n = col length | **Leave as is.** n is small and bounded (≤6 effective digits). |
| `resolve.go`: `GetDependencyTreeUI` | Was up to O(2^d) on diamond-shaped schemas. Now O(V+E): each table resolved once. | **Fixed.** Added a `treeCache` keyed by table name; a cache hit returns immediately instead of re-walking. Caught a second instance of the same bug during verification: reattaching the cached subtree as a child node made `lipgloss/tree` re-render it in full on every reference, moving the O(2^d) blowup from data computation to display — fixed by returning a lightweight `"(see above)"` placeholder on cache hits instead of the real subtree, since `Dependencies[table]` is already complete regardless of which tree object is returned. Verified: a synthetic 30-layer double-diamond schema (would need ~2^30 calls unmemoized) resolves and renders in under a second. |
| `feed.go`: `GetRowCount` | Was O(T·C·d) total (redundant across callers). Now O(T·C) total. | **Fixed.** Added a `rowCountCache sync.Map` on `Feeder` (a plain map would race — `GetRowCount` runs concurrently, one goroutine per table). Verified memoization directly: mutating the config after the first call and confirming the second call still returns the originally cached value. |
| `stream.go`: `startWorkerPool` | O(N), O(N/P) wall-clock | **Leave as is.** Static partition, embarrassingly parallel, rows independent. Can't beat O(N) — you must emit N rows. Optimal already. |
| `postgres.go`: `Ingest` (COPY) | O(N) | **Leave as is.** Native binary `COPY` protocol — fastest known bulk-load path, strictly better than batched `INSERT`. |
| `postgres.go`: `GetBounds` | Was O(N) full table scan (`COUNT(*)`). Now O(1), no query at all. | **Fixed.** Removed `GetBounds` from the `Database` interface and the postgres adapter entirely — `internal/deed.Start` now derives FK bounds directly from `Ingest`'s already-returned `totalInserted` (valid since bounds assume a freshly-seeded, 1-based contiguous PK range, which is the only case `deed` ever handles). Verified live against Postgres: seeded 200 child rows against a 30-row parent, FK range landed exactly at `[1,30]`, zero invalid references. |
| `pkg/checkexpr`: `Parse`/`Analyze`; `stream.go`: `resolveCheckGroups`/`generateFromCheckPlan` | O(clause length) to parse + analyze, once per table; O(1) per row to generate | **New, already O(1)-per-row.** `Parse` is a single-pass recursive-descent parse of the `CHECK` clause text; `Analyze` is one tree walk building per-column interval bounds plus union-find co-step groups (path-compressed, near-constant per operation at the tiny sizes a clause actually has) and, for column-vs-column relations, a BFS over the clause's own tiny edge set. All of this runs once per table in `feeder.Prepare`, ahead of row generation — each row then just reads the precomputed plan directly. See `docs/algorithms.md` §9. Verified: `pkg/checkexpr` has its own unit tests plus a native fuzz target (`FuzzParse`) confirming no panics; `internal/stream`'s check-plan tests generate 300–500 rows per CHECK shape (bounds, discrete sets, 2- and 3-column relative chains) and assert every row satisfies the original clause. |

All four audit findings plus the CHECK-constraint addition verified with `go test ./... -race` passing and no regressions in existing tests, plus the live/synthetic checks noted per row above.
