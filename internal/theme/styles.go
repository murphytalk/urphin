package theme

import (
	"image/color"
	"log/slog"
	"math"
	"os"
	"strconv"

	"charm.land/lipgloss/v2"
	"github.com/lucasb-eyer/go-colorful"
	"github.com/murphytalk/urphin/shared/marketmove"
)

type Styles struct {
	Text, TextLight, TextLabel, TextBold, TextLine func(string) string
	TextPrice                                      func(float64, string) string
	TextValuePrice                                 func(float64, string) string
	Accent, Gain, Loss, Warning, Error             lipgloss.Style
	Tag                                            func(string) string
	Selected, Popup                                lipgloss.Style
	Series                                         [6]lipgloss.Style
	cursorColor                                    color.Color
	TextColor, MutedColor, FaintColor              color.Color
	AccentColor, ErrorColor                        color.Color
	gain, loss, gainDim, lossDim                   Color
	textColor                                      Color
	noColor                                        bool
	marketColor                                    func(float64, string) string
	marketValueColor                               func(float64, string) string
}

func BuildMarketStyles(styles Styles, resolver marketmove.Resolver, dark bool, backgroundKnown ...bool) Styles {
	neutral := "#888888"
	if len(backgroundKnown) > 0 && backgroundKnown[0] {
		neutral = "#666666"
		if dark {
			neutral = "#b8b8b8"
		}
	}
	styles.textColor = Color(neutral)
	styles.TextColor = lipgloss.Color(neutral)
	styles.marketColor = func(percent float64, text string) string {
		if styles.noColor {
			return text
		}
		return lipgloss.NewStyle().Foreground(lipgloss.Color(resolver.ColorDaily(percent, neutral))).Render(text)
	}
	styles.marketValueColor = func(percent float64, text string) string {
		if styles.noColor {
			return text
		}
		return lipgloss.NewStyle().Foreground(lipgloss.Color(resolver.ColorValue(percent, neutral))).Render(text)
	}
	styles.TextPrice = func(percent float64, text string) string { return styles.marketColor(percent, text) }
	styles.TextValuePrice = func(percent float64, text string) string { return styles.marketValueColor(percent, text) }
	if !styles.noColor {
		styles.Gain = lipgloss.NewStyle().Foreground(lipgloss.Color(resolver.ColorDaily(resolver.DailyCapPercent(), neutral)))
		styles.Loss = lipgloss.NewStyle().Foreground(lipgloss.Color(resolver.ColorDaily(-resolver.DailyCapPercent(), neutral)))
	}
	return styles
}

func BuildStyles(theme Theme, priceColors string) Styles {
	colors := make(map[Role]Color, len(theme.Colors))
	for role, value := range theme.Colors {
		colors[role] = value
	}
	noColor := os.Getenv("NO_COLOR") != ""
	if priceColors != "" && priceColors != "green-up" && priceColors != "red-up" {
		slog.Warn("Invalid app.price-colors; using green-up", "value", priceColors)
		priceColors = "green-up"
	}
	if _, ok := colors[GainDim]; !ok {
		colors[GainDim] = blendToward(colors[Gain], colors[Muted])
	}
	if _, ok := colors[LossDim]; !ok {
		colors[LossDim] = blendToward(colors[Loss], colors[Muted])
	}
	if priceColors == "red-up" {
		colors[Gain], colors[Loss] = colors[Loss], colors[Gain]
		colors[GainDim], colors[LossDim] = colors[LossDim], colors[GainDim]
	}
	colorStyle := func(role Role) lipgloss.Style {
		if noColor {
			return lipgloss.NewStyle()
		}
		return lipgloss.NewStyle().Foreground(lipgloss.Color(colors[role].lipglossValue()))
	}
	s := Styles{
		Text: render(colorStyle(FG)), TextLight: render(colorStyle(Muted)), TextLabel: render(colorStyle(Faint)),
		TextBold: render(colorStyle(FG).Bold(true)), TextLine: render(colorStyle(Border)),
		Accent: colorStyle(Accent), Gain: colorStyle(Gain), Loss: colorStyle(Loss),
		Warning: colorStyle(Warning), Error: colorStyle(Error), Tag: render(colorStyle(Muted)),
		Selected: lipgloss.NewStyle(), Popup: lipgloss.NewStyle(),
		gain: colors[Gain], loss: colors[Loss], gainDim: colors[GainDim], lossDim: colors[LossDim], textColor: colors[FG], noColor: noColor,
	}
	if noColor {
		s.TextColor, s.MutedColor, s.FaintColor, s.AccentColor, s.ErrorColor = lipgloss.NoColor{}, lipgloss.NoColor{}, lipgloss.NoColor{}, lipgloss.NoColor{}, lipgloss.NoColor{}
	} else {
		s.TextColor, s.MutedColor, s.FaintColor = lipgloss.Color(colors[FG].lipglossValue()), lipgloss.Color(colors[Muted].lipglossValue()), lipgloss.Color(colors[Faint].lipglossValue())
		s.AccentColor, s.ErrorColor = lipgloss.Color(colors[Accent].lipglossValue()), lipgloss.Color(colors[Error].lipglossValue())
	}
	if !noColor {
		s.Selected = lipgloss.NewStyle().Background(lipgloss.Color(colors[SelectionBG].lipglossValue()))
		s.Popup = lipgloss.NewStyle().Background(lipgloss.Color(colors[PopupBG].lipglossValue()))
		s.cursorColor = lipgloss.Color(colors[Accent].lipglossValue())
	}
	for i := range s.Series {
		s.Series[i] = colorStyle(Role("series_" + strconv.Itoa(i+1)))
	}
	s.TextPrice = func(percent float64, text string) string { return s.price(percent, text) }
	return s
}

