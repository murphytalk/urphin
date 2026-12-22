package watchlist

import (
	"reflect"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	c "github.com/murphytalk/urphin/internal"
	"github.com/murphytalk/urphin/internal/theme"
	u "github.com/murphytalk/urphin/internal/util"
	"github.com/murphytalk/urphin/internal/watchlist/row"
)

func watchlistStyles() theme.Styles {
	plain := func(text string) string { return text }
	return theme.Styles{Text: plain, TextLight: plain, TextLabel: plain, TextBold: plain, TextLine: plain, Tag: plain,
		TextPrice: func(_ float64, text string) string { return text }}
}

func watchlistFixture() *Model {
	m := NewModel(Config{Sort: "ticker", ShowPositions: true, Styles: watchlistStyles()})
	m.Update(tea.WindowSizeMsg{Width: 180})
	m.Update(SetAssetsMsg{
		{Symbol: "BBB", QuotePrice: c.QuotePrice{Price: 100}, Position: c.Position{Quantity: 10, UnitCost: 90, AvgCost: 110, Value: 1000}},
		{Symbol: "AAA", QuotePrice: c.QuotePrice{Price: 20}, Position: c.Position{Quantity: 10, UnitCost: 15, AvgCost: 25, Value: 200}},
	})
	return m
}

func TestWatchlistMeasuresBothCostsQuantityAndLabels(t *testing.T) {
	for _, test := range []struct {
		name     string
		position c.Position
		variable bool
	}{
		{"VWAP widest", c.Position{Quantity: 1, UnitCost: 123456789, AvgCost: 1, Value: 1}, false},
		{"average widest", c.Position{Quantity: 1, UnitCost: 1, AvgCost: -123456789, Value: 1}, false},
		{"quantity widest", c.Position{Quantity: 123456789, UnitCost: 1, AvgCost: 1, Value: 1}, false},
		{"zero and negative", c.Position{Quantity: 1, UnitCost: 0, AvgCost: -100}, false},
		{"variable precision", c.Position{Quantity: 0.0001, UnitCost: 0.0002, AvgCost: -0.0003}, true},
		{"known costs with no value", c.Position{Quantity: 10, UnitCost: 100, AvgCost: 200}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			asset := &c.Asset{Position: test.position, Meta: c.Meta{IsVariablePrecision: test.variable}, QuoteUnavailable: true}
			widths := getCellWidths([]*c.Asset{asset})
			want := 0
			want = max(want, lipgloss.Width(u.ConvertFloatToString(test.position.Quantity, test.variable)))
			for _, value := range []float64{test.position.UnitCost, test.position.AvgCost} {
				want = max(want, lipgloss.Width(u.ConvertFloatToStringWithThousandsSeparator(value, test.variable))+2)
			}
			if widths.WidthPositionExtended != want || widths.WidthPositionExtendedLabels != lipgloss.Width(row.PositionExtendedLabels) {
				t.Fatalf("widths %+v; wanted value %d and measured labels", widths, want)
			}
			if widths.WidthPosition < 3 || widths.WidthQuote < 3 {
				t.Fatal("N/A must fit before quotes arrive")
			}
		})
	}
}

func TestTopMoverBadgesTrackExactTiedExtremesAndUpdates(t *testing.T) {
	m := NewModel(Config{Styles: watchlistStyles()})
	m.Update(SetAssetsMsg{
		{Symbol: "UP1", QuotePrice: c.QuotePrice{Change: 2, ChangePercent: 2}},
		{Symbol: "UP2", QuotePrice: c.QuotePrice{Change: 2, ChangePercent: 2}},
		{Symbol: "DOWN", QuotePrice: c.QuotePrice{Change: -3, ChangePercent: -3}},
		{Symbol: "FLAT", QuotePrice: c.QuotePrice{Change: .05, ChangePercent: .05}},
	})
	for _, symbol := range []string{"UP1", "UP2"} {
		if !strings.Contains(m.rowsBySymbol[symbol].View(), "Daily Δ") {
			t.Fatalf("%s missing tied leader badge", symbol)
		}
	}
	if !strings.Contains(m.rowsBySymbol["DOWN"].View(), "Daily Δ") {
		t.Fatal("down leader missing badge")
	}
	m.Update(UpdateAssetsMsg{{Symbol: "DOWN", QuotePrice: c.QuotePrice{Change: -.05, ChangePercent: -.05}}})
	if strings.Contains(m.rowsBySymbol["DOWN"].View(), "Daily Δ") {
		t.Fatal("stale down badge retained")
	}
}

