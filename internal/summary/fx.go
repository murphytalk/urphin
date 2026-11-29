package summary

import (
	"math"
	"strings"

	"github.com/charmbracelet/x/ansi"
	c "github.com/murphytalk/urphin/internal"
	"github.com/murphytalk/urphin/internal/theme"
	u "github.com/murphytalk/urphin/internal/util"
)

func (m *Model) fxGridNaturalWidth(maxWidth int) int {
	pairs := m.fxPairTexts()
	if len(pairs) == 0 || maxWidth <= 0 {
		return 0
	}
	columns := min(4, len(pairs))
	separatorWidth := ansi.StringWidth(m.styles.TextLabel(" • "))
	for columns > 1 {
		if fxGridWidth(fxColumnWidths(pairs, columns), separatorWidth) <= maxWidth {
			break
		}
		columns--
	}
	return min(maxWidth, fxGridWidth(fxColumnWidths(pairs, columns), separatorWidth))
}

func (m *Model) fxGridLines(width int) []string {
	pairs := m.fxPairTexts()
	if width <= 0 || len(pairs) == 0 {
		return nil
	}
	columns := min(4, len(pairs), width)
	separator := m.styles.TextLabel(" • ")
	separatorWidth := ansi.StringWidth(separator)
	widths := fxColumnWidths(pairs, columns)
	for columns > 1 && fxGridWidth(widths, separatorWidth) > width {
		columns--
		widths = fxColumnWidths(pairs, columns)
	}
	if fxGridWidth(widths, separatorWidth) > width {
		gapWidth := min(separatorWidth, max(0, (width-columns)/max(1, columns-1)))
		cellWidth := max(1, (width-gapWidth*(columns-1))/columns)
		for column := range widths {
			widths[column] = cellWidth
		}
	}

	lines := make([]string, 0, (len(pairs)+columns-1)/columns)
	for start := 0; start < len(pairs); start += columns {
		var cells []string
		for column := 0; column < columns; column++ {
			pairIndex := start + column
			cell := ""
			if pairIndex < len(pairs) {
				pair := pairs[pairIndex]
				symbol, rate := pair.symbol, pair.rate
				cellWidth := widths[column]
				symbolWidth, rateWidth := ansi.StringWidth(symbol), ansi.StringWidth(rate)
				if rateWidth >= cellWidth {
					symbol = ""
					rate = ansi.Truncate(rate, cellWidth, "…")
					symbolWidth, rateWidth = 0, ansi.StringWidth(rate)
				} else if symbolWidth+rateWidth+1 > cellWidth {
					symbol = ansi.Truncate(symbol, cellWidth-rateWidth-1, "…")
					symbolWidth = ansi.StringWidth(symbol)
				}
				gapWidth := cellWidth - symbolWidth - rateWidth
				if symbolWidth > 0 {
					gapWidth = max(1, gapWidth)
				}
				cell = symbol + strings.Repeat(" ", gapWidth) + rate
			}
			cells = append(cells, cell+strings.Repeat(" ", max(0, widths[column]-ansi.StringWidth(cell))))
		}
		lines = append(lines, strings.Join(cells, separator))
	}
	return lines
}

type fxPairText struct {
	symbol string
	rate   string
}

func fxColumnWidths(pairs []fxPairText, columns int) []int {
	widths := make([]int, columns)
	for i, pair := range pairs {
		column := i % columns
		widths[column] = max(widths[column], ansi.StringWidth(pair.symbol)+1+ansi.StringWidth(pair.rate))
	}
	return widths
}

func fxGridWidth(widths []int, separatorWidth int) int {
	width := separatorWidth * (len(widths) - 1)
	for _, columnWidth := range widths {
		width += columnWidth
	}
	return width
}

func (m *Model) fxPairTexts() []fxPairText {
	pairs := make([]fxPairText, 0, len(m.fxPairs))
	for _, pair := range m.fxPairs {
		pairs = append(pairs, fxPairText{symbol: m.styles.TextBold(pair), rate: m.fxRateText(m.fxRates[pair])})
	}
	return pairs
}

func (m *Model) fxRateText(quote c.QuotePrice) string {
	if quote.Price <= 0 || math.IsNaN(quote.Price) || math.IsInf(quote.Price, 0) {
		return m.styles.TextLabel("N/A")
	}
	text := u.ConvertFloatToString(quote.Price, true)
	change := quote.Price - quote.PricePrevClose
	percent := change / quote.PricePrevClose * 100
	if quote.PricePrevClose <= 0 || math.IsNaN(percent) || math.IsInf(percent, 0) {
		return m.styles.TextLight(text + " (N/A)")
	}
	return theme.FormatChange(m.styles, change, percent, text+" ("+changePercentText(percent)+"%)")
}