func render(style lipgloss.Style) func(string) string {
	return func(text string) string { return style.Render(text) }
}

func blendToward(color, muted Color) Color {
	if _, ok := color.ansiIndex(); ok {
		return color
	}
	if _, ok := muted.ansiIndex(); ok {
		return color
	}
	start, err1 := colorful.Hex(string(color))
	end, err2 := colorful.Hex(string(muted))
	if err1 != nil || err2 != nil {
		return color
	}
	return Color(start.BlendHsv(end, .5).Hex())
}

func (c Color) lipglossValue() string {
	if i, ok := c.ansiIndex(); ok {
		return strconv.Itoa(i)
	}
	return string(c)
}

func (s Styles) price(percent float64, text string) string {
	if percent == 0 || math.IsNaN(percent) || math.IsInf(percent, 0) {
		return s.TextLight(text)
	}
	start, end := s.gain, s.gainDim
	if percent < 0 {
		start, end = s.loss, s.lossDim
	}
	if s.noColor {
		return text
	}
	if _, indexed := start.ansiIndex(); indexed {
		return lipgloss.NewStyle().Foreground(lipgloss.Color(start.lipglossValue())).Render(text)
	}
	if _, indexed := end.ansiIndex(); indexed {
		end = start
	}
	c1, _ := colorful.Hex(string(start))
	c2, _ := colorful.Hex(string(end))
	color := c1.BlendHsv(c2, math.Min(math.Abs(percent)/10, 1)).Hex()
	if s.noColor {
		return text
	}
	return lipgloss.NewStyle().Foreground(lipgloss.Color(color)).Render(text)
}

func TextPrice(percent float64, text string, s Styles) string { return s.TextPrice(percent, text) }

func FormatChange(s Styles, amount, percent float64, text string) string {
	return formatChange(s, amount, percent, text, true, false)
}

func FormatChangeWithAvailability(s Styles, amount, percent float64, text string, percentAvailable bool) string {
	return formatChange(s, amount, percent, text, percentAvailable, false)
}

func FormatValueChange(s Styles, amount, percent float64, text string) string {
	return formatChange(s, amount, percent, text, true, true)
}

func FormatValueChangeWithAvailability(s Styles, amount, percent float64, text string, percentAvailable bool) string {
	return formatChange(s, amount, percent, text, percentAvailable, true)
}

func formatChange(s Styles, amount, percent float64, text string, percentAvailable, valueChange bool) string {
	textPrice := s.TextPrice
	marketColor := s.marketColor
	if valueChange {
		if s.TextValuePrice != nil {
			textPrice = s.TextValuePrice
		}
		marketColor = s.marketValueColor
	}
	if math.IsNaN(amount) || math.IsInf(amount, 0) {
		return s.TextLabel("N/A")
	}
	if amount == 0 {
		if marketColor != nil {
			return textPrice(0, text)
		}
		return s.TextLight(text)
	}
	glyph, direction := "↑ ", 1.0
	if amount < 0 {
		glyph, direction = "↓ ", -1
	}
	if !percentAvailable && marketColor != nil {
		return textPrice(0, glyph+text)
	}
	if math.IsNaN(percent) || math.IsInf(percent, 0) || percent == 0 {
		if marketColor != nil {
			return textPrice(0, glyph+text)
		}
		percent = 0
		style := s.Gain
		if amount < 0 {
			style = s.Loss
		}
		return style.Render(glyph + text)
	}
	return textPrice(math.Abs(percent)*direction, glyph+text)
}

func (s Styles) Flash(direction int) lipgloss.Style {
	if s.noColor {
		return lipgloss.NewStyle()
	}
	if direction == 0 {
		return lipgloss.NewStyle().Foreground(lipgloss.Color(s.textColor.lipglossValue()))
	}
	role := s.Gain
	if direction < 0 {
		role = s.Loss
	}
	return lipgloss.NewStyle().Background(role.GetForeground()).Foreground(lipgloss.Color("#000000")).Bold(true)
}

func (s Styles) CursorColor() color.Color { return s.cursorColor }

func NonemptyNoColor() bool { return os.Getenv("NO_COLOR") != "" }
