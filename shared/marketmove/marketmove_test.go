package marketmove

import (
	"math"
	"testing"
)

func TestFixedScaleAndCurves(t *testing.T) {
	for _, curve := range []string{"linear", "sqrt", "tanh"} {
		r, err := New(Config{Curve: curve})
		if err != nil {
			t.Fatal(err)
		}
		if got := r.Color(.05, "neutral"); got != "neutral" {
			t.Fatalf("%s dead zone = %s", curve, got)
		}
		if a, b := r.Color(2, "neutral"), r.Color(-2, "neutral"); a == b {
			t.Fatalf("%s direction colors match", curve)
		}
		if got := r.Color(99, "neutral"); got != "#00ff00" {
			t.Fatalf("%s cap = %s", curve, got)
		}
	}
	linear, _ := New(Config{Curve: "linear"})
	if got := linear.Color(2, "#263342"); got != "#6eb86e" {
		t.Fatalf("linear 2%% = %s", got)
	}
	if got := linear.Color(-2, "#263342"); got != "#b86e6e" {
		t.Fatalf("linear -2%% = %s", got)
	}
	if got := linear.Color(math.NaN(), "#263342"); got != "#263342" {
		t.Fatalf("NaN = %s", got)
	}
}

func TestPaletteValidation(t *testing.T) {
	for _, fixture := range []string{"", "other: {}", "default: {price_move_up_max: '#00ff00'}", "default: {price_move_up_max: '#00ff00', price_move_down_max: '#ff0000', extra: x}", "default:\n  price_move_up_max: '#00ff00'\n  price_move_up_max: '#ffffff'\n  price_move_down_max: '#ff0000'"} {
		if _, _, err := parsePalette([]byte(fixture), "fixture"); err == nil {
			t.Fatalf("accepted palette %q", fixture)
		}
	}
}

func TestTanhUsesDocumentedScale(t *testing.T) {
	want := []struct{ percent, intensity float64 }{{.05, 0}, {.1, .033}, {.4, .132}, {2, .593}, {3, .791}, {5, 1}, {100, 1}}
	for _, test := range want {
		if got := intensity(test.percent, 5, "tanh"); math.Abs(got-test.intensity) > .001 {
			t.Errorf("intensity(%v) = %.3f; want %.3f", test.percent, got, test.intensity)
		}
	}
}

func TestMovedColorsIgnoreRendererNeutralContext(t *testing.T) {
	r := Default()
	for _, percent := range []float64{-.4, -.05 - .01, .1, .4, 2, 3, 5} {
		dark := r.Color(percent, "#b8b8b8")
		web := r.Color(percent, "#263342")
		if dark != web {
			t.Errorf("%v%% color differs by renderer: TUI %s dashboard %s", percent, dark, web)
		}
	}
	if r.Color(0, "#b8b8b8") == r.Color(0, "#263342") {
		t.Error("flat neutral should retain renderer context")
	}
}

func TestValidation(t *testing.T) {
	zero := 0.0
	for _, cfg := range []Config{
		{CapPercent: &zero}, {Curve: "bad"},
		{CapPercent: func() *float64 { x := math.NaN(); return &x }()},
		{CapPercent: func() *float64 { x := math.Inf(1); return &x }()},
		{CapPercent: func() *float64 { x := -5.0; return &x }()},
		{CapPercent: func() *float64 { x := DeadZone; return &x }()},
	} {
		if _, err := New(cfg); err == nil {
			t.Fatalf("accepted invalid config: %+v", cfg)
		}
	}
}

func TestCustomCap(t *testing.T) {
	cap := 10.0
	r, err := New(Config{CapPercent: &cap, Curve: "linear"})
	if err != nil {
		t.Fatal(err)
	}
	if r.CapPercent() != 10 || r.Curve() != "linear" || intensity(5, r.CapPercent(), r.Curve()) != .5 {
		t.Fatalf("custom settings not applied: cap=%v curve=%s", r.CapPercent(), r.Curve())
	}
}