func TestBadgeRanksDailyPercentWhenLatestTickDirectionDiffers(t *testing.T) {
	m := NewModel(Config{Styles: watchlistStyles()})
	m.Update(SetAssetsMsg{
		{Symbol: "ADX", QuotePrice: c.QuotePrice{Change: -6.5, ChangePercent: 6.5}},
		{Symbol: "SPMO", QuotePrice: c.QuotePrice{Change: 3.49, ChangePercent: -3.49}},
	})
	if !strings.Contains(m.rowsBySymbol["ADX"].View(), "Daily Δ") {
		t.Fatal("displayed daily decliner missing drop badge")
	}
	if !strings.Contains(m.rowsBySymbol["SPMO"].View(), "Daily Δ") {
		t.Fatal("displayed daily gainer ranked as a drop")
	}
}

func TestDailyAndValueBadgesRankIndependently(t *testing.T) {
	m := NewModel(Config{Styles: watchlistStyles()})
	m.Update(SetAssetsMsg{
		{Symbol: "DAILY", QuotePrice: c.QuotePrice{Change: 3, ChangePercent: 3}, Position: c.Position{UnitCost: 10, Quantity: 10, TotalChange: c.PositionChange{Amount: 20, Percent: 4}}},
		{Symbol: "VALUE", QuotePrice: c.QuotePrice{Change: 2, ChangePercent: 2}, Position: c.Position{UnitCost: 10, Quantity: 10, TotalChange: c.PositionChange{Amount: 40, Percent: 8}}},
		{Symbol: "VALUE-DOWN", QuotePrice: c.QuotePrice{Change: .3, ChangePercent: .3}, Position: c.Position{UnitCost: 10, Quantity: 10, TotalChange: c.PositionChange{Amount: -50, Percent: -10}}},
	})
	for symbol, want := range map[string]string{
		"DAILY":      "Daily Δ",
		"VALUE":      "Value Δ",
		"VALUE-DOWN": "Value Δ",
	} {
		got := ansi.Strip(m.rowsBySymbol[symbol].View())
		if !strings.Contains(got, want) {
			t.Errorf("%s badge = %q; want %q", symbol, got, want)
		}
		if symbol == "DAILY" && strings.Contains(got, "Value Δ") {
			t.Errorf("%s received a non-extreme value badge: %q", symbol, got)
		}
		if symbol != "DAILY" && strings.Contains(got, "Daily Δ") {
			t.Errorf("%s received a non-extreme daily badge: %q", symbol, got)
		}
	}
}

func TestValueBadgesRequireAvailablePositionBasis(t *testing.T) {
	valid := c.Position{UnitCost: 10, Quantity: 10, TotalChange: c.PositionChange{Amount: 20, Percent: 4}}
	invalid := valid
	invalid.UnitCost = 0
	m := NewModel(Config{Styles: watchlistStyles()})
	m.Update(SetAssetsMsg{
		{Symbol: "VALID", Position: valid},
		{Symbol: "NO-BASIS", Position: invalid},
		{Symbol: "NO-POSITION", Position: valid, PositionUnavailable: true},
		{Symbol: "NO-QUOTE", Position: valid, QuoteUnavailable: true},
		{Symbol: "POSITION-ERROR", Position: valid, PositionError: true},
	})
	for _, symbol := range []string{"NO-BASIS", "NO-POSITION", "NO-QUOTE", "POSITION-ERROR"} {
		if got := ansi.Strip(m.rowsBySymbol[symbol].View()); strings.Contains(got, "Value Δ") {
			t.Errorf("%s received a value badge without usable basis: %q", symbol, got)
		}
	}
	if got := ansi.Strip(m.rowsBySymbol["VALID"].View()); !strings.Contains(got, "Value Δ") {
		t.Errorf("valid position missing value badge: %q", got)
	}
}

