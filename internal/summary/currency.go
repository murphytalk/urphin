package summary

import (
	"cmp"
	"maps"
	"math"
	"slices"
	"strings"

	grid "github.com/achannarasappa/term-grid"
	"github.com/charmbracelet/x/ansi"
	c "github.com/murphytalk/urphin/internal"
	"github.com/murphytalk/urphin/internal/theme"
	u "github.com/murphytalk/urphin/internal/util"
)

// CurrencySummary contains native totals and an optional base-currency value.
type CurrencySummary struct {
	Currency                                string
	BaseCurrency                            string
	Value, VWAPCost, AvgCost                float64
	BaseValue                               float64
	DayChange, VWAPChange, AvgCostChange    c.PositionChange
	ValueUnavailable, BaseValueUnavailable  bool
	DayChangeUnavailable, ChangeUnavailable bool
	VWAPCostUnavailable, AvgCostUnavailable bool
}

// SetCurrencySummariesMsg carries portfolio/scope-owner totals to the summary renderer.
type SetCurrencySummariesMsg struct {
	Scope     string
	Summaries []CurrencySummary
	FXRates   map[string]c.QuotePrice
}

func (m *Model) setCurrencies(msg SetCurrencySummariesMsg) {
	// Portfolio owner supplies scoped totals; this renderer never queries feeds or the backend.
	m.native = true
	m.scope = msg.Scope
	m.currencies = slices.Clone(msg.Summaries)
	m.fxRates = maps.Clone(msg.FXRates)
	slices.SortStableFunc(m.currencies, func(a, b CurrencySummary) int {
		return cmp.Compare(a.Currency, b.Currency)
	})
}

// Height lets the layout owner reserve the heading, three lines per currency, and separator.
func (m *Model) Height() int {
	if m.width <= 0 {
		return 0
	}
	if m.native {
		return 3*len(m.currencies) + 2
	}
	if m.width < 80 {
		return 0
	}
	return 2
}

func (m *Model) currencyView() string {
	if m.width <= 0 {
		return ""
	}
	scope := singleLine(m.scope)
	if scope == "" {
		scope = "Portfolio"
	}
	headingText := m.styles.TextBold("Summary: " + scope)
	if name, watchlist := strings.CutPrefix(scope, "Watchlist: "); watchlist {
		headingText = m.styles.TextBold("Summary: Watchlist: ") + m.styles.Accent.Render(name)
	}
	heading := ansi.Truncate(headingText, m.width, "")
	if len(m.fxPairs) > 0 {
		pairTexts := make([]string, 0, len(m.fxPairs))
		for _, pair := range m.fxPairs {
			pairTexts = append(pairTexts, m.styles.TextBold(pair)+" "+m.fxRateText(m.fxRates[pair]))
		}
		pairs := strings.Join(pairTexts, m.styles.TextLabel(" • "))
		pairs = ansi.Truncate(pairs, m.width, "…")
		heading = ansi.Truncate(heading, max(0, m.width-ansi.StringWidth(pairs)-1), "…")
		heading += strings.Repeat(" ", max(0, m.width-ansi.StringWidth(heading)-ansi.StringWidth(pairs))) + pairs
	}
	lines := []string{heading}
	rows, ok := m.currencyGridLines(true)
	if !ok {
		rows, ok = m.currencyGridLines(false)
	}
	if ok {
		lines = append(lines, rows...)
	} else {
		for _, currency := range m.currencies {
			lines = append(lines, m.currencyLines(currency)...)
		}
	}
	lines = append(lines, m.styles.TextLine(strings.Repeat("━", m.width)))
	return strings.Join(lines, "\n")
}

type currencyGridRow struct {
	currency                               string
	labels, amounts, changeLabels, changes [3]string
}

