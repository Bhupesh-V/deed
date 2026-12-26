package calc

import (
	"testing"
)

func TestAliasTable_EmptyWeights(t *testing.T) {
	a := NewAliasTable(nil)
	if got := a.Sample(0.5); got != 0 {
		t.Errorf("Sample on empty table = %d; want 0", got)
	}
}

func TestAliasTable_SingleOutcome(t *testing.T) {
	a := NewAliasTable([]float64{5})
	for _, r := range []float64{0, 0.25, 0.5, 0.75, 0.999} {
		if got := a.Sample(r); got != 0 {
			t.Errorf("Sample(%f) = %d; want 0 (only outcome)", r, got)
		}
	}
}

func TestAliasTable_ZeroTotalFallsBackToUniform(t *testing.T) {
	a := NewAliasTable([]float64{0, 0, 0})
	counts := make([]int, 3)
	const draws = 3000
	for i := range draws {
		r := float64(i) / float64(draws)
		counts[a.Sample(r)]++
	}
	for i, c := range counts {
		if c == 0 {
			t.Errorf("outcome %d never sampled under zero-weight fallback", i)
		}
	}
}

func TestAliasTable_BoundsAlwaysValid(t *testing.T) {
	a := NewAliasTable([]float64{1, 2, 3, 4, 50})
	for i := range 10000 {
		r := float64(i) / 10000.0
		got := a.Sample(r)
		if got < 0 || got >= 5 {
			t.Fatalf("Sample(%f) = %d; out of bounds [0,5)", r, got)
		}
	}
}

func TestAliasTable_Determinism(t *testing.T) {
	a := NewAliasTable([]float64{1, 1, 1})
	for _, r := range []float64{0.1, 0.42, 0.9} {
		first := a.Sample(r)
		second := a.Sample(r)
		if first != second {
			t.Errorf("Sample(%f) not deterministic: %d != %d", r, first, second)
		}
	}
}

// TestAliasTable_Distribution verifies that sampling with evenly spaced
// ratios across [0,1) reproduces the configured weight proportions within
// a reasonable tolerance.
func TestAliasTable_Distribution(t *testing.T) {
	weights := []float64{10, 60, 20, 10} // percentages
	a := NewAliasTable(weights)

	const draws = 100000
	counts := make([]int, len(weights))
	for i := range draws {
		// Evenly spaced ratios approximate a uniform random source without
		// relying on math/rand, keeping the test deterministic.
		r := float64(i) / float64(draws)
		counts[a.Sample(r)]++
	}

	total := 0.0
	for _, w := range weights {
		total += w
	}

	for i, w := range weights {
		want := w / total
		got := float64(counts[i]) / float64(draws)
		if diff := got - want; diff < -0.01 || diff > 0.01 {
			t.Errorf("outcome %d: got proportion %.4f; want ~%.4f (weight %v)", i, got, want, w)
		}
	}
}

func BenchmarkAliasTableSample(b *testing.B) {
	a := NewAliasTable([]float64{10, 60, 20, 10})
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		_ = a.Sample(float64(i%1000) / 1000.0)
	}
}
