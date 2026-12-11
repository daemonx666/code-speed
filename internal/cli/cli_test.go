package cli

import "testing"

func TestVersus(t *testing.T) {
	for _, c := range []struct {
		now, base float64
		lower     bool
		want      string
	}{
		{72, 100, false, "28% slower"},
		{112, 100, false, "12% faster"},
		{103, 100, false, "as usual"},
		{1500, 2000, true, "25% faster"},
		{0, 100, false, ""},
	} {
		if got := Versus(c.now, c.base, c.lower); got != c.want {
			t.Errorf("Versus(%v, %v, %v) = %q, want %q", c.now, c.base, c.lower, got, c.want)
		}
	}
}
