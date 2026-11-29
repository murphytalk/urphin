package summary

import (
	tea "charm.land/bubbletea/v2"
	c "github.com/murphytalk/urphin/internal"
	"github.com/murphytalk/urphin/internal/theme"
)

// Model for summary section
type Model struct {
	width      int
	styles     theme.Styles
	scope      string
	currencies []CurrencySummary
	fxPairs    []string
	fxRates    map[string]c.QuotePrice
}

// NewModel returns a model with default values
func NewModel(styles theme.Styles, fxPairs []string) *Model {
	return &Model{
		width:   80,
		styles:  styles,
		fxPairs: fxPairs,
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
	return m.currencyView()
}