func TestWatchlistWidthUsesActualChangeAndWeightText(t *testing.T) {
	asset := &c.Asset{
		QuotePrice: c.QuotePrice{Price: 1, Change: -123456789, ChangePercent: -123456789},
		Position:   c.Position{Quantity: 1, Value: 1, Weight: 123456789, TotalChange: c.PositionChange{Amount: -123456789, Percent: -123456789}},
	}
	widths := getCellWidths([]*c.Asset{asset})
	quote := "↓ -123,456,789.00 (-123456789.00%)"
	value := "1.00 (123456789.00%)"
	if widths.WidthQuote < lipgloss.Width(quote) || widths.WidthPosition < max(lipgloss.Width(quote), lipgloss.Width(value)) {
		t.Fatalf("long percentages/amounts must not be clipped: %+v", widths)
	}
	if got := getCellWidths([]*c.Asset{{PositionUnavailable: true, QuoteUnavailable: true}}); got.WidthPosition < 3 || got.WidthQuote < 3 {
		t.Fatal("explicit unavailable values need cells even with an empty position")
	}
	if getCellWidths(nil) != (row.CellWidthsContainer{}) {
		t.Fatal("empty list must not invent data widths")
	}
}

func TestWatchlistRendersDualCostLabelsAndNativeValues(t *testing.T) {
	m := watchlistFixture()
	view := ansi.Strip(m.View())
	for _, text := range []string{"AAA", "BBB", "VWAP:", "Avg Cost:", "Qty:", "90.00", "110.00", "1,000.00", "15.00", "25.00", "200.00"} {
		if !strings.Contains(view, text) {
			t.Errorf("missing %q in %s", text, view)
		}
	}
	if strings.Index(view, "AAA") > strings.Index(view, "BBB") || len(strings.Split(view, "\n")) != 6 {
		t.Fatal("ticker sorting or three-line row layout failed")
	}
	for _, line := range strings.Split(m.View(), "\n") {
		if ansi.StringWidth(line) > 180 {
			t.Fatal("row exceeded terminal width")
		}
	}
}

func TestWatchlistRetainsSymbolRowsWhenSortingAndReplacing(t *testing.T) {
	m := watchlistFixture()
	a, b := m.rowsBySymbol["AAA"], m.rowsBySymbol["BBB"]
	m.Update(ChangeSortMsg("value"))
	if m.rows[0] != b || m.rows[1] != a || m.rowsBySymbol["AAA"] != a || m.rowsBySymbol["BBB"] != b {
		t.Fatal("sort must move row identities, not replace their assets")
	}
	m.Update(ChangeSortMsg("ticker"))
	if m.rows[0] != a || m.rows[1] != b {
		t.Fatal("ticker alias must restore alphabetical row order")
	}
	m.Update(SetAssetsMsg{{Symbol: "BBB", QuotePrice: c.QuotePrice{Price: 100}}})
	if len(m.rows) != 1 || m.rows[0] != b || len(m.rowsBySymbol) != 1 || m.rowsBySymbol["AAA"] != nil || m.assetsBySymbol["AAA"] != nil {
		t.Fatal("replacement must retain present rows and delete stale mappings")
	}
	m.Update(SetAssetsMsg{})
	if len(m.rows) != 0 || len(m.assetsBySymbol) != 0 || len(m.rowsBySymbol) != 0 || m.View() != "" {
		t.Fatal("empty snapshot must clear all display state")
	}
}

