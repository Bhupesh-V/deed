# `deed` — Time Complexity

_First audited 2026-12-25; the hot spots found then were fixed by 2026-12-26; the CHECK-constraint generation entry below was added 2026-12-29._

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
- 4M–8M rows: slope climbs to 1.18–1.57 — Postgres' own per-row index maintenance ($O(\log n)$ per B-tree, several `UNIQUE` indexes per table) starts to show; `deed`'s own generation cost stays the same

## Per-method detail

### Already O(1) — no changes needed

- **`calc.go`'s `Mod128`, `Permute`, `HashCounter`, `TotalCombinations`, `GetNumericDatasetSize`** — pure 128-bit arithmetic via `math/bits`, no loops over input size.
- **`calc.go`'s `DeterministicRatio`** — $O(k)$ where $k$ = `len(colKey)`, a short fixed string like `"table:col"`, so $O(1)$ in practice.
- **`uuid.go`'s Feistel cipher** (`scramble`/`unscramble`/`SeqIdToUUID`) — a fixed 3-round network, $O(1)$. NIST FF1/FF3-1 would be the "proper" cryptographic alternative, but it trades speed for rigor this doesn't need — same $O(1)$, a bigger constant.
- **`fake.go`'s `generateLetterN`** — $O(n)$, $n$ = column length, but $n$ is small and bounded (≤6 effective digits).
- **`stream.go`'s `startWorkerPool`** — $O(N)$ total, $O(N/P)$ wall-clock. Static partition, embarrassingly parallel, rows independent — can't beat this, since emitting $N$ rows takes at least $O(N)$.
- **`postgres.go`'s `Ingest`** — $O(N)$ via the native binary `COPY` protocol, the fastest known bulk-load path.

### What got fixed

**Regex/pattern generation (`fake.go`).** Was $O(N \cdot \text{parse(pattern)})$ across a column — every row re-parsed the pattern, and nested repeats made the capacity computation blow up multiplicatively. Now $O(\text{parse(pattern)})$ once, plus $O(1)$ per row: a `patternCache` on `*Fake` stores the parsed AST and a capacity memo (`map[*syntax.Regexp]int64`) built once per pattern — `regexCapacity`/`decodeRegex`/`decodeConcat`/`decodeRepeat` all read directly from that memo. Checked: 200k `UniqueRegex` calls on the same pattern averaged 368ns/call, clean under `-race` and 10 seconds of fuzzing.

**Dependency tree walk (`resolve.go`).** Was up to $O(2^d)$ on diamond-shaped schemas — the same blowup shape as naive, unmemoized recursive Fibonacci. Now $O(V+E)$: a `treeCache` keyed by table name returns immediately on a repeat visit, short-circuiting what would otherwise be a full re-walk of the shared ancestor's subtree. A second instance of the same bug turned up during verification — reattaching the cached subtree as a child node made `lipgloss/tree` re-render it in full every time it was referenced, moving the blowup from computing the data to rendering it. Fixed by returning a lightweight `"(see above)"` placeholder on cache hits, leaving the real subtree unattached. Checked: a synthetic 30-layer double-diamond schema (would need ~$2^{30}$ calls unmemoized) resolves and renders in under a second.

**Row count lookups (`feed.go`).** Was $O(T\cdot C\cdot d)$ total, redundant across every caller. Now $O(T\cdot C)$: a `rowCountCache sync.Map` on `Feeder`, needed since `GetRowCount` runs concurrently, one goroutine per table. Checked directly: mutated the config after the first call and confirmed the second call still returned the originally cached value.

**FK bounds (`postgres.go`).** Was $O(N)$, a full `COUNT(*)` table scan. Now $O(1)$, no query at all — `GetBounds` was removed from the `Database` interface entirely, since `internal/deed.Start` can derive FK bounds directly from `Ingest`'s own returned row count (bounds always assume a freshly-seeded, 1-based contiguous PK range, the only case `deed` ever handles). Checked live against Postgres: seeded 200 child rows against a 30-row parent, FK range landed exactly at $[1,30]$, zero invalid references.

### What's new: CHECK-constraint generation (`pkg/checkexpr`, `stream.go`)

$O(\text{clause length})$ to parse and analyze, once per table; $O(1)$ per row to generate. `Parse` is a single-pass recursive-descent parse of the `CHECK` clause text; `Analyze` is one tree walk building per-column interval bounds plus union-find co-step groups (path-compressed, near-constant per operation at the tiny sizes a real clause has), with a BFS over the clause's own tiny edge set for column-vs-column relations. All of this runs once per table in `feeder.Prepare`, ahead of row generation — each row then just reads the precomputed plan directly. See `docs/algorithms.md` §9 for the full algorithm.

Checked: `pkg/checkexpr` has its own unit tests plus a native fuzz target (`FuzzParse`) confirming no panics; `internal/stream`'s check-plan tests generate 300–500 rows per CHECK shape (bounds, discrete sets, 2- and 3-column relative chains) and assert every row satisfies the original clause.

---

All of the above verified with `go test ./... -race` passing and no regressions in existing tests, plus the live/synthetic checks noted per entry.
