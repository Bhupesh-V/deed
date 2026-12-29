# Algorithms in `deed`

Nine algorithms behind `deed`'s data generation.
Each entry explains the problem two ways — why `deed` specifically needs
it, then the general math/CS version of the same problem — followed by a
tiny example, the math behind it with a verified worked example, and where
to find it in the code.

Orchestration-level concerns — how `deed` parallelizes work across tables
and within a table — live in `design.md`, since those are system design
decisions in their own right, separate from the algorithms below.

## Prerequisites

The vocabulary the entries below assume.

- **Modular arithmetic (`mod`)** — the remainder after division. `17 mod 5 =
  2`. Shows up everywhere here because it's how you turn "any number" into
  "a number within a fixed range" without an `if` statement.
- **Bitwise operations** — XOR (`^`), AND (`&`), OR (`|`), and shifts (`<<`,
  `>>`) operate directly on the individual bits of a number.
  XOR in particular: `a ^ b ^ b = a`, which is why it shows up in anything
  reversible (like a cipher).
- **Positional number systems (bases)** — decimal is base-10 (digits 0–9,
  each position worth 10x the one before it). Binary is base-2. Nothing
  stops you from using 52 letters as "digits" instead — same idea, different
  alphabet.
- **Big-O notation** — a way of describing how an algorithm's cost grows
  with input size, ignoring constant factors. O(1) means "same cost no
  matter how big the input is"; O(k) means "cost grows in proportion to k."
- **Basic probability / weighted distributions** — if four outcomes have
  weights 60/20/10/10, their probabilities are 60%/20%/10%/10%. A "uniform
  random ratio in [0,1)" just means any value in that range is equally
  likely to come up.
- **Graphs and trees** — a set of nodes connected by edges (here: tables
  connected by foreign keys). A tree is a graph with no cycles; "parent" and
  "child" describe the direction of a dependency.
- **Recursion** — a function that calls itself on a smaller piece of the
  problem until it hits a base case. Used here to walk both the dependency
  graph and a parsed regex pattern.
- **Regular expressions (regex)** — a pattern language for matching strings,
  built from literals (`ORD-`), character classes (`[0-9]`), repetition
  (`{4}`, `*`, `+`), and alternation (`a|b`). Each of those has a well-defined
  parse tree, which is what section 5 operates on.

## 1. Feistel cipher — turns sequential IDs into scrambled UUIDs

**Use-case:** `deed` tracks rows with a plain internal counter
— 1, 2, 3... — because that's simple and fast. But handing that counter
straight out as a UUID would let anyone looking at the seeded data guess
"row 6 comes right after row 5," which real data never looks like. `deed`
also needs row 5 to get the *exact same* UUID every time you re-run the
same seed command, so test fixtures stay reproducible.

**The general problem:** Turn a sequential counter into a scrambled-looking
value of the same size, with no two counters ever producing the same
output and no lookup table stored anywhere — a reversible, deterministic
shuffle.

**Example:** Split a number into a left half and a right half. Mix the right
half into the left, then mix that new left half into the right, three times
over. Row 1 and row 2 come out looking completely unrelated, but running the
same row number through again always gives back the exact same result.

![Feistel cipher diagram](images/feistel-cipher.png)
([diagram source](images/feistel-cipher.mmd))

**Math:** Each round XORs one half with a function of the other half and a
round key:

