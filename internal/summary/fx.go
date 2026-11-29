package summary

import (
	"math"
	"strings"

	"github.com/charmbracelet/x/ansi"
	c "github.com/murphytalk/urphin/internal"
	"github.com/murphytalk/urphin/internal/theme"
	u "github.com/murphytalk/urphin/internal/util"
)

func (m *Model) marketGridNaturalWidth(maxWidth int) int {
	separatorWidth := ansi.StringWidth(m.styles.TextLabel(" • "))
	return max(quoteGridNaturalWidth(m.fxPairTexts(), maxWidth, separatorWidth), quoteGridNaturalWidth(m.indexTexts(), maxWidth, separatorWidth))
}

func quoteGridNaturalWidth(quotes []quoteText, maxWidth, separatorWidth int) int {
	if len(quotes) == 0 || maxWidth <= 0 {
		return 0
	}
	columns := min(4, len(quotes))
	for columns > 1 {
		if quoteGridWidth(quoteColumnWidths(quotes, columns), separatorWidth) <= maxWidth {
			break
		}
		columns--
	}
	return min(maxWidth, quoteGridWidth(quoteColumnWidths(quotes, columns), separatorWidth))
}

func (m *Model) marketGridLines(width int) []string {
	separator := m.styles.TextLabel(" • ")
	fxLines, indexLines := quoteGridLines(m.fxPairTexts(), width, separator), quoteGridLines(m.indexTexts(), width, separator)
	if len(fxLines) > 0 && len(indexLines) > 0 {
		fxLines = append(fxLines, m.styles.TextLine(strings.Repeat("─", width)))
	}
	return append(fxLines, indexLines...)
}

func quoteGridLines(quotes []quoteText, width int, separator string) []string {
	if width <= 0 || len(quotes) == 0 {
		return nil
	}
	columns := min(4, len(quotes), width)
	separatorWidth := ansi.StringWidth(separator)
	widths := quoteColumnWidths(quotes, columns)
	for columns > 1 && quoteGridWidth(widths, separatorWidth) > width {
		columns--
		widths = quoteColumnWidths(quotes, columns)
	}
	if quoteGridWidth(widths, separatorWidth) > width {
		gapWidth := min(separatorWidth, max(0, (width-columns)/max(1, columns-1)))
		cellWidth := max(1, (width-gapWidth*(columns-1))/columns)
		for column := range widths {
			widths[column] = cellWidth
		}
	}

	lines := make([]string, 0, (len(quotes)+columns-1)/columns)
	for start := 0; start < len(quotes); start += columns {
		var cells []string
		for column := 0; column < columns; column++ {
			pairIndex := start + column
			cell := ""
			if pairIndex < len(quotes) {
				quote := quotes[pairIndex]
				symbol, rate := quote.symbol, quote.rate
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

type quoteText struct {
	symbol string
	rate   string
}

func quoteColumnWidths(quotes []quoteText, columns int) []int {
	widths := make([]int, columns)
	for i, quote := range quotes {
		column := i % columns
		widths[column] = max(widths[column], ansi.StringWidth(quote.symbol)+1+ansi.StringWidth(quote.rate))
	}
	return widths
}

func quoteGridWidth(widths []int, separatorWidth int) int {
	width := separatorWidth * (len(widths) - 1)
	for _, columnWidth := range widths {
		width += columnWidth
	}
	return width
}

func (m *Model) fxPairTexts() []quoteText {
	pairs := make([]quoteText, 0, len(m.fxPairs))
	for _, pair := range m.fxPairs {
		pairs = append(pairs, quoteText{symbol: m.styles.TextBold(pair), rate: m.marketQuoteText(m.fxRates[pair], false)})
	}
	return pairs
}

func (m *Model) indexTexts() []quoteText {
	quotes := make([]quoteText, 0, len(m.indexes))
	for _, symbol := range m.indexes {
		quotes = append(quotes, quoteText{symbol: m.styles.Accent.Bold(true).Render(symbol), rate: m.marketQuoteText(m.indexQuotes[symbol], true)})
	}
	return quotes
}

func (m *Model) marketQuoteText(quote c.QuotePrice, thousands bool) string {
	if quote.Price <= 0 || math.IsNaN(quote.Price) || math.IsInf(quote.Price, 0) {
		return m.styles.TextLabel("N/A")
	}
	text := u.ConvertFloatToString(quote.Price, true)
	if thousands {
		text = u.ConvertFloatToStringWithThousandsSeparator(quote.Price, true)
	}
	change := quote.Price - quote.PricePrevClose
	percent := change / quote.PricePrevClose * 100
	if quote.PricePrevClose <= 0 || math.IsNaN(percent) || math.IsInf(percent, 0) {
		return m.styles.TextLight(text + " (N/A)")
	}
	return theme.FormatChange(m.styles, change, percent, text+" ("+changePercentText(percent)+"%)")
}
