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
	CapPercent *float64 `yaml:"market-move-cap-percent"`
	Curve      string   `yaml:"market-move-curve"`
}

type Resolver struct {
	cap      float64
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
	cap := 5.0
	if config.CapPercent != nil {
		cap = *config.CapPercent
	}
	if math.IsNaN(cap) || math.IsInf(cap, 0) || cap <= DeadZone {
		return Resolver{}, fmt.Errorf("app.market-move-cap-percent must be finite and greater than %.2f", DeadZone)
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
	return Resolver{cap: cap, curve: curve, up: up, down: down, valid: true}, nil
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

func (r Resolver) CapPercent() float64 { return r.cap }
func (r Resolver) Curve() string       { return r.curve }

func (r Resolver) ColorForBackground(percent float64, dark bool) string {
	neutral := "#666666"
	if dark {
		neutral = "#b8b8b8"
	}
	return r.Color(percent, neutral)
}

// Color returns an HTML hex fill for a finite percentage, or neutral otherwise.
func (r Resolver) Color(percent float64, neutral string) string {
	if math.IsNaN(percent) || math.IsInf(percent, 0) || math.Abs(percent) <= DeadZone {
		return neutral
	}
	x := intensity(percent, r.cap, r.curve)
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
