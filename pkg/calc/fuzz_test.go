package calc

import (
	"math/big"
	"testing"
)

// FuzzMod128 checks Mod128 against a ground-truth big.Int computation of
// (hi*2^64 + lo) mod m across arbitrary inputs, not just the hand-picked
// cases in calc_test.go.
func FuzzMod128(f *testing.F) {
	f.Add(uint64(0), uint64(0), uint64(1))
	f.Add(uint64(10), uint64(20), uint64(7))
	f.Add(^uint64(0), ^uint64(0), uint64(3)) // max uint64 for both halves
	f.Add(uint64(1), uint64(0), uint64(0))

	f.Fuzz(func(t *testing.T, hi, lo, m uint64) {
		got := Mod128(hi, lo, m)

		if m <= 1 {
			if got != 0 {
				t.Errorf("Mod128(%d,%d,%d) = %d, want 0 (m<=1)", hi, lo, m, got)
			}
			return
		}

		full := new(big.Int).Lsh(new(big.Int).SetUint64(hi), 64)
		full.Add(full, new(big.Int).SetUint64(lo))
		want := new(big.Int).Mod(full, new(big.Int).SetUint64(m)).Uint64()

		if got != want {
			t.Errorf("Mod128(%d,%d,%d) = %d, want %d (via big.Int ground truth)", hi, lo, m, got, want)
		}
	})
}

// FuzzPermute checks Permute never panics and always stays within its
// documented [0,maxRows) bounds, across arbitrary counter/maxRows pairs.
func FuzzPermute(f *testing.F) {
	f.Add(int64(0), int64(100))
	f.Add(int64(-5), int64(10))
	f.Add(int64(1)<<62, int64(1)<<30)
	f.Add(int64(-1), int64(1))

	f.Fuzz(func(t *testing.T, counter, maxRows int64) {
		got := Permute(counter, maxRows)
		if maxRows <= 0 {
			if got != 0 {
				t.Errorf("Permute(%d,%d) = %d, want 0 (maxRows<=0)", counter, maxRows, got)
			}
			return
		}
		if got < 0 || got >= maxRows {
			t.Errorf("Permute(%d,%d) = %d, out of documented bounds [0,%d)", counter, maxRows, got, maxRows)
		}
	})
}

// FuzzHashCounter checks HashCounter never panics and always stays within
// its documented [min,max] bounds, across arbitrary counter/min/max triples.
func FuzzHashCounter(f *testing.F) {
	f.Add(int64(0), int64(0), int64(0))
	f.Add(int64(5), int64(1), int64(10))
	f.Add(int64(-5), int64(-10), int64(10))
	f.Add(int64(1)<<62, int64(0), int64(1)<<62)
	f.Add(int64(-1), int64(5), int64(5))

	f.Fuzz(func(t *testing.T, counter, min, max int64) {
		got := HashCounter(counter, min, max)
		if max < min {
			if got != min {
				t.Errorf("HashCounter(%d,%d,%d) = %d, want %d (max<min returns min)", counter, min, max, got, min)
			}
			return
		}
		if got < min || got > max {
			t.Errorf("HashCounter(%d,%d,%d) = %d, out of documented bounds [%d,%d]", counter, min, max, got, min, max)
		}
	})
}