func (m *Model) currencyGridLines(percent bool) ([]string, bool) {
	rows := make([]currencyGridRow, 0, len(m.currencies))
	var widths [5]int
	for _, s := range m.currencies {
		currency := singleLine(s.Currency)
		if currency == "" {
			currency = "Unknown"
		}
		row := currencyGridRow{currency: m.styles.Accent.Render(currency)}
		row.labels = [3]string{m.styles.TextLabel("Value:"), m.styles.TextLabel("VWAP Cost:"), m.styles.TextLabel("Avg Cost:")}
		row.changeLabels = [3]string{m.styles.TextLabel("Day Change:"), m.styles.TextLabel("VWAP P&L:"), m.styles.TextLabel("Avg Cost P&L:")}
		row.amounts = [3]string{
			m.styles.Text(u.ConvertFloatToStringWithThousandsSeparator(s.Value, false)),
			m.styles.Text(u.ConvertFloatToStringWithThousandsSeparator(s.VWAPCost, false)),
			m.styles.Text(u.ConvertFloatToStringWithThousandsSeparator(s.AvgCost, false)),
		}
		if s.ValueUnavailable {
			row.amounts[0] = m.styles.TextLabel("N/A")
		}
		if s.VWAPCostUnavailable {
			row.amounts[1] = m.styles.TextLabel("N/A")
		}
		if s.AvgCostUnavailable {
			row.amounts[2] = m.styles.TextLabel("N/A")
		}
		if s.BaseCurrency != "" && !strings.EqualFold(s.Currency, s.BaseCurrency) {
			baseValue := m.styles.Text(u.ConvertFloatToStringWithThousandsSeparator(s.BaseValue, false))
			if s.BaseValueUnavailable {
				baseValue = m.styles.TextLabel("N/A")
			}
			row.amounts[0] += m.styles.TextLabel(" ("+s.BaseCurrency+" ") + baseValue + m.styles.TextLabel(")")
		}
		row.changes = [3]string{
			m.currencyChange(s.DayChange, s.ValueUnavailable || s.DayChangeUnavailable, true, percent, false),
			m.currencyChange(s.VWAPChange, s.ValueUnavailable || s.ChangeUnavailable, s.VWAPCost > 0, percent, true),
			m.currencyChange(s.AvgCostChange, s.ValueUnavailable || s.ChangeUnavailable, s.AvgCost > 0, percent, true),
		}
		underline := ansi.NewStyle().Underline(true)
		row.labels[2], row.amounts[2] = underline.Styled(row.labels[2]), underline.Styled(row.amounts[2])
		widths[0] = max(widths[0], ansi.StringWidth(row.currency))
		for i := range 3 {
			widths[1] = max(widths[1], ansi.StringWidth(row.labels[i]))
			widths[2] = max(widths[2], ansi.StringWidth(row.amounts[i]))
			widths[3] = max(widths[3], ansi.StringWidth(row.changeLabels[i]))
			widths[4] = max(widths[4], ansi.StringWidth(row.changes[i]))
		}
		rows = append(rows, row)
	}
	if len(rows) == 0 {
		return nil, true
	}
	if widths[0]+widths[1]+widths[2]+widths[3]+widths[4]+4 > m.width {
		return nil, false
	}
	gridRows := make([]grid.Row, 0, len(rows))
	for _, row := range rows {
		gridRows = append(gridRows, grid.Row{Width: m.width, Cells: []grid.Cell{
			{Text: row.currency, Width: widths[0]},
			{Text: strings.Join(row.labels[:], "\n"), Width: widths[1], Align: grid.Right},
			{Text: strings.Join(row.amounts[:], "\n"), Width: widths[2], Align: grid.Right},
			{Text: strings.Join(row.changeLabels[:], "\n"), Width: widths[3], Align: grid.Right},
			{Text: strings.Join(row.changes[:], "\n"), Width: widths[4], Align: grid.Right},
		}})
	}
	return strings.Split(strings.TrimSuffix(grid.Render(grid.Grid{Rows: gridRows, GutterHorizontal: 1}), "\n"), "\n"), true
}

