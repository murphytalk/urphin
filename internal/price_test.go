package types

import (
	"math"
	"testing"
)

func TestUsablePrice(t *testing.T) {
	cases := []struct {
		name  string
		price float64
		want  bool
	}{
		{"positive", 12.5, true},
		{"zero", 0, false},
		{"negative", -3.25, false},
		{"NaN", math.NaN(), false},
		{"+Inf", math.Inf(1), false},
		{"-Inf", math.Inf(-1), false},
	}
	for _, tc := range cases {
		if got := UsablePrice(tc.price); got != tc.want {
			t.Errorf("UsablePrice(%s=%v) = %v, want %v", tc.name, tc.price, got, tc.want)
		}
	}
}