func TestWatchlistPartialUpdatesIgnoreOtherSymbolsAndResort(t *testing.T) {
	m := watchlistFixture()
	a, b := m.rowsBySymbol["AAA"], m.rowsBySymbol["BBB"]
	m.Update(ChangeSortMsg("value"))
	updated := *m.assetsBySymbol["AAA"]
	updated.Position.Value, updated.Position.AvgCost = 2000, 123456789
	updated.QuotePrice.Price = 30
	m.Update(UpdateAssetsMsg{updated, {Symbol: "UNRELATED", Position: c.Position{Value: 1e9}}})
	if m.assets[0].Symbol != "AAA" || m.assets[1].Symbol != "BBB" || len(m.assets) != 2 || m.rows[0] != a || m.rows[1] != b {
		t.Fatal("partial update must re-sort visible rows without adding unrelated symbols")
	}
	if m.assetsBySymbol["UNRELATED"] != nil || m.rowsBySymbol["UNRELATED"] != nil {
		t.Fatal("unrelated symbols must not enter visible state")
	}
	if m.cellWidths.WidthPositionExtended < len("123,456,789.00") || !strings.Contains(ansi.Strip(m.View()), "123,456,789.00") {
		t.Fatal("new average cost must refresh all row widths")
	}
}

func TestWatchlistMissingToKnownQuoteAndKnownCostRecovery(t *testing.T) {
	m := NewModel(Config{ShowPositions: true, Styles: watchlistStyles()})
	m.Update(tea.WindowSizeMsg{Width: 140})
	asset := c.Asset{Symbol: "MISSING", QuoteUnavailable: true, PositionUnavailable: true,
		Position: c.Position{Quantity: 10, UnitCost: 90, AvgCost: -10}}
	m.Update(SetAssetsMsg{asset})
	if view := ansi.Strip(m.View()); !strings.Contains(view, "N/A") || !strings.Contains(view, "90.00") || !strings.Contains(view, "-10.00") {
		t.Fatalf("missing quote erased known costs: %s", view)
	}
	asset.QuoteUnavailable, asset.PositionUnavailable = false, false
	asset.QuotePrice.Price, asset.Position.Value = 100, 1000
	if _, cmd := m.Update(UpdateAssetsMsg{asset}); cmd != nil {
		t.Fatal("first known quote must not generate animation commands")
	}
	if view := ansi.Strip(m.View()); strings.Contains(view, "N/A") || !strings.Contains(view, "1,000.00") {
		t.Fatalf("known quote did not replace unavailable valuation: %s", view)
	}
}

func TestWatchlistGroupsPositionValueAndProfitLoss(t *testing.T) {
	asset := &c.Asset{Position: c.Position{
		Value: 1234567.89, UnitCost: 1000, Quantity: 1,
		TotalChange: c.PositionChange{Amount: 2345.67, Percent: 12.34},
	}}
	m := NewModel(Config{ShowPositions: true, Styles: watchlistStyles()})
	m.Update(tea.WindowSizeMsg{Width: 140})
	m.Update(SetAssetsMsg{*asset})
	view := ansi.Strip(m.View())
	for _, text := range []string{"1,234,567.89", "2,345.67"} {
		if !strings.Contains(view, text) {
			t.Errorf("missing grouped position number %q in %s", text, view)
		}
	}
}

func TestWatchlistResizeAndUnknownMessages(t *testing.T) {
	m := watchlistFixture()
	before := append([]*row.Model(nil), m.rows...)
	m.Update(tea.WindowSizeMsg{Width: 79})
	if !strings.Contains(m.View(), "too narrow") {
		t.Fatal("existing narrow-terminal notice should be preserved")
	}
	m.Update(tea.WindowSizeMsg{Width: 200})
	if !reflect.DeepEqual(m.rows, before) || !strings.Contains(m.View(), "Avg Cost:") {
		t.Fatal("resize should retain row identity and restore cost cells")
	}
	if _, cmd := m.Update(struct{}{}); cmd != nil || m.Init() != nil {
		t.Fatal("unknown messages and initialization should not spawn commands")
	}
}