type currencyLineParts struct {
	prefix, amount, changePrefix, change string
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

func (m *Model) currencyLines(s CurrencySummary) []string {
	type layout struct {
		compact, percent bool
	}
	layouts := [3]layout{{percent: true}, {percent: true}, {percent: true}}

	for {
		parts := [3]currencyLineParts{}
		amountEnd := 0
		for metric := range 3 {
			parts[metric] = m.currencyLineParts(s, metric, layouts[metric].compact, layouts[metric].percent)
			end := ansi.StringWidth(parts[metric].prefix) + ansi.StringWidth(parts[metric].amount)
			amountEnd = max(amountEnd, end)
		}
		changeEnd := 0
		for _, part := range parts {
			end := amountEnd + ansi.StringWidth(part.changePrefix) + ansi.StringWidth(part.change)
			changeEnd = max(changeEnd, end)
		}

		lines := make([]string, len(parts))
		changed := false
		for metric, part := range parts {
			amountPadding := amountEnd - ansi.StringWidth(part.prefix) - ansi.StringWidth(part.amount)
			changePadding := changeEnd - amountEnd - ansi.StringWidth(part.changePrefix) - ansi.StringWidth(part.change)
			line := part.prefix + strings.Repeat(" ", amountPadding) + part.amount + part.changePrefix +
				strings.Repeat(" ", changePadding) + part.change
			if ansi.StringWidth(line) > m.width {
				if layouts[metric].percent {
					layouts[metric].percent = false
					changed = true
				} else if !layouts[metric].compact {
					layouts[metric].compact = true
					changed = true
				}
			}
			lines[metric] = line
		}
		if !changed {
			for metric, line := range lines {
				if ansi.StringWidth(line) > m.width {
					part := m.currencyLineParts(s, metric, layouts[metric].compact, layouts[metric].percent)
					lines[metric] = part.prefix + part.amount + part.changePrefix + part.change
				}
			}
			for i, line := range lines {
				lines[i] = ansi.Truncate(line, m.width, "")
			}
			return lines
		}
	}
}

func (m *Model) currencyLineParts(s CurrencySummary, metric int, compact, percent bool) currencyLineParts {
	if metric == 0 {
		currency := singleLine(s.Currency)
		if currency == "" {
			currency = "Unknown"
		}
		valueLabel, dayLabel := "Value: ", "Day Change: "
		if compact {
			valueLabel, dayLabel = "V: ", "D: "
		}
		value := m.styles.Text(u.ConvertFloatToStringWithThousandsSeparator(s.Value, false))
		if s.ValueUnavailable {
			value = m.styles.TextLabel("N/A")
		}
		if s.BaseCurrency != "" && !strings.EqualFold(s.Currency, s.BaseCurrency) {
			baseValue := m.styles.Text(u.ConvertFloatToStringWithThousandsSeparator(s.BaseValue, false))
			if s.BaseValueUnavailable {
				baseValue = m.styles.TextLabel("N/A")
			}
			value += m.styles.TextLabel(" ("+s.BaseCurrency+" ") + baseValue + m.styles.TextLabel(")")
		}
		return currencyLineParts{
			prefix:       m.styles.Accent.Render(currency) + m.styles.TextLabel(" • "+valueLabel),
			amount:       value,
			changePrefix: m.styles.TextLabel(" • " + dayLabel),
			change:       m.currencyChange(s.DayChange, s.ValueUnavailable || s.DayChangeUnavailable, true, percent, false),
		}
	}
	cost, change, costUnavailable := s.VWAPCost, s.VWAPChange, s.VWAPCostUnavailable
	costLabel, changeLabel := "VWAP Cost: ", "VWAP P&L: "
	if metric == 2 {
		cost, change = s.AvgCost, s.AvgCostChange
		costUnavailable = s.AvgCostUnavailable
		costLabel, changeLabel = "Avg Cost: ", "Avg Cost P&L: "
	}
	if compact {
		costLabel, changeLabel = "VWAP: ", "P/L: "
		if metric == 2 {
			costLabel = "Avg: "
		}
	}
	value := m.styles.Text(u.ConvertFloatToStringWithThousandsSeparator(cost, false))
	if costUnavailable {
		value = m.styles.TextLabel("N/A")
	}
	prefix, amount := "  "+m.styles.TextLabel(costLabel), value
	if metric == 2 {
		underline := ansi.NewStyle().Underline(true)
		prefix = "  " + underline.Styled(m.styles.TextLabel(costLabel))
		amount = underline.Styled(value)
	}
	return currencyLineParts{
		prefix:       prefix,
		amount:       amount,
		changePrefix: m.styles.TextLabel(" • " + changeLabel),
		change:       m.currencyChange(change, s.ValueUnavailable || s.ChangeUnavailable, cost > 0, percent, true),
	}
}

func (m *Model) currencyChange(change c.PositionChange, unavailable, validBasis, percent, valueChange bool) string {
	if unavailable {
		return m.styles.TextLabel("N/A")
	}
	text := u.ConvertFloatToStringWithThousandsSeparator(change.Amount, false)
	if percent {
		if validBasis {
			text += " (" + changePercentText(change.Percent) + "%)"
		} else {
			text += " (N/A)"
		}
	}
	if valueChange {
		return theme.FormatValueChangeWithAvailability(m.styles, change.Amount, change.Percent, text, validBasis)
	}
	return theme.FormatChangeWithAvailability(m.styles, change.Amount, change.Percent, text, validBasis)
}

func singleLine(text string) string {
	return strings.NewReplacer("\n", " ", "\r", " ", "\t", " ").Replace(text)
}

func changePercentText(percent float64) string {
	text := u.ConvertFloatToString(percent, false)
	if percent > -10 && percent < 10 {
		if strings.HasPrefix(text, "-") {
			return "-0" + text[1:]
		}
		return "0" + text
	}
	return text
}
