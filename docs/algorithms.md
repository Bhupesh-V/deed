# Algorithms in `deed`

Seven algorithms behind `deed`'s data generation.
Each entry covers the problem it solves, a tiny example, the math behind it
with a verified worked example, and where to find it in the code.

Orchestration-level concerns — how `deed` parallelizes work across tables
and within a table — live in `design.md` instead, since those are system
design decisions, not algorithms in their own right.

## Prerequisites

The vocabulary the entries below assume.

- **Modular arithmetic (`mod`)** — the remainder after division. `17 mod 5 =
  2`. Shows up everywhere here because it's how you turn "any number" into
  "a number within a fixed range" without an `if` statement.
- **Bitwise operations** — XOR (`^`), AND (`&`), OR (`|`), and shifts (`<<`,
  `>>`) operate on the individual bits of a number rather than its value.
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

**Problem:** Row 1, row 2, row 3... are boring and predictable. A UUID
generated straight from a counter would let anyone guess "row 6 comes right
after row 5." The UUID needs to look random while staying 100% reproducible
from the same row number.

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

**Problem:** Generate N unique values from a range, each appearing exactly
once, in shuffled order — like dealing a full deck of cards with no repeats —
but N can be in the tens of millions, too many to hold in memory as an actual
shuffled array.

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

**Problem:** Decide things like "should row 42's `email` column be NULL?"
consistently every time `deed` runs, without storing a decision anywhere.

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

**Problem:** Roll a weighted die with any number of sides — e.g. an `orders`
table where 60% of rows should be `PAID`, 20% `SHIPPED`, 10% `PENDING`, 10%
`CANCELLED` — millions of times, without re-scanning the weight list on every
roll.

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

**Problem:** A pattern like `^ORD-[0-9]{4}$` matches exactly 10,000 strings
(`ORD-0000` through `ORD-9999`). Generating a random match and checking "have
I used this one already?" gets slower and riskier the more rows you need.

**Example:** `deed` first works out there are exactly 10,000 possible
matches, then scrambles the row number into a random-looking position in
`[0, 10000)` using the same shuffle from #2, and finally treats the pattern
like an odometer to turn that scrambled position into the Nth matching
string — every row gets a guaranteed different string, with no lookup table
and no collision check needed.

![Regex unranking diagram](images/regex-unranking.png)
([diagram source](images/regex-unranking.mmd))

**Math:** Capacity is computed structurally from the pattern's parse tree:

$$\text{cap(concat)} = \prod_i \text{cap}(\text{sub}_i), \qquad \text{cap(alternate)} = \sum_i \text{cap}(\text{sub}_i), \qquad \text{cap(repeat}\{min,max\}) = \sum_{k=min}^{max} \text{cap(sub)}^k$$

For `^ORD-[0-9]{4}$` = `Concat[Literal("ORD-"), Repeat([0-9], 4, 4)]`:
$\text{cap(Literal)} = 1$, $\text{cap}([0\text{-}9]) = 10$,
$\text{cap(Repeat\{4\})} = 10^4 = 10000$, total $= 1 \times 10000 = 10000$.

The decode step mixed-radix-decodes the *scrambled* index (not the raw row
index) against that capacity. Worked example, verified by running the real
code:

```
EstimateRegexCapacity("^ORD-[0-9]{4}$") = 10000
Permute(42, 10000)    = 5942   ->  UniqueRegex(42, pattern)    = "ORD-5942"
Permute(0, 10000)     = 0      ->  UniqueRegex(0, pattern)     = "ORD-0000"
Permute(9999, 10000)  = 6049   ->  UniqueRegex(9999, pattern)  = "ORD-6049"
```

(Row 0 happens to always scramble to position 0 — a property of the shuffle
in #2, not a special case in the regex code.)

**Where:** `pkg/fake/fake.go` — `UniqueRegex`, `regexCapacity`, `decodeRegex`.

**Source:** [Combinatorial number system — Wikipedia](https://en.wikipedia.org/wiki/Combinatorial_number_system)
(ranking/unranking background)

## 6. Mixed-radix base-52 encoding — unique strings without digits

**Problem:** Generate unique string values (for columns with no pattern
configured) using only letters.

**Example:** The row number is first scrambled with a small multiply-and-remainder
step (the same shuffling idea as #2, done locally within the 52-letter
space), then the scrambled number is decoded into letters the same way a
car odometer turns a number into digits — except the "digits" are the 52
letters of the alphabet instead of 0–9.

**Math:** For an $n$-letter string, $M = 52^n$ (capped at $n=6$). The
scramble step computes:

$$A = \lfloor M/3 \rfloor \text{ (nudged odd, not a multiple of 13)}, \qquad C = \lfloor M/7 \rfloor \mathbin{|} 1$$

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

**Problem:** Before seeding `orders`, `deed` must know every table `orders`
depends on, directly or through a chain (`orders` → `users` → `countries`),
so parent rows exist before child rows reference them.

**Example:** Starting from a target table, follow every foreign key to its
parent table, then do the same for each parent, and so on — like asking
"what does this depend on?" over and over. A visited-table bookmark on each
branch stops it from looping forever if two tables end up pointing at each
other.

![Dependency graph diagram](images/dependency-graph.png)
([diagram source](images/dependency-graph.mmd))

This is the actual dependency chain from `README.md`'s own test run, for
`proof_verifications`.

**Where:** `internal/resolver/resolve.go` — `GetDependencyTreeUI`.

**Source:** R. Tarjan, [*Depth-First Search and Linear Graph Algorithms*](https://dl.acm.org/doi/10.1137/0201010),
SIAM Journal on Computing, 1972