$$R' = R \oplus F(L, K_1), \quad L' = L \oplus F(R', K_2), \quad R'' = R' \oplus F(L', K_3)$$

where $F(x, K) = (x \times \phi) \oplus K \pmod{2^{32}}$ and $\phi$ =
`0x9E3779B9` (Knuth's multiplicative constant).

Worked example, verified by running the real code:

```
SeqIdToUUID(1) = 884c5898-3e62-4068-8088-000000000000
SeqIdToUUID(2) = a2b2efc3-5056-40db-80b8-000000000000
SeqIdToUUID(3) = 44fb550a-4629-409b-8068-000000000000
```

Three consecutive row numbers, three unrelated-looking UUIDs — but
`SeqIdToUUID(1)` always comes back identical on every run.

**Where:** `pkg/uuid/uuid.go` — `feistelRound`, `scramble`, `SeqIdToUUID`.

**Source:** [Feistel cipher — Wikipedia](https://en.wikipedia.org/wiki/Feistel_cipher)

## 2. 128-bit modular multiplication — shuffles tens of millions of rows without a shuffled list

**Use-case:** When `deed` fills a UNIQUE or foreign-key column
across millions of rows, every row needs its own distinct value from a
fixed range. Mapping row 1→1, row 2→2 sequentially would avoid collisions,
but makes every relationship in the seeded data look artificially tidy —
real data is messier. Picking randomly and retrying on collision also gets
slower the fuller the range gets.

**The general problem:** Assign each of N row numbers a distinct value from
a same-sized range, in shuffled order — like dealing a full deck of cards
with no repeats — without pre-building or storing the full shuffled list,
especially once N is in the tens of millions.

**Example:** Instead of pre-shuffling a list, each row asks "where do I go?"
and gets the answer from a single multiply-and-remainder calculation. Every
row gets a different answer, computed on the spot, with no shuffled list
ever stored.

**Math:**

$$\text{pos} = (\text{counter} \times P) \bmod M$$

where $P = 2305843009213693951$ (a large prime) and $M$ is the size of the
range being shuffled. The multiplication produces a 128-bit intermediate
result (`counter × P` can exceed 64 bits), which `Mod128` reduces back down
to a value under $M$ without ever materializing a 128-bit integer type.

Worked example ($M = 10000$), verified by running the real code:

```
Permute(1, 10000) = 3951
Permute(2, 10000) = 7902
Permute(42, 10000) = 5942
```

Note: for very small $M$ (e.g. `Permute(c, 10)`), this particular prime
happens to map several small counters to themselves — harmless at the row
counts `deed` targets, but worth knowing if you ever eyeball this function
against a tiny range and wonder why it looks unshuffled.

**Where:** `pkg/calc/calc.go` — `Mod128`, `Permute`.

**Source:** [Barrett reduction — Wikipedia](https://en.wikipedia.org/wiki/Barrett_reduction)
(the technique this is adapted from; original paper: P. Barrett, *Implementing
the Rivest Shamir and Adleman Public Key Encryption Algorithm on a Standard
Digital Signal Processor*, CRYPTO 1986)

## 3. Hashed ratio (FNV-1a + murmur3 finalizer) — a repeatable weighted coin flip per row

**Use-case:** `deed` generates rows in parallel, across many
CPU cores, in no particular order. It still needs to decide things like
"should row 42's `email` column be NULL?" the exact same way every time you
re-run the same seed command — without any one worker remembering what
another worker decided for a different row.

**The general problem:** Turn an (id, category) pair into a number that
looks randomly spread across `[0,1)`, while actually being a pure, stateless
function of its inputs — same inputs always give the same output, with
nothing shared or remembered between calls.

**Example:** Feed `(row number, column name)` through a hash function and get
back a number between 0 and 1. Row 42 always lands on the same number, so
re-running `deed` produces identical output — but across many rows, the
numbers spread evenly across the full 0–1 range.

**Math:** FNV-1a accumulates one byte at a time:

$$h \leftarrow (h \oplus b) \times 1099511628211 \quad \text{for each byte } b \text{ of colKey, then of rowIndex}$$

followed by murmur3's `fmix64` finalizer (three xor-shift/multiply rounds,
needed for full avalanche — see the bug writeup in `calc.go`), then:

$$\text{ratio} = \frac{h \,\&\, \text{0xFFFFFF}}{2^{24}}$$

Worked example, verified by running the real code:

```
DeterministicRatio(1,  "users:email") = 0.195359
DeterministicRatio(2,  "users:email") = 0.877714
DeterministicRatio(42, "users:email") = 0.546354
```

With `nullPercentage: 50` (threshold 0.5), row 1 (0.195 < 0.5) becomes NULL;
rows 2 and 42 (both > 0.5) don't.

**Where:** `pkg/calc/calc.go` — `DeterministicRatio`.

**Source:** [FNV hash — official spec, isthe.com](https://www.isthe.com/chongo/tech/comp/fnv/)
/ [RFC 9923](https://datatracker.ietf.org/doc/rfc9923/); finalizer:
[MurmurHash3 — original source, Austin Appleby](https://github.com/aappleby/smhasher/blob/master/src/MurmurHash3.cpp)

## 4. Alias method (Vose's algorithm) — instant weighted dice rolls

**Use-case:** `deed` lets you weight a column's values — e.g.
an `orders` table where 60% of rows should be `PAID`, 20% `SHIPPED`, 10%
`PENDING`, 10% `CANCELLED` — and has to make that weighted pick for every
one of potentially millions of rows. Rescanning the weight list on every
single row would get slower the more possible values a column has.

**The general problem:** Roll a weighted die with any number of sides, as
fast as a fair coin flip, no matter how many sides it has or how skewed the
weights are.

**Example:** Build a small lookup table once, up front, for the four
outcomes and their weights. After that, every single roll is one lookup,
however many outcomes there are.

![Alias method diagram](images/alias-method.png)
([diagram source](images/alias-method.mmd))

**Math:** Setup scales each weight so the average is 1, for $k$ outcomes
with total weight $\sum w$:

$$\text{scaled}_i = w_i \times \frac{k}{\sum w}$$

then pairs each under-1 ("small") entry with an over-1 ("large") entry until
every bucket's `prob[]`/`alias[]` is filled (see Vose's paper for the pairing
loop). Sampling a ratio $r \in [0,1)$:

$$i = \lfloor r \times k \rfloor, \quad \text{frac} = r \times k - i$$

$$\text{outcome} = \begin{cases} i & \text{frac} < \text{prob}[i] \\ \text{alias}[i] & \text{otherwise} \end{cases}$$

Worked example, verified by running the real code — weights `CANCELLED: 10,
PAID: 60, SHIPPED: 20, PENDING: 10` sampled 10,000 times with evenly spaced
ratios:

```
CANCELLED: 1000   (target 10%, got 10.00%)
PAID:      5998   (target 60%, got 59.98%)
SHIPPED:   2001   (target 20%, got 20.01%)
PENDING:   1001   (target 10%, got 10.01%)
```

**Where:** `pkg/calc/alias.go` — `NewAliasTable`, `Sample`.

**Source:** M. D. Vose, [*A Linear Algorithm For Generating Random Numbers
With a Given Distribution*](https://doi.org/10.1109/32.92917), IEEE
Transactions on Software Engineering, 1991; walkthrough:
[Keith Schwarz — Darts, Dice, and Coins](https://www.keithschwarz.com/darts-dice-coins/)

## 5. Combinatorial unranking — collision-free values from a regex pattern

**Use-case:** `deed` lets you give a UNIQUE column a regex
pattern — e.g. an order number `ORD-####` — and has to produce a different
matching string for every one of potentially millions of rows, without ever
repeating one, and without keeping a growing "already used" set in memory
to check against (that set would only get slower and bigger as rows pile
up).

**The general problem:** A pattern like `^ORD-[0-9]{4}$` matches exactly
10,000 strings (`ORD-0000` through `ORD-9999`). Given the Nth such string is
wanted, produce it directly — without generating or checking any of the
strings before it.

**Example:** `deed` first works out there are exactly 10,000 possible
matches, then scrambles the row number into a random-looking position in
`[0, 10000)` using the same shuffle from #2, and finally treats the pattern
like an odometer to turn that scrambled position into the Nth matching
string — every row gets a guaranteed different string, with no lookup table
and no collision check needed.

![Regex unranking diagram](images/regex-unranking.png)
([diagram source](images/regex-unranking.mmd))

**Math:** Capacity is defined by a recurrence relation over the pattern's
parse tree structure itself, each node's capacity built from its children's:

$$\text{cap(concat)} = \prod_i \text{cap}(\text{sub}_i), \qquad \text{cap(alternate)} = \sum_i \text{cap}(\text{sub}_i), \qquad \text{cap(repeat}\{min,max\}) = \sum_{k=min}^{max} \text{cap(sub)}^k$$

The repeat case is where an unmemoized version blows up: computing
$\text{cap(sub)}^k$ for every $k$ needs $\text{cap(sub)}$ itself, and if
`sub` is *also* a repeat node, that recomputation compounds multiplicatively
at every nesting level. `deed` fixed this with a
`map[*syntax.Regexp]int64` memo built once per pattern (see
`docs/time-complexity-audit.md`).

For `^ORD-[0-9]{4}$` = `Concat[Literal("ORD-"), Repeat([0-9], 4, 4)]`:
$\text{cap(Literal)} = 1$, $\text{cap}([0\text{-}9]) = 10$,
$\text{cap(Repeat\{4\})} = 10^4 = 10000$, total $= 1 \times 10000 = 10000$.

The decode step mixed-radix-decodes the *scrambled* index against that
capacity. Worked example, verified by running the real code:

```
EstimateRegexCapacity("^ORD-[0-9]{4}$") = 10000
Permute(42, 10000)    = 5942   ->  UniqueRegex(42, pattern)    = "ORD-5942"
Permute(0, 10000)     = 0      ->  UniqueRegex(0, pattern)     = "ORD-0000"
Permute(9999, 10000)  = 6049   ->  UniqueRegex(9999, pattern)  = "ORD-6049"
```

(Row 0 happens to always scramble to position 0 — a property of the shuffle
in #2, carried through unchanged by the regex code.)

**Where:** `pkg/fake/fake.go` — `UniqueRegex`, `regexCapacity`, `decodeRegex`.

**Source:** [Combinatorial number system — Wikipedia](https://en.wikipedia.org/wiki/Combinatorial_number_system)
(ranking/unranking background)

## 6. Mixed-radix base-52 encoding — unique strings without digits

**Use-case:** When a text column has no pattern configured,
`deed` still has to fill it with something that looks like a unique value
per row, using only letters, for however many rows you ask for — without a
lookup table tracking what's already been used.

**The general problem:** Represent a number using an alphabet of letters —
the same idea as decimal using 0–9, just with a different, reversible
"alphabet."

**Example:** The row number is first scrambled with a small multiply-and-remainder
step (the same shuffling idea as #2, done locally within the 52-letter
space), then the scrambled number is decoded into letters the same way a
car odometer turns a number into digits, with the "digits" drawn from the
52 letters of the alphabet.

**Math:** For an $n$-letter string, $M = 52^n$ (capped at $n=6$). The
scramble step computes:

$$A = \lfloor M/3 \rfloor \text{ (nudged odd and coprime to 13)}, \qquad C = \lfloor M/7 \rfloor \mathbin{|} 1$$

$$\text{scrambled} = (\text{idx} \bmod M) \times A + C \pmod M$$

then extracts $n$ base-52 digits from `scrambled` by repeated division, same
as converting an integer to base-52.

Worked example ($n=2$, $M = 52^2 = 2704$, so $A=901$, $C=387$), verified by
running the real code and hand-checked against the formula above:

```
idx=0: scrambled = (0 * 901 + 387) mod 2704 = 387  -> "HX"
idx=1: scrambled = (1 * 901 + 387) mod 2704 = 1288 -> "Yo"
```

**Where:** `pkg/fake/fake.go` — `generateLetterN`.

**Source:** [Mixed radix — Wikipedia](https://en.wikipedia.org/wiki/Mixed_radix)

## 7. Dependency-graph walk — finding every table a seed needs first

**Use-case:** You might only ask `deed` to seed `orders`, but
`orders` has a foreign key to `users`, which has one to `countries`. `deed`
has to discover and seed all of those parent tables first, in the right
order, or the insert into `orders` fails outright with a foreign-key
violation.

**The general problem:** Starting from one node in a graph of "depends-on"
edges, find every node that has to come first — without getting stuck in an
infinite loop if the graph has a cycle.

**Example:** Starting from a target table, follow every foreign key to its
parent table, then do the same for each parent, and so on — like asking
"what does this depend on?" over and over. A visited-table bookmark on each
branch stops it from looping forever if two tables end up pointing at each
other.

![Dependency graph diagram](images/dependency-graph.png)
([diagram source](images/dependency-graph.mmd))

This is the actual dependency chain from `README.md`'s own test run, for
`proof_verifications`.

**Math:** `GetDependencyTreeUI` is defined by a recurrence relation over the
dependency graph:

$$T(\text{table}) = \sum_{\text{parent} \,\in\, \text{direct\_parents(table)}} T(\text{parent}) + O(1)$$

with $T(\text{table with no FK columns}) = O(1)$ as the base case. A
diamond-shaped schema (two tables sharing a common ancestor through two
different parents) specializes this to $T(d) = 2T(d-1) + O(1)$ — the same
recurrence shape as naive, unmemoized recursive Fibonacci — which solves to
$O(2^d)$ if every call re-walks its parents from scratch. Memoizing
`(tree, Dependencies[table])` per table name is the standard fix for an
unmemoized recurrence with overlapping subproblems: solve each one once,
turning the total cost into $O(V+E)$.

Verified by running the real code: a synthetic 30-layer double-diamond
schema — which would need roughly $2^{30}$ calls unmemoized — now resolves
and renders in under a second (see `docs/time-complexity-audit.md`).

**Where:** `internal/resolver/resolve.go` — `GetDependencyTreeUI`.

**Source:** R. Tarjan, [*Depth-First Search and Linear Graph Algorithms*](https://dl.acm.org/doi/10.1137/0201010),
SIAM Journal on Computing, 1972

## 8. Hash join (build/probe) — keeping two FK columns on the same row consistent

**Use-case:** `deed` resolves FK columns independently by
default: pick a random valid `warehouse_id`, separately pick a random valid
`route_id`. Both are individually valid, but nothing guarantees they
agree — a real `routes` row already references a specific `warehouses` row,
so a real shipment's two FK columns always co-occur. Generating them
independently can produce a row where they don't, which breaks anything
that assumes multi-table lineage consistency, like cascade-delete testing.
Re-querying the database per row to check "does a matching route exist"
would fix it, but turns every row into a network round trip — too slow at
the row counts `deed` targets.

**The general problem:** Given two tables linked by a real foreign key, and
needing to generate a new row that references both, pick values from each
table that are actually consistent with that relationship — cheaply, for
every row. The classic version of this is a database join; the twist here
is needing a fresh answer for every generated row, continuously, where a
database join produces a single query result once.

**Example:** Fetch every `(warehouse_id, route_id)` pair from `routes`
*once*, up front, and group them by `warehouse_id` into an in-memory index.
From then on, every row just picks a `warehouse_id` that's a real key in
that index, looks up its bucket of matching routes, and picks one — no
database round trip, and the two columns are correct by construction
because they both came from the same real row in `routes`.

![Hash join diagram](images/correlated-fk.png)
([diagram source](images/correlated-fk.mmd))

**Math:** Build phase groups $M$ rows from the bridging table (here,
`routes`) by key — $O(M)$, paid once per correlated relationship regardless
of how many rows the table being generated has. Probe phase is two
`HashCounter` shuffles per row — $O(1)$, same complexity class as every
other FK column `deed` generates:

$$\text{keyIdx} = \text{HashCounter}(c_1, 0, |\text{keys}| - 1), \qquad \text{keyVal} = \text{keys}[\text{keyIdx}]$$

$$\text{bucket} = \text{index}[\text{keyVal}], \qquad \text{pkIdx} = \text{HashCounter}(c_2, 0, |\text{bucket}| - 1)$$

$c_1$ and $c_2$ must be independent counters — using one shared counter for
both picks was an early bug here: since `calc.Permute`'s shuffle is
periodic in its modulus, a bucket size that evenly divides the key range's
period lands on the exact same `pkIdx` every time for a given key. The fix
is a separate counter per distinct key, advancing only when that key is
picked, which breaks the alignment.

Worked example, verified by running the real pick logic against a tiny
3-key index (`1: [101,102]`, `2: [201]`, `3: [301,302]`):

```
row 0: warehouse_id=1, route_id=101
row 1: warehouse_id=2, route_id=201
row 2: warehouse_id=3, route_id=301
row 3: warehouse_id=1, route_id=102
row 4: warehouse_id=2, route_id=201
row 5: warehouse_id=3, route_id=302
```

Every `route_id` above is one that warehouse really has in the index — none
are picked independently.

**Where:** `internal/resolver/correlate.go` — `FindCorrelatedFKGroups`;
`internal/stream/stream.go` — `resolveCorrelatedGroups`, `buildCorrelatedGroups`.

**Source:** classic relational query-processing technique; see
H. Garcia-Molina, J. D. Ullman, J. Widom, *Database Systems: The Complete
Book*, 2nd ed. — the "Hash-Join Algorithm" section covers the build/probe
shape this follows.

## 9. CHECK-constraint satisfaction — generating values that already pass a CHECK

**Use-case:** A column with a `CHECK` constraint (`status IN ('PAID',
'SHIPPED', ...)`, `rating BETWEEN 1 AND 5`, `end_time > start_time`) is
invisible to `deed` unless someone manually writes a matching `pattern` or
`weights` override. Without one, `deed` generates a free random value and
Postgres rejects it at `INSERT`, failing that table's whole batch — the
single most common way a first `deed seed` run against a real schema fails
outright.

**The general problem:** Given a boolean expression over a row's columns,
generate values that satisfy it — without re-deriving a solution by brute
force or trial-and-error insertion, and ideally without re-solving anything
per row.

**Why not reach for an SMT solver?** The textbook tool for "find values
satisfying an arbitrary boolean/arithmetic expression" is a solver like Z3.
An actual proof-of-concept was built this way (parse the clause with
`pganalyze/pg_query_go`, translate to Z3 constraints, ask Z3 for a
satisfying row) and it worked — but both of those libraries wrap C/C++ via
cgo, and `go-z3` specifically links Z3 as a *dynamic shared library*, so
every machine that *builds* `deed` and every machine that *runs* it would
need Z3 installed first. `deed`'s release pipeline cross-compiles six
platform/arch targets from one CI runner with `CGO_ENABLED=0` — a cgo
dependency breaks that outright, and a dynamically-linked one breaks the
"single static binary, zero setup" distribution model entirely. The
real-world CHECK shapes that matter most (`IN`-lists, simple numeric
ranges, one column compared to another) don't need a general solver at
all — they're solvable with plain interval arithmetic and graph traversal,
both pure Go, zero new dependencies. An SMT solver only earns its keep for
genuinely arithmetic-blended multi-column expressions (`life*2 <= drop +
10`), which this implementation deliberately leaves alone.

**Example:** `(end_time > start_time)` only reveals that *moving both
columns by the same amount preserves the relationship* — it says nothing
about which one to generate first or by how much. Parse the clause into a
tree, walk it once to notice `end_time` and `start_time` are tied together
by a `>`, generate `start_time` the ordinary way, then set `end_time` to
`start_time` plus a fixed step in the direction the clause requires.

![CHECK constraint diagram](images/check-constraint.png)
([diagram source](images/check-constraint.mmd))

**Math:** Parsing is a hand-written [recursive-descent
parser](https://en.wikipedia.org/wiki/Recursive_descent_parser) — one
function per grammar rule, scoped to exactly the grammar Postgres's
`check_clause` text uses (no subqueries, no function calls), $O(n)$ in the
clause's length, run once per table.

Analysis merges every `column OP column` leaf into a group via **union-find
with path compression** — `end_time > start_time` and `b > c` on a shared
column union into one group in $O(\alpha(n))$ amortized per union
(inverse-Ackermann, effectively constant):

$$\text{find}(x) = \begin{cases} x & \text{parent}(x) = x \\ \text{find}(\text{parent}(x)) & \text{otherwise, with path compression} \end{cases}$$

Each group's *direction* (which member is bigger) is recovered separately
via a breadth-first search over the original comparison edges, assigning
every member a signed integer offset relative to one designated root
(offset 0) — $O(V+E)$ over the group's own tiny edge set. Generation is then
$O(1)$ per row: the root gets an ordinary value, every other member is
`root ± offset`.

Worked example, verified by running the real code — a 3-row stream over
`(end_time > start_time)`, both `timestamp` columns:

```
row 0: start_time=2026-12-28 13:09:02 end_time=2026-12-28 14:09:02
row 1: start_time=2026-12-28 13:09:03 end_time=2026-12-28 14:09:03
row 2: start_time=2026-12-28 13:09:04 end_time=2026-12-28 14:09:04
```

And for `status = ANY (ARRAY['PAID','SHIPPED','PENDING','CANCELLED'])` —
Postgres's own deparse of an `IN`-list — 8 rows through the same
`calc.AliasTable` weighted columns already use:

```
row 0: status=PAID       row 4: status=SHIPPED
row 1: status=PENDING    row 5: status=PAID
row 2: status=SHIPPED    row 6: status=PENDING
row 3: status=PAID       row 7: status=PENDING
```

**What's deliberately out of scope:** arithmetic-blended operands
(`life*2 <= drop + 10`), `NOT IN`/`NOT BETWEEN`/`<>` (deny-lists over a
large or unbounded domain aren't constructively satisfiable the same way),
and an `OR` across *different* columns (no single generated value can
straddle "satisfies disjunct A" and "satisfies disjunct B" for two
unrelated columns at once). Also conservatively skipped: a relative group
where any member also carries its own bound or a nullable escape, or where
members mix numeric and timestamp columns — each case is individually
solvable, but the combination is rare enough in real schemas that
independent generation was the simpler, always-correct choice over
building out every interaction. `tests/postgres`'s own schema has a live
example: `promotional_discounts.chk_discount_amount_valid` (`discount_value
> 0.00 AND discount_value < min_order_value`) is exactly this combo, and
seeding that table does fail at `INSERT` — verified directly, not
theoretical. Columns touched by any of these fall back to ordinary
un-ruled generation, identical to having no CHECK at all — the same
graceful-decline shape composite FK and self-referencing FK already have.

**Where:** `pkg/checkexpr` — `Parse`, `Analyze` (parser, AST, union-find +
interval analysis, all pure Go); `internal/resolver/check.go` —
`FindCheckPlans`; `internal/stream/stream.go` — `resolveCheckGroups`,
`generateFromCheckPlan`, `buildCheckPlans`.

**Source:** R. E. Tarjan, [*Efficiency of a Good But Not Linear Set Union
Algorithm*](https://dl.acm.org/doi/10.1145/321879.321884), Journal of the
ACM 22(2), 1975 (union-find with path compression); [Recursive descent
parser — Wikipedia](https://en.wikipedia.org/wiki/Recursive_descent_parser)
(parsing technique).
