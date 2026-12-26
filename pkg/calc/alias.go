package calc

// AliasTable implements Vose's alias method for weighted sampling in O(1)
// per draw, after an O(k) one-time setup (k = number of weighted outcomes).
// This keeps weighted-value generation on par with the existing O(1)
// per-row cost of other column generators, instead of re-scanning weights
// on every row.
type AliasTable struct {
	prob  []float64
	alias []int
}

// NewAliasTable builds an AliasTable from a set of non-negative weights.
// Weights don't need to sum to 1 — they're normalized internally.
func NewAliasTable(weights []float64) *AliasTable {
	n := len(weights)
	prob := make([]float64, n)
	alias := make([]int, n)

	if n == 0 {
		return &AliasTable{prob: prob, alias: alias}
	}

	total := 0.0
	for _, w := range weights {
		total += w
	}
	if total <= 0 {
		// Degenerate input (all-zero or negative weights): fall back to a
		// uniform distribution rather than dividing by zero.
		for i := range weights {
			weights[i] = 1
		}
		total = float64(n)
	}

	// Scale each weight so the average is 1 (Vose's algorithm precondition).
	scaled := make([]float64, n)
	small := make([]int, 0, n)
	large := make([]int, 0, n)
	for i, w := range weights {
		scaled[i] = w * float64(n) / total
		if scaled[i] < 1.0 {
			small = append(small, i)
		} else {
			large = append(large, i)
		}
	}

	for len(small) > 0 && len(large) > 0 {
		l := small[len(small)-1]
		small = small[:len(small)-1]
		g := large[len(large)-1]
		large = large[:len(large)-1]

		prob[l] = scaled[l]
		alias[l] = g

		scaled[g] = (scaled[g] + scaled[l]) - 1.0
		if scaled[g] < 1.0 {
			small = append(small, g)
		} else {
			large = append(large, g)
		}
	}

	// Leftover entries are numerically ~1 due to floating point drift —
	// treat them as certain (no alias fallback needed).
	for _, g := range large {
		prob[g] = 1.0
	}
	for _, l := range small {
		prob[l] = 1.0
	}

	return &AliasTable{prob: prob, alias: alias}
}

// Sample deterministically picks an outcome index for a uniform ratio
// r in [0.0, 1.0), such as one produced by DeterministicRatio. O(1).
func (a *AliasTable) Sample(r float64) int {
	n := len(a.prob)
	if n == 0 {
		return 0
	}
	if r < 0 {
		r = 0
	} else if r >= 1 {
		r = 0.9999999999
	}

	scaled := r * float64(n)
	i := int(scaled)
	if i >= n {
		i = n - 1
	}

	// Reuse the fractional remainder as the independent accept/reject draw
	// instead of hashing a second value — keeps this a single-hash, O(1)
	// operation per row.
	frac := scaled - float64(i)
	if frac < a.prob[i] {
		return i
	}
	return a.alias[i]
}
