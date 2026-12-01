package marketmove

import (
	"embed"
	"fmt"
	"math"

	"github.com/goccy/go-yaml"
	"github.com/lucasb-eyer/go-colorful"
)

const DeadZone = 0.05

const moveNeutralValue = 136.0 / 255.0

//go:embed themes/default.yaml
var paletteFiles embed.FS

type Config struct {
	ValueCapPercent *float64 `yaml:"market-move-value-cap-percent"`
	DailyCapPercent *float64 `yaml:"market-move-daily-cap-percent"`
	Curve           string   `yaml:"market-move-curve"`
}

type Resolver struct {
	valueCap float64
	dailyCap float64
	curve    string
	up, down colorful.Color
	valid    bool
}

func Default() Resolver {
	r, err := New(Config{})
	if err != nil {
		panic(err)
	}
	return r
}

func New(config Config) (Resolver, error) {
	valueCap, dailyCap := 10.0, 1.0
	if config.ValueCapPercent != nil {
		valueCap = *config.ValueCapPercent
	}
	if config.DailyCapPercent != nil {
		dailyCap = *config.DailyCapPercent
	}
	for _, setting := range []struct {
		name  string
		value float64
	}{{"app.market-move-value-cap-percent", valueCap}, {"app.market-move-daily-cap-percent", dailyCap}} {
		if math.IsNaN(setting.value) || math.IsInf(setting.value, 0) || setting.value <= DeadZone {
			return Resolver{}, fmt.Errorf("%s must be finite and greater than %.2f", setting.name, DeadZone)
		}
	}
	curve := config.Curve
	if curve == "" {
		curve = "tanh"
	}
	if curve != "linear" && curve != "sqrt" && curve != "tanh" {
		return Resolver{}, fmt.Errorf("app.market-move-curve must be linear, sqrt, or tanh")
	}
	data, err := paletteFiles.ReadFile("themes/default.yaml")
	if err != nil {
		return Resolver{}, err
	}
	upHex, downHex, err := parsePalette(data, "embedded themes/default.yaml")
	if err != nil {
		return Resolver{}, err
	}
	up, err := colorful.Hex(upHex)
	if err != nil {
		return Resolver{}, fmt.Errorf("embedded themes/default.yaml: default.price_move_up_max: %w", err)
	}
	down, err := colorful.Hex(downHex)
	if err != nil {
		return Resolver{}, fmt.Errorf("embedded themes/default.yaml: default.price_move_down_max: %w", err)
	}
	return Resolver{valueCap: valueCap, dailyCap: dailyCap, curve: curve, up: up, down: down, valid: true}, nil
}

func (r Resolver) Valid() bool { return r.valid }

func parsePalette(data []byte, source string) (string, string, error) {
	var entries map[string]map[string]string
	if err := yaml.Unmarshal(data, &entries); err != nil {
		return "", "", fmt.Errorf("parse %s: %w", source, err)
	}
	if len(entries) != 1 || entries["default"] == nil {
		return "", "", fmt.Errorf("%s: expected only default palette", source)
	}
	roles := entries["default"]
	for role := range roles {
		if role != "price_move_up_max" && role != "price_move_down_max" {
			return "", "", fmt.Errorf("%s: unknown role %q", source, role)
		}
	}
	up, down := roles["price_move_up_max"], roles["price_move_down_max"]
	if up == "" || down == "" {
		return "", "", fmt.Errorf("%s: missing required market move endpoint", source)
	}
	return up, down, nil
}

func (r Resolver) DailyCapPercent() float64 { return r.dailyCap }
func (r Resolver) ValueCapPercent() float64 { return r.valueCap }
func (r Resolver) Curve() string            { return r.curve }

// ColorDaily returns an HTML hex fill for a finite daily percentage, or neutral otherwise.
func (r Resolver) ColorDaily(percent float64, neutral string) string {
	return r.color(percent, neutral, r.dailyCap)
}

// TextColorDaily uses the daily scale, from white for losses to black for gains.
func (r Resolver) TextColorDaily(percent float64) string {
	if math.IsNaN(percent) || math.IsInf(percent, 0) || math.Abs(percent) <= DeadZone {
		return "#ffffff"
	}
	shade := int(math.Round(127.5 * (1 - math.Copysign(intensity(percent, r.dailyCap, r.curve), percent))))
	return fmt.Sprintf("#%02x%02x%02x", shade, shade, shade)
}

func (r Resolver) ColorValue(percent float64, neutral string) string {
	return r.color(percent, neutral, r.valueCap)
}

func (r Resolver) color(percent float64, neutral string, cap float64) string {
	if math.IsNaN(percent) || math.IsInf(percent, 0) || math.Abs(percent) <= DeadZone {
		return neutral
	}
	x := intensity(percent, cap, r.curve)
	endpoint := r.up
	if percent < 0 {
		endpoint = r.down
	}
	base, err := colorful.Hex(neutral)
	if err != nil {
		base = colorful.Color{R: 0.2, G: 0.25, B: 0.32}
	}
	if x == 0 {
		return base.Hex()
	}
	h, saturation, value := endpoint.Hsv()
	return colorful.Hsv(h, saturation*x, moveNeutralValue+(value-moveNeutralValue)*x).Hex()
}

func intensity(percent, cap float64, curve string) float64 {
	if cap <= DeadZone || math.IsNaN(percent) || math.IsInf(percent, 0) || math.Abs(percent) <= DeadZone {
		return 0
	}
	x := math.Min(math.Abs(percent)/cap, 1)
	switch curve {
	case "sqrt":
		return math.Sqrt(x)
	case "tanh":
		return math.Tanh(1.5*x) / math.Tanh(1.5)
	default:
		return x
	}
}
