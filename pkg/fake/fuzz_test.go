package fake

import "testing"

// FuzzRegex feeds arbitrary pattern strings — valid, malformed, adversarial —
// through the regex-based generators. The one property that must always
// hold: a bad pattern in a user's deed.json should surface as an error from
// these calls, never a panic that crashes a running seed command.
func FuzzRegex(f *testing.F) {
	seeds := []string{
		`^[a-zA-Z0-9._%+-]+@[a-zA-Z0-9.-]+\.[a-zA-Z]{2,}$`,
		`^\$2[ayb]\$[0-9]{2}\$[A-Za-z0-9./]{53}$`,
		`^ORD-[0-9]{8}-[0-9]{4}$`,
		`^(PENDING|PAID|SHIPPED|COMPLETED|CANCELLED)$`,
		`^https?://[a-zA-Z0-9.-]+\.[a-zA-Z]{2,}(/.*)?\.(png|jpg|jpeg|svg)$`,
		"",
		"(",
		")",
		"[a-z",
		"a**",
		"a{,}",
		"a{1000000}",
		"(((((((((",
		"[[:invalid:]]",
		"\\",
		"a{2,1}",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	fk := New()

	f.Fuzz(func(t *testing.T, pattern string) {
		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("Regex/UniqueRegex/EstimateRegexCapacity panicked on pattern %q: %v", pattern, r)
			}
		}()

		_, _ = fk.Regex(1, pattern)
		_, _ = fk.UniqueRegex(1, pattern)
		_, _ = EstimateRegexCapacity(pattern)
	})
}
