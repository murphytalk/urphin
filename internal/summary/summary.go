package summary

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	c "github.com/murphytalk/urphin/internal"
	"github.com/murphytalk/urphin/internal/theme"
)

// Model for summary section
type Model struct {
	width       int
	styles      theme.Styles
	scope       string
	currencies  []CurrencySummary
	fxPairs     []string
	indexes     []string
	fxRates     map[string]c.QuotePrice
	indexQuotes map[string]c.QuotePrice
}

// NewModel returns a model with default values
func NewModel(styles theme.Styles, fxPairs, indexes []string) *Model {
	return &Model{
		width:   80,
		styles:  styles,
		fxPairs: fxPairs,
		indexes: indexes,
	}
}

func (m *Model) SetStyles(styles theme.Styles) { m.styles = styles }

// Init initializes the summary component
func (m *Model) Init() tea.Cmd {
	return nil
}

// Update handles messages for the summary component
func (m *Model) Update(msg tea.Msg) (*Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width

		return m, nil
	case SetCurrencySummariesMsg:
		// Portfolio owner -> summary renderer: precomputed native totals, no conversion.
		m.setCurrencies(msg)
		return m, nil
	}

	return m, nil
}

// View rendering hook for bubbletea
func (m *Model) View() string {
	if m.width <= 0 {
		return ""
	}
	leftWidth, rightWidth := m.panelWidths()
	left, right := m.watchSummaryLines(leftWidth), m.marketGridLines(rightWidth)
	lines := make([]string, max(len(left), len(right)))
	for i := range lines {
		var leftLine, rightLine string
		if i < len(left) {
			leftLine = left[i]
		}
		if i < len(right) {
			rightLine = right[i]
		}
		lines[i] = leftLine + strings.Repeat(" ", max(0, leftWidth-ansi.StringWidth(leftLine))) +
			strings.Repeat(" ", max(0, rightWidth-ansi.StringWidth(rightLine))) + rightLine
	}
	lines = append(lines, m.styles.TextLine(strings.Repeat("━", m.width)))
	return strings.Join(lines, "\n")
}

func (m *Model) panelWidths() (left, right int) {
	right = m.marketGridNaturalWidth(m.width - min(60, m.width/2))
	return m.width - right, right
}

// Height reserves taller panel height plus shared separator.
func (m *Model) Height() int {
	if m.width <= 0 {
		return 0
	}
	left := 1 + 3*len(m.currencies)
	_, rightWidth := m.panelWidths()
	return max(left, len(m.marketGridLines(rightWidth))) + 1
}