func TestFrameMsgRoutesByIDAcrossReorderAndReplacement(t *testing.T) {
	styles := watchlistStyles()
	styles.Gain = lipgloss.NewStyle().Foreground(lipgloss.Color("#00ff00"))
	styles.Loss = lipgloss.NewStyle().Foreground(lipgloss.Color("#ff0000"))
	m := NewModel(Config{Sort: "ticker", ShowPositions: true, Styles: styles})
	m.Update(tea.WindowSizeMsg{Width: 180})
	m.Update(SetAssetsMsg{
		{Symbol: "BBB", QuotePrice: c.QuotePrice{Price: 100}, Position: c.Position{Quantity: 10, UnitCost: 90, AvgCost: 110, Value: 1000}},
		{Symbol: "AAA", QuotePrice: c.QuotePrice{Price: 20}, Position: c.Position{Quantity: 10, UnitCost: 15, AvgCost: 25, Value: 200}},
	})
	a, b := m.rowsBySymbol["AAA"], m.rowsBySymbol["BBB"]
	idA, idB := a.ID(), b.ID()
	if !m.HasRow(idA) || !m.HasRow(idB) || m.HasRow(idA+idB+100) {
		t.Fatal("rowsByID lookup out of sync after SetAssetsMsg")
	}
	baseViewA := a.View()
	baseViewB := b.View()

	// Trigger upward flashes on both AAA and BBB.
	updatedA := *m.assetsBySymbol["AAA"]
	updatedA.QuotePrice.Price++
	updatedB := *m.assetsBySymbol["BBB"]
	updatedB.QuotePrice.Price++
	_, cmd := m.Update(UpdateAssetsMsg{updatedA, updatedB})
	if cmd == nil {
		t.Fatal("price change did not return flash frame commands")
	}

	frameA := row.FrameMsg{ID: idA, Generation: 1}
	frameB := row.FrameMsg{ID: idB, Generation: 1}
	if !a.HandlesFrame(frameA) || !b.HandlesFrame(frameB) {
		t.Fatal("both rows must report active flash after UpdateAssetsMsg")
	}
	flashingA := a.View()
	flashingB := b.View()
	if flashingA == baseViewA || flashingB == baseViewB {
		t.Fatal("flash style did not change row view")
	}

	// Reorder via sort change and confirm FrameMsg for AAA only clears AAA.
	m.Update(ChangeSortMsg("value"))
	if _, frameCmd := m.Update(frameA); frameCmd != nil {
		t.Fatal("frame expiry scheduled unexpected work")
	}
	if a.HandlesFrame(frameA) {
		t.Fatal("frameA did not expire AAA flash")
	}
	if m.rowsBySymbol["AAA"].View() == flashingA {
		t.Fatal("frameA did not clear AAA flash style")
	}
	if !b.HandlesFrame(frameB) || m.rowsBySymbol["BBB"].View() != flashingB {
		t.Fatal("frameA affected BBB flash")
	}

	// Replace with filtered set that drops AAA; AAA's timer must become a no-op and leave BBB flashing.
	m.Update(SetAssetsMsg{updatedB})
	if m.HasRow(idA) || !m.HasRow(idB) {
		t.Fatal("replacement did not prune removed row ID")
	}
	if _, frameCmd := m.Update(frameA); frameCmd != nil {
		t.Fatal("timer for removed row scheduled work")
	}
	if !b.HandlesFrame(frameB) || m.rowsBySymbol["BBB"].View() != flashingB {
		t.Fatal("timer for removed AAA affected BBB")
	}

	// Expiring BBB clears BBB's active flash.
	if _, frameCmd := m.Update(frameB); frameCmd != nil {
		t.Fatal("frame for remaining row scheduled unexpected work")
	}
	if b.HandlesFrame(frameB) {
		t.Fatal("frameB did not expire BBB flash")
	}
	if m.rowsBySymbol["BBB"].View() == flashingB {
		t.Fatal("frameB did not clear BBB flash style")
	}
}
