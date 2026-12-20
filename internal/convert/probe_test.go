package convert

import "testing"

func TestParseInt(t *testing.T) {
	cases := map[string]int{
		"":           0,
		"N/A":        0,
		" 48000 ":    48000,
		"0":          0,
		"-1":         0,
		"not-a-rate": 0,
		// Values outside the platform int range are rejected instead of
		// silently wrapping during a narrowing conversion.
		"999999999999999999999999999": 0,
	}
	for input, want := range cases {
		if got := parseInt(input); got != want {
			t.Errorf("parseInt(%q) = %d, want %d", input, got, want)
		}
	}
}
