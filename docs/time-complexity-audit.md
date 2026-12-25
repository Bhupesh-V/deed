# `deed` — Time Complexity Audit

_Date: 2026-12-25_

| File:Method | Current | Verdict | Action / Why |
|---|---|---|---|
| `calc.go`: `Mod128`, `Permute`, `HashCounter`, `TotalCombinations`, `GetNumericDatasetSize` | O(1) | **Leave as is** | Pure 128-bit arithmetic via `math/bits`, no loops over input size. Already optimal. |
| `calc.go`: `DeterministicRatio` | O(k), k=`len(colKey)` | **Leave as is** | `colKey` is a short fixed string (`"table:col"`) → O(1) in practice. |
| `uuid.go`: `scramble`/`unscramble`/`SeqIdToUUID` | O(1) | **Leave as is** | Fixed 3-round Feistel network. NIST FF1/FF3-1 is the only "research" alternative, but it trades speed for crypto rigor you don't need here — same O(1), bigger constant. |
| `fake.go`: `Regex`/`UniqueRegex` | O(N · parse(pattern)) across a column, worse with nested repeats | **Optimize (highest impact)** | `syntax.Parse` reruns every row though the pattern never changes; `regexCapacity` is also recomputed recursively inside `decodeRegex`, multiplicatively for nested repeats. **Fix:** cache parsed AST + precomputed per-node capacity once per pattern (memoization / cached unranking, standard in combinatorial-generation literature). Drops to O(parse(pattern)) once + O(output length) per row. |
| `fake.go`: `generateLetterN` | O(n), n = col length | **Leave as is** | n is small and bounded (≤6 effective digits). |
| `resolve.go`: `GetDependencyTreeUI` | Up to O(2^d) on diamond-shaped schemas | **Optimize (highest impact)** | No memoization keyed by table name — shared ancestors get fully re-traversed per incoming path (classic overlapping-subproblems blowup). **Fix:** memoize `(tree, Dependencies[table])` per table on first full resolution — turns it into the standard O(V+E) DAG transitive-closure DP. |
| `feed.go`: `GetRowCount` | O(T·C·d) total (redundant across callers) | **Optimize (medium impact)** | Called once per table from `validateSchema` *and* again from `AutoCappedCounts`, each re-walking the FK chain. **Fix:** memoize with a `map[string]int64` cache on `Feeder` → O(T·C) total. |
| `stream.go`: `startWorkerPool` | O(N), O(N/P) wall-clock | **Leave as is** | Static partition, embarrassingly parallel, rows independent. Can't beat O(N) — you must emit N rows. Optimal already. |
| `postgres.go`: `Ingest` (COPY) | O(N) | **Leave as is** | Native binary `COPY` protocol — fastest known bulk-load path, strictly better than batched `INSERT`. |
| `postgres.go`: `GetBounds` | O(N) full table scan (`COUNT(*)`) | **Optimize (easy win)** | Re-derives a count your own `Ingest` call already returned as `totalInserted`. **Fix:** use `totalInserted` directly instead of re-querying → O(1), zero extra scan. |

## Priority order

1. `fake.go` regex caching — hottest path, hit once per row per regex column.
2. `resolve.go` dependency memoization — scales badly on real-world diamond schemas.
3. `postgres.go` `GetBounds` — trivial fix, removes a full scan per table.
4. `feed.go` `GetRowCount` memoization — smaller win, same technique as #2.
