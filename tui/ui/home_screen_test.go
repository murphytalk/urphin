package ui

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	databackend "github.com/murphytalk/urphin/data/backend"
	c "github.com/murphytalk/urphin/internal"
	"github.com/murphytalk/urphin/internal/theme"
	"github.com/murphytalk/urphin/internal/watchlist/row"
	"github.com/murphytalk/urphin/shared/portfolio"
	"github.com/murphytalk/urphin/tui/commands/registry"
	"github.com/murphytalk/urphin/tui/setup"
	"github.com/murphytalk/urphin/tui/ui/cmdview"
	"github.com/murphytalk/urphin/tui/ui/textinput"
)

type uiTestBackend struct {
	databackend.DataBackend
	lists         []databackend.Watchlist
	candidates    []string
	positions     map[string]databackend.Position
	watchErr      error
	positionErr   map[string]error
	txs           []databackend.Tx
	watchCalls    int
	positionCalls []string
	brokers       []*string
	closeCalls    int
}

type mutationFollowupBackend struct {
	*uiTestBackend
	events  []string
	filters map[string]string
	txErr   error
}

func (b *mutationFollowupBackend) AddTrade(_ context.Context, trade databackend.Tx) (databackend.TradeResult, error) {
	b.events = append(b.events, "write")
	if b.positions != nil {
		b.candidates = []string{trade.Ticker}
		position := b.positions[trade.Ticker]
		switch trade.Side {
		case databackend.SideBuy:
			position.Shares += trade.Shares
		case databackend.SideSell:
			position.Shares -= trade.Shares
		}
		position.Ccy = "USD"
		b.positions[trade.Ticker] = position
	}
	return databackend.TradeResult{ID: 44}, nil
}

func (b *mutationFollowupBackend) TransferPosition(context.Context, databackend.TransferRequest) (databackend.TransferResult, error) {
	b.events = append(b.events, "write")
	return databackend.TransferResult{Shares: 2, Price: 8, Currency: "USD"}, nil
}

func (b *mutationFollowupBackend) GetEquityTx(_ context.Context, _, ticker, broker *string, _ *time.Time, _ []c.AssetClass) ([]databackend.Tx, error) {
	b.events = append(b.events, "tx")
	b.filters = map[string]string{}
	if ticker != nil {
		b.filters["ticker"] = *ticker
	}
	if broker != nil {
		b.filters["broker"] = *broker
	}
	return nil, b.txErr
}

func (b *uiTestBackend) GetAssetsWithPositions(context.Context, *string, []c.AssetClass) ([]string, error) {
	return slices.Clone(b.candidates), nil
}

func (b *uiTestBackend) GetEquityTx(context.Context, *string, *string, *string, *time.Time, []c.AssetClass) ([]databackend.Tx, error) {
	return slices.Clone(b.txs), nil
}

func (b *uiTestBackend) GetWatchList(_ context.Context, name *string) ([]databackend.Watchlist, error) {
	b.watchCalls++
	if name != nil {
		return nil, errors.New("expected all watchlists, not a name filter")
	}
	lists := slices.Clone(b.lists)
	for i := range lists {
		lists[i].Tickers = slices.Clone(lists[i].Tickers)
		lists[i].Themes = slices.Clone(lists[i].Themes)
	}
	return lists, b.watchErr
}

func (b *uiTestBackend) CalculatePositionAndVWAP(_ context.Context, broker *string, symbol string) (databackend.PositionWithAssetRatio, error) {
	b.positionCalls = append(b.positionCalls, symbol)
	b.brokers = append(b.brokers, broker)
	return databackend.PositionWithAssetRatio{Pos: b.positions[symbol]}, b.positionErr[symbol]
}

func (b *uiTestBackend) Close(context.Context) error {
	b.closeCalls++
	return nil
}

func uiTestStyles() theme.Styles {
	plain := func(text string) string { return text }
	return theme.Styles{
		Text: plain, TextLight: plain, TextLabel: plain, TextBold: plain, TextLine: plain, Tag: plain,
		TextPrice: func(_ float64, text string) string { return text },
	}
}

func uiTestApp(b *uiTestBackend) setup.AppCtx {
	return setup.AppCtx{
		Db: b, Styles: uiTestStyles(),
		Settings: &c.Settings{Sort: "user", ShowSummary: true, BaseCurrency: "USD", FollowWatchlist: true},
	}
}

func uiTestModel(t *testing.T, lists []databackend.Watchlist, positions map[string]databackend.Position) *Model {
	t.Helper()
	m, err := NewModel(context.Background(), uiTestApp(&uiTestBackend{lists: lists, positions: positions}))
	if err != nil {
		t.Fatalf("NewModel: %v", err)
	}
	m.Init()
	t.Cleanup(m.portfolio.Close)
	return m
}

func uiTestQuote(symbol, currency string, price, previous float64) c.QuoteUpdate {
	return c.NewQuoteUpdate(c.AssetQuote{
		Symbol: symbol, Name: "Company " + symbol, Class: c.AssetClassStock,
		Currency:   c.Currency{FromCurrencyCode: currency, ToCurrencyCode: "GBP", Rate: 99},
		QuotePrice: c.QuotePrice{Price: price, PricePrevClose: previous, Change: price - previous},
	}, 0, 0)
}

func uiTestKey(code rune, modifiers ...tea.KeyMod) tea.KeyPressMsg {
	key := tea.Key{Code: code}
	for _, modifier := range modifiers {
		key.Mod |= modifier
	}
	return tea.KeyPressMsg(key)
}

type QuoteBatchMsg []c.QuoteUpdate

func uiTestUpdate(t *testing.T, m *Model, msg tea.Msg) tea.Cmd {
	t.Helper()
	if updates, ok := msg.(QuoteBatchMsg); ok {
		next := m.snapshot
		next.Quotes = make(map[string]c.AssetQuote, len(m.snapshot.Quotes))
		maps.Copy(next.Quotes, m.snapshot.Quotes)
		for _, q := range updates {
			if q.Symbol == "" {
				q.Symbol = q.Meta.SymbolInSourceAPI
			}
			if slices.Contains(next.Symbols, q.Symbol) || slices.Contains(next.FXPairs, q.Symbol) || slices.Contains(next.Indexes, q.Symbol) {
				portfolio.MergeQuote(next.Quotes, q)
			}
		}
		return m.applySnapshot(next)
	}
	updated, cmd := m.Update(msg)
	if updated != m {
		t.Fatal("Update replaced the sole portfolio owner")
	}
	return cmd
}

func TestNewModelDeduplicatesBackendLoadsAndPreservesListMetadata(t *testing.T) {
	lists := []databackend.Watchlist{
		{Name: "First", Tickers: []string{"B", "A", "B", "A"}, Themes: []string{"income", "日本"}},
		{Name: "Second", Tickers: []string{"C", "B", "Z", "C"}, Themes: []string{"growth"}},
		{Name: "Empty", Tickers: []string{}},
	}
	positions := map[string]databackend.Position{}
	for i, symbol := range []string{"A", "B", "C", "Z"} {
		positions[symbol] = databackend.Position{
			Sym: symbol, Ccy: []string{"USD", "EUR", "JPY", ""}[i], Shares: float64(i + 1),
			VWAP: 10, AvgCost: 8, TotalFee: 2, Liquidated: 7,
		}
	}
	b := &uiTestBackend{lists: lists, positions: positions}
	m, err := NewModel(context.Background(), uiTestApp(b))
	if err != nil {
		t.Fatal(err)
	}
	wantSymbols := []string{"A", "B", "C", "Z"}
	if !slices.Equal(m.snapshot.Symbols, wantSymbols) || !slices.Equal(b.positionCalls, wantSymbols) || b.watchCalls != 1 {
		t.Fatalf("symbols %v, backend loads %v, watch calls %d", m.snapshot.Symbols, b.positionCalls, b.watchCalls)
	}
	for _, broker := range b.brokers {
		if broker != nil {
			t.Fatal("positions must aggregate all brokers exactly once per symbol")
		}
	}
	wantLists := slices.Clone(lists)
	wantLists[0].Tickers, wantLists[1].Tickers = []string{"B", "A"}, []string{"C", "B", "Z"}
	if !reflect.DeepEqual(m.app.Watchlists, wantLists) || !reflect.DeepEqual(m.snapshot.Positions, positions) {
		t.Fatalf("list metadata/order or native backend fields lost: lists %#v, positions %#v", m.app.Watchlists, m.snapshot.Positions)
	}
	if !m.app.Settings.FollowWatchlist {
		t.Fatal("follow mode must be enabled by default")
	}
	if !slices.Equal(m.visibleSymbols(), []string{"B", "A"}) || m.listName() != "First" || b.closeCalls != 0 {
		t.Fatal("initial selection or application/backend ownership changed")
	}
}

func TestNewModelUsesZeroForUnmatchedPositionLot(t *testing.T) {
	backend := &uiTestBackend{
		lists:       []databackend.Watchlist{{Name: "Main", Tickers: []string{"A", "B"}}},
		positions:   map[string]databackend.Position{"B": {Sym: "B", Shares: 2}},
		positionErr: map[string]error{"A": fmt.Errorf("calculate position: %w: 0.99999999 shares remain without an open lot", databackend.ErrUnmatchedPositionLot)},
	}
	m, err := NewModel(context.Background(), uiTestApp(backend))
	if err != nil {
		t.Fatal(err)
	}
	if position, exists := m.snapshot.Positions["A"]; !exists || position.Shares != 0 || m.snapshot.PositionErrors["A"] == nil || m.snapshot.Positions["B"].Shares != 2 || !slices.Equal(backend.positionCalls, []string{"A", "B"}) {
		t.Fatalf("positions=%v, calls=%v", m.snapshot.Positions, backend.positionCalls)
	}
	uiTestUpdate(t, m, QuoteBatchMsg{uiTestQuote("A", "USD", 10, 9), uiTestQuote("B", "USD", 20, 19)})
	if asset := m.assets([]string{"A"})[0]; asset.Position.Quantity != 0 || asset.Position.Value != 0 || !asset.PositionError || asset.QuoteUnavailable {
		t.Fatalf("failed position asset = %#v", asset)
	}
	if s := uiTestSummary(t, m, "USD"); s.Value != 40 || s.ValueUnavailable {
		t.Fatalf("summary includes failed position or hides known value: %#v", s)
	}
}

func TestNewModelValidationAndWrappedBackendErrors(t *testing.T) {
	sentinel := errors.New("backend unavailable")
	for _, tc := range []struct {
		name string
		app  setup.AppCtx
		want string
		wrap bool
	}{
		{"nil backend", setup.AppCtx{Settings: &c.Settings{}}, "data backend and settings", false},
		{"nil settings", setup.AppCtx{Db: &uiTestBackend{}}, "data backend and settings", false},
		{"watchlists error", uiTestApp(&uiTestBackend{watchErr: sentinel}), "load watchlists", true},
		{"empty ticker", uiTestApp(&uiTestBackend{lists: []databackend.Watchlist{{Name: "Bad", Tickers: []string{""}}}}), "watchlist \"Bad\" contains an empty ticker", false},
		{"spaces ticker", uiTestApp(&uiTestBackend{lists: []databackend.Watchlist{{Tickers: []string{"  "}}}}), "empty ticker", false},
		{"control whitespace ticker", uiTestApp(&uiTestBackend{lists: []databackend.Watchlist{{Tickers: []string{"\t\r\n"}}}}), "empty ticker", false},
		{"position error", uiTestApp(&uiTestBackend{lists: []databackend.Watchlist{{Tickers: []string{"A", "B"}}}, positionErr: map[string]error{"A": sentinel}}), "load position \"A\"", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, err := NewModel(context.Background(), tc.app)
			if m != nil || err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("model %v, error %v, want %q", m, err, tc.want)
			}
			if tc.wrap && !errors.Is(err, sentinel) {
				t.Fatal("backend error identity was lost")
			}
			if b, ok := tc.app.Db.(*uiTestBackend); ok {
				if b.closeCalls != 0 || (tc.name == "position error" && !slices.Equal(b.positionCalls, []string{"A"})) {
					t.Fatal("constructor closed the backend or continued after a position error")
				}
			}
		})
	}
}

func TestNewModelEmptyListsAndEmptyWatchlists(t *testing.T) {
	for _, tc := range []struct {
		name  string
		lists []databackend.Watchlist
		label string
	}{
		{"no lists", nil, "None"},
		{"empty slice", []databackend.Watchlist{}, "None"},
		{"one empty list", []databackend.Watchlist{{Name: "Empty"}}, "Empty"},
		{"multiple empty lists", []databackend.Watchlist{{Name: "First"}, {Name: "Second"}}, "First"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := uiTestModel(t, tc.lists, nil)
			if len(m.snapshot.Symbols) != 0 || len(m.visibleSymbols()) != 0 || m.listName() != tc.label {
				t.Fatal("empty portfolio state is not inert")
			}
			uiTestUpdate(t, m, tea.WindowSizeMsg{Width: 100, Height: 10})
			view := ansi.Strip(m.View().Content)
			if !strings.Contains(view, "No tickers") || !strings.Contains(view, "WL: "+tc.label) || m.summary.Height() != 2 {
				t.Fatalf("empty state not rendered: %q", view)
			}
			uiTestUpdate(t, m, QuoteBatchMsg{uiTestQuote("UNKNOWN", "USD", 5, 4)})
			if len(m.snapshot.Quotes) != 0 {
				t.Fatal("unknown symbol accepted into empty portfolio")
			}
		})
	}
}

func TestModelAllViewportBindingsReserveLetterKeys(t *testing.T) {
	m := uiTestModel(t, nil, nil)
	k := m.viewport.KeyMap
	for _, binding := range []struct {
		keys []string
		want string
	}{
		{k.Up.Keys(), "up"}, {k.Down.Keys(), "down"},
		{k.Left.Keys(), "left"}, {k.Right.Keys(), "right"},
		{k.PageUp.Keys(), "pgup"}, {k.PageDown.Keys(), "pgdown"},
	} {
		if !slices.Equal(binding.keys, []string{binding.want}) {
			t.Fatalf("viewport binding %v must reserve all letter aliases", binding.keys)
		}
	}
	if k.HalfPageUp.Enabled() || k.HalfPageDown.Enabled() {
		t.Fatal("half-page letter shortcuts must be disabled")
	}
}

func TestRunRejectsInvalidContextAndNilMarketDataWithoutTakingOwnership(t *testing.T) {
	for _, tc := range []struct {
		name string
		app  setup.AppCtx
		want string
	}{
		{"backend", setup.AppCtx{}, "data backend and settings"},
		{"settings", setup.AppCtx{Db: &uiTestBackend{}}, "data backend and settings"},
		{"watchlists", uiTestApp(&uiTestBackend{watchErr: errors.New("lookup failed")}), "load watchlists"},
		{"market data", uiTestApp(&uiTestBackend{}), "UI requires market data"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := Run(context.Background(), tc.app, nil); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Run error %v, want %q", err, tc.want)
			}
			if b, ok := tc.app.Db.(*uiTestBackend); ok && b.closeCalls != 0 {
				t.Fatal("UI must not close the application's backend")
			}
		})
	}
}

func TestModelWatchlistNavigationWrapsInBothDirectionsWithoutFeedCalls(t *testing.T) {
	for _, tc := range []struct {
		name string
		key  tea.KeyPressMsg
		want []int
	}{
		{"Shift Tab", uiTestKey(tea.KeyTab, tea.ModShift), []int{1, 2, 0, 1}},
		{"Ctrl Tab", uiTestKey(tea.KeyTab, tea.ModCtrl), []int{2, 1, 0, 2}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := uiTestModel(t, []databackend.Watchlist{{Name: "A", Tickers: []string{"A"}}, {Name: "B", Tickers: []string{"B"}}, {Name: "C"}}, nil)
			feed := newSessionTestFeed(t)
			m.app.MktData = feed
			m.startPortfolio()
			for _, want := range tc.want {
				uiTestUpdate(t, m, tc.key)
				if m.selected != want {
					t.Fatalf("selected %d, want %d", m.selected, want)
				}
			}
			if calls := feed.snapshot(); len(calls.subscriptions) != 1 || len(calls.unsubscriptions) != 0 {
				t.Fatal("navigation touched the all-symbol subscription")
			}
		})
	}
	for _, lists := range [][]databackend.Watchlist{nil, {{Name: "Only"}}} {
		m := uiTestModel(t, lists, nil)
		for _, key := range []tea.KeyPressMsg{uiTestKey(tea.KeyTab), uiTestKey(tea.KeyTab, tea.ModCtrl), uiTestKey(tea.KeyTab, tea.ModShift)} {
			if cmd := uiTestUpdate(t, m, key); cmd != nil || m.selected != 0 {
				t.Fatal("zero/one-list navigation must be a no-op")
			}
		}
	}
}

func TestModelSortCycleIncludesTickerAlphaAliasAndNeverSubscribes(t *testing.T) {
	for _, start := range []string{"ticker", "alpha", "value", "change", "user", "unknown"} {
		t.Run(start, func(t *testing.T) {
			m := uiTestModel(t, []databackend.Watchlist{{Tickers: []string{"Z", "A"}}}, nil)
			m.app.Settings.Sort = start
			feed := newSessionTestFeed(t)
			m.app.MktData = feed
			m.startPortfolio()
			modes := []string{"ticker", "value", "change", "user"}
			index := slices.Index(modes, start)
			if start == "alpha" {
				index = 0
			}
			for range 5 {
				index = (index + 1) % len(modes)
				uiTestUpdate(t, m, uiTestKey(tea.KeyF2))
				if m.app.Settings.Sort != modes[index] {
					t.Fatalf("sort %q, want %q", m.app.Settings.Sort, modes[index])
				}
				if m.app.Settings.Sort == "ticker" {
					view := m.watchlist.View()
					if strings.Index(view, "A") > strings.Index(view, "Z") {
						t.Fatal("ticker must sort alphabetically, not by change")
					}
				}
			}
			if len(feed.snapshot().subscriptions) != 1 {
				t.Fatal("sorting changed subscriptions")
			}
		})
	}
}

func TestModelInitialSortAliasAndSettingsAreForwarded(t *testing.T) {
	for _, sort := range []string{"ticker", "alpha"} {
		for _, enabled := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/features=%t", sort, enabled), func(t *testing.T) {
				app := uiTestApp(&uiTestBackend{lists: []databackend.Watchlist{{Tickers: []string{"Z", "A"}}}})
				app.Settings.Sort = sort
				app.Settings.Separate, app.Settings.ShowPositions = enabled, enabled
				app.Settings.ExtraInfoExchange, app.Settings.ExtraInfoFundamentals = enabled, enabled
				m, err := NewModel(context.Background(), app)
				if err != nil {
					t.Fatal(err)
				}
				config := reflect.ValueOf(m.watchlist).Elem().FieldByName("config")
				for _, name := range []string{"Separate", "ShowPositions", "ExtraInfoExchange", "ExtraInfoFundamentals"} {
					if config.FieldByName(name).Bool() != enabled {
						t.Fatalf("settings field %s was not forwarded", name)
					}
				}
				view := m.watchlist.View()
				if m.app.Settings.Sort != sort || strings.Index(view, "A") > strings.Index(view, "Z") {
					t.Fatal("initial ticker/alpha alias did not order the renderer alphabetically")
				}
				uiTestUpdate(t, m, uiTestKey(tea.KeyF2))
				uiTestUpdate(t, m, uiTestKey(tea.KeyF3))
				if app.Settings.Sort == sort || !app.Settings.ShowSummary {
					t.Fatal("sort change must update app settings")
				}
			})
		}
	}
}

func TestModelAllLetterKeysAreReservedIncludingViewportShortcuts(t *testing.T) {
	m := uiTestModel(t, []databackend.Watchlist{{Name: "A"}, {Name: "B"}}, nil)
	uiTestUpdate(t, m, tea.WindowSizeMsg{Width: 100, Height: 12})
	m.viewport.SetContent(strings.Repeat("scrollable\n", 100))
	m.viewport.SetYOffset(20)
	follow := m.app.Settings.FollowWatchlist
	for _, letter := range "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ" {
		t.Run(string(letter), func(t *testing.T) {
			before := m.View().Content
			if cmd := uiTestUpdate(t, m, uiTestKey(letter)); cmd != nil || m.viewport.YOffset() != 20 || m.selected != 0 || m.app.Settings.FollowWatchlist != follow || m.app.Settings.Sort != "user" || m.View().Content != before {
				t.Fatalf("letter %q changed UI state, scrolled, or quit", letter)
			}
		})
	}
}

func TestModelActualViewportScrollingAndNavigationReset(t *testing.T) {
	tickers := make([]string, 40)
	for i := range tickers {
		tickers[i] = fmt.Sprintf("T%02d", i)
	}
	for _, step := range []struct {
		name string
		key  tea.KeyPressMsg
	}{
		{"down", uiTestKey(tea.KeyDown)},
		{"ctrl+n", uiTestKey('n', tea.ModCtrl)},
		{"page down", uiTestKey(tea.KeyPgDown)},
		{"end", uiTestKey(tea.KeyEnd, tea.ModCtrl)},
	} {
		t.Run(step.name, func(t *testing.T) {
			m := uiTestModel(t, []databackend.Watchlist{{Tickers: tickers}, {Tickers: slices.Clone(tickers)}}, nil)
			uiTestUpdate(t, m, tea.WindowSizeMsg{Width: 100, Height: 10})
			m.commandInput.Blur()
			before := m.viewport.View()
			uiTestUpdate(t, m, step.key)
			if m.viewport.YOffset() <= 0 || m.viewport.View() == before {
				t.Fatal("navigation did not scroll the actual rendered watchlist")
			}
			uiTestUpdate(t, m, uiTestKey(tea.KeyTab, tea.ModShift))
			if !m.viewport.AtTop() || m.viewport.View() != before {
				t.Fatal("watchlist switching must reset viewport to the top")
			}
			uiTestUpdate(t, m, uiTestKey(tea.KeyEnd, tea.ModCtrl))
			bottom := m.viewport.YOffset()
			uiTestUpdate(t, m, uiTestKey('p', tea.ModCtrl))
			if m.viewport.YOffset() >= bottom {
				t.Fatal("ctrl+p did not scroll up")
			}
			uiTestUpdate(t, m, uiTestKey(tea.KeyPgUp))
			if m.viewport.YOffset() >= bottom-1 {
				t.Fatal("page up did not scroll")
			}
			uiTestUpdate(t, m, uiTestKey(tea.KeyHome, tea.ModCtrl))
			if !m.viewport.AtTop() {
				t.Fatal("home did not reset viewport")
			}
		})
	}
}

func TestModelResizeClampsAndNativeSummaryHeaderReservation(t *testing.T) {
	for n := 0; n <= 5; n++ {
		for _, show := range []bool{false, true} {
			t.Run(fmt.Sprintf("currencies=%d/summary=%t", n, show), func(t *testing.T) {
				positions := map[string]databackend.Position{}
				tickers := make([]string, n)
				for i := range tickers {
					tickers[i] = fmt.Sprintf("T%d", i)
					positions[tickers[i]] = databackend.Position{Shares: 1, Ccy: fmt.Sprintf("C%d", i)}
				}
				m := uiTestModel(t, []databackend.Watchlist{{Tickers: tickers}}, positions)
				m.app.Settings.ShowSummary = show
				for _, size := range []tea.WindowSizeMsg{{Width: 120, Height: 30}, {Width: 80, Height: 4}, {Width: 1, Height: 1}, {Width: -5, Height: -3}, {Width: 0, Height: 30}} {
					uiTestUpdate(t, m, size)
					header := 0
					if show && size.Width > 0 {
						header = 3*n + 2
					}
					if m.width != max(0, size.Width) || m.height != max(0, size.Height) || m.viewport.Width() != m.width || m.viewport.Height() != max(0, m.height-header-2) {
						t.Fatalf("size %#v, viewport %dx%d, header %d", size, m.viewport.Width(), m.viewport.Height(), header)
					}
					view := m.View().Content
					if m.width == 0 || m.height == 0 {
						if view != "" {
							t.Fatal("zero-size terminal must render nothing")
						}
						continue
					}
					if strings.Contains(view, "Summary:") != (show && m.width >= 80 && m.height >= header+4) {
						t.Fatal("summary visibility disagrees with settings/layout")
					}
					if len(strings.Split(view, "\n")) != m.height {
						t.Fatalf("rendered height exceeds/reserves wrong terminal height: %q", view)
					}
				}
			})
		}
	}
}

func TestModelFooterIsSingleLineUTF8SafeAndPrioritizesQuitAtEveryWidth(t *testing.T) {
	m := uiTestModel(t, nil, nil)
	uiTestUpdate(t, m, tea.WindowSizeMsg{Width: 120, Height: 24})
	for width := 0; width <= 160; width++ {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			uiTestUpdate(t, m, tea.WindowSizeMsg{Width: width, Height: 24})
			footer := m.footer()
			if !utf8.ValidString(footer) || strings.ContainsAny(footer, "\r\n") || ansi.StringWidth(footer) > width {
				t.Fatalf("footer width %d rendered %d: %q", width, ansi.StringWidth(footer), footer)
			}
			if width >= ansi.StringWidth("F10/^C/^D Exit · Yahoo · 🔴 Dashboard") && !strings.HasPrefix(footer, "F10") {
				t.Fatal("quit must survive before any other help")
			}
			if width >= ansi.StringWidth("Yahoo") && !strings.Contains(ansi.Strip(footer), "Yahoo") {
				t.Fatal("market-data feed name missing from footer")
			}
			if width >= 80 {
				if strings.Contains(ansi.Strip(footer), "Syntax check") || !strings.Contains(footer, "F10/^C/^D Exit") {
					t.Fatalf("command field not right-aligned or exit help missing: %q", footer)
				}
			}
		})
	}
}

func TestFooterShowsConfiguredMarketDataFeedInAccentColor(t *testing.T) {
	m := uiTestModel(t, nil, nil)
	m.app.Cfg = &c.Config{App: c.AppCfg{MktDataFeed: c.QuoteSourceAlpaca}}
	m.app.Styles = theme.BuildStyles(theme.Default(), "")
	uiTestUpdate(t, m, tea.WindowSizeMsg{Width: 100, Height: 24})

	footer := m.footer()
	feed := m.app.Styles.Accent.Render("📈 Alpaca")
	if !strings.Contains(footer, feed) {
		t.Fatalf("footer does not render configured feed in accent color: %q", footer)
	}
}

func TestModelInitializationNarrowViewAndSanitizedWatchlistHeading(t *testing.T) {
	m := uiTestModel(t, []databackend.Watchlist{{Name: "日本💶\nA\rB\tC"}}, nil)
	if view := m.View(); !view.AltScreen || view.Content != "Initializing..." {
		t.Fatal("initialization view or alternate screen missing")
	}
	for _, width := range []int{1, 8, 20, 79, 80, 100} {
		uiTestUpdate(t, m, tea.WindowSizeMsg{Width: width, Height: 8})
		view := m.View()
		lines := strings.Split(view.Content, "\n")
		for i, line := range lines {
			if !utf8.ValidString(line) || (i < len(lines)-1 && ansi.StringWidth(line) > width) {
				t.Fatalf("unsafe/wrapping view at width %d: %q", width, line)
			}
		}
		if !view.AltScreen || !strings.HasSuffix(view.Content, m.footer()) || (width < 80 && width >= 8 && !strings.Contains(view.Content, "Resize:")) {
			t.Fatal("narrow view lost resize notice, footer, or alternate screen")
		}
		if width >= 80 && !strings.Contains(view.Content, "WL: 日本💶 A B C · Sort: user") {
			t.Fatal("watchlist name controls leaked into heading layout")
		}
	}
}

func TestDisplayedAssetsProjectFilterWithoutChangingMembership(t *testing.T) {
	m := uiTestModel(t, []databackend.Watchlist{{Name: "Main", Tickers: []string{"AAPL", "MSFT"}}}, nil)
	m.app.Settings.WatchlistFilters = map[string]c.WatchlistFilter{"Main": {Enabled: true, Tickers: []string{"MSFT"}}}
	if got := m.visibleSymbols(); !reflect.DeepEqual(got, []string{"AAPL", "MSFT"}) {
		t.Fatalf("visibleSymbols = %v, want full membership", got)
	}
	assets := m.displayedAssets()
	if len(assets) != 1 || assets[0].Symbol != "MSFT" {
		t.Fatalf("displayed assets = %#v, want only MSFT", assets)
	}
	m.updateSummary()
	if !strings.Contains(ansi.Strip(m.summary.View()), "Watchlist: Main [Filtered]") {
		t.Fatal("summary does not identify active filter")
	}
	m.app.Settings.WatchlistFilters["Main"] = c.WatchlistFilter{Enabled: true, Tickers: []string{"MISSING"}}
	m.setWatchlist()
	if !strings.Contains(m.viewport.GetContent(), "No matching tickers") {
		t.Fatal("empty filter result message missing")
	}
	if !strings.Contains(m.listName(), "Main") {
		t.Fatal("watchlist name missing")
	}
}

func TestFilterPopupApplyAndEscape(t *testing.T) {
	m := uiTestModel(t, []databackend.Watchlist{{Name: "Main", Tickers: []string{"AAPL", "MSFT"}}}, nil)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 20})
	m.commandInput.SetValue("partial command")
	m.Update(tea.KeyPressMsg(tea.Key{Code: tea.KeyF4}))
	if !m.filterOpen {
		t.Fatal("F4 did not open filter")
	}
	if got := m.filterInput.ValidationStatus(); got != 0 {
		t.Fatalf("empty input validation = %v, want none", got)
	}
	m.filterInput.SetValue("AA")
	m.refreshFilterSuggestions()
	if got := m.filterInput.CurrentSuggestion(); got != "AAPL" {
		t.Fatalf("ghost recommendation = %q, want AAPL", got)
	}
	if !strings.Contains(ansi.Strip(m.filterInput.View()), "AAPL") {
		t.Fatalf("input does not render ghost recommendation: %q", m.filterInput.View())
	}
	m.filterInput.SetValue("")
	m.refreshFilterSuggestions()
	m.filterTickers = []string{"AAPL"}
	popupLines := strings.Split(ansi.Strip(m.View().Content), "\n")
	tickerLine, selectedLine, controlsLine := -1, -1, -1
	for i, line := range popupLines {
		if strings.Contains(line, "Ticker:") {
			tickerLine = i
		}
		if strings.Contains(line, "Filter active") {
			controlsLine = i
		}
	}
	for i := tickerLine + 1; i < len(popupLines); i++ {
		if strings.Contains(popupLines[i], "AAPL") {
			selectedLine = i
			break
		}
	}
	if selectedLine != tickerLine+2 || controlsLine < selectedLine+2 {
		t.Fatalf("ticker rows need blank lines above and below: %q", popupLines)
	}
	tickerStyles := theme.BuildMarketStyles(m.app.Styles, m.marketResolver, m.terminalDark, true)
	if !strings.Contains(m.View().Content, tickerStyles.TextBold("AAPL")) {
		t.Fatal("popup ticker does not use watchlist ticker styling")
	}
	if !strings.Contains(m.View().Content, m.app.Styles.Accent.Bold(true).Render("Ticker:")) {
		t.Fatal("focused field caption does not use accent theme style")
	}
	m.filterTickers = nil
	m.filterInput.SetValue("ZZZ")
	if got := m.filterInput.ValidationStatus(); got != textinput.StatusInvalid {
		t.Fatalf("unknown ticker validation = %v", got)
	}
	m.Update(uiTestKey(tea.KeyTab))
	if m.filterFocus != 1 {
		t.Fatalf("Tab focus = %d, want checkbox", m.filterFocus)
	}
	m.Update(uiTestKey(tea.KeyTab))
	if m.filterFocus != 2 || !strings.Contains(ansi.Strip(m.View().Content), "Clear all") {
		t.Fatal("second Tab did not focus Clear all")
	}
	m.Update(uiTestKey(tea.KeyTab))
	if m.filterFocus != 3 {
		t.Fatalf("third Tab focus = %d, want Apply", m.filterFocus)
	}
	view := m.View().Content
	popupText := strings.Join(strings.Fields(ansi.Strip(view)), " ")
	for _, help := range []string{"Enter apply", "^J/Enter add/clear", "PgUp/PgDn", "scroll", "Esc cancel"} {
		if !strings.Contains(popupText, help) {
			t.Fatalf("popup shortcut help missing %q: %q", help, popupText)
		}
	}
	var popupWidth int
	for _, line := range strings.Split(ansi.Strip(view), "\n") {
		if strings.Contains(line, "╭") {
			popupWidth = ansi.StringWidth(strings.TrimSpace(line))
			break
		}
	}
	helpWidth := 0
	for _, line := range strings.Split(ansi.Strip(view), "\n") {
		if strings.Contains(line, "Enter apply") || strings.Contains(line, "scroll ·") {
			helpWidth = max(helpWidth, ansi.StringWidth(strings.TrimSpace(line)))
		}
	}
	if popupWidth < helpWidth+6 {
		t.Fatalf("popup width %d does not fit widest help row %d plus padding", popupWidth, helpWidth)
	}
	if !strings.Contains(ansi.Strip(view), " Apply ") {
		t.Fatalf("focused Apply button has no visible state: %q", view)
	}
	line := ""
	for _, candidate := range strings.Split(ansi.Strip(view), "\n") {
		if strings.Contains(candidate, "Ticker:") {
			line = candidate
			break
		}
	}
	if line == "" || strings.Index(line, "Ticker:") < 20 {
		t.Fatalf("popup is not centered: %q", view)
	}
	m.filterTickers = []string{"AAPL"}
	m.filterEnabled = true
	m.filterFocus = 2
	m.Update(uiTestKey(tea.KeyEnter, tea.ModCtrl))
	if !m.filterOpen || m.filterEnabled || len(m.filterTickers) != 0 {
		t.Fatal("Clear all did not clear the active draft")
	}
	m.filterFocus = 0
	m.filterInput.SetValue("MSFT")
	m.Update(uiTestKey('j', tea.ModCtrl))
	if !reflect.DeepEqual(m.filterTickers, []string{"MSFT"}) {
		t.Fatalf("Ctrl+J did not add ticker: %v", m.filterTickers)
	}
	m.filterTickers = nil
	m.filterInput.SetValue("OUT")
	m.Update(uiTestKey(tea.KeyEnter, tea.ModCtrl))
	if m.filterError == "" || len(m.filterTickers) != 0 {
		t.Fatal("invalid ticker changed filter selection")
	}
	m.Update(uiTestKey(tea.KeyEscape))
	if m.filterOpen || m.commandInput.Value() != "partial command" {
		t.Fatal("Escape did not restore command input")
	}
	m.openFilter()
	m.filterTickers = []string{"MSFT"}
	m.filterEnabled = true
	m.filterFocus = 0
	m.Update(uiTestKey(tea.KeyEnter))
	if m.filterOpen || !m.activeFilter().Enabled || !reflect.DeepEqual(m.activeFilter().Tickers, []string{"MSFT"}) {
		t.Fatal("Apply did not save filter draft")
	}
	if !strings.Contains(ansi.Strip(m.summary.View()), "Watchlist: Main [Filtered]") {
		t.Fatal("summary did not show newly enabled filter")
	}
	m.openFilter()
	m.filterEnabled = false
	m.filterFocus = 3
	m.Update(uiTestKey(tea.KeyEnter))
	if m.activeFilter().Enabled || !reflect.DeepEqual(m.activeFilter().Tickers, []string{"MSFT"}) {
		t.Fatal("turning filter off did not retain selection")
	}
	if strings.Contains(ansi.Strip(m.summary.View()), "[Filtered]") {
		t.Fatal("summary still marked disabled filter")
	}
}

func TestModelQuitKeysDuringResizeNotice(t *testing.T) {
	for _, key := range []tea.KeyPressMsg{uiTestKey(tea.KeyF10), uiTestKey('c', tea.ModCtrl)} {
		m := uiTestModel(t, nil, nil)
		uiTestUpdate(t, m, tea.WindowSizeMsg{Width: 8, Height: 1})
		cmd := uiTestUpdate(t, m, key)
		if cmd == nil {
			t.Fatal("quit key did not return quit")
		}
		if _, ok := cmd().(tea.QuitMsg); !ok {
			t.Fatal("quit command returned a different message")
		}
	}
}

func TestModelQuoteEventsLatestWinsRejectUnknownAndRetainOffscreenCache(t *testing.T) {
	m := uiTestModel(t, []databackend.Watchlist{{Name: "A", Tickers: []string{"A"}}, {Name: "B", Tickers: []string{"B"}}}, map[string]databackend.Position{
		"A": {Shares: 1, VWAP: 1, AvgCost: 2, Ccy: "USD"}, "B": {Shares: 2, VWAP: 3, AvgCost: 4, Ccy: "EUR"},
	})
	uiTestUpdate(t, m, uiTestKey(tea.KeyF3))
	uiTestUpdate(t, m, tea.WindowSizeMsg{Width: 140, Height: 20})
	uiTestUpdate(t, m, QuoteBatchMsg{uiTestQuote("A", "USD", 10, 9)})
	beforeRow, beforeSummary := m.watchlist.View(), m.summary.View()
	late := uiTestQuote("", "EUR", 21, 20)
	late.Meta.SymbolInSourceAPI = "B"
	uiTestUpdate(t, m, QuoteBatchMsg{uiTestQuote("B", "EUR", 20, 19), uiTestQuote("UNKNOWN", "USD", 99, 98), {}, late})
	if m.watchlist.View() != beforeRow || m.summary.View() == beforeSummary || len(m.snapshot.Quotes) != 2 || m.snapshot.Quotes["B"].QuotePrice.Price != 21 {
		t.Fatal("offscreen/unknown quotes modified visible rows or failed to update whole-portfolio/latest cache")
	}
	uiTestUpdate(t, m, uiTestKey(tea.KeyTab, tea.ModShift))
	if !strings.Contains(ansi.Strip(m.watchlist.View()), "21.00") {
		t.Fatal("navigation did not use the latest cached offscreen quote")
	}
	uiTestUpdate(t, m, QuoteBatchMsg{uiTestQuote("B", "EUR", 25, 24), uiTestQuote("B", "EUR", 22, 21)})
	if m.snapshot.Quotes["B"].QuotePrice.Price != 22 || !strings.Contains(ansi.Strip(m.watchlist.View()), "22.00") {
		t.Fatal("late quote batch is not applied in delivery order")
	}
}

func TestModelForwardsRowFramesAndRefreshesViewportWithoutPortfolioMutation(t *testing.T) {
	m := uiTestModel(t, []databackend.Watchlist{{Tickers: []string{"A"}}}, nil)
	uiTestUpdate(t, m, tea.WindowSizeMsg{Width: 100, Height: 10})
	uiTestUpdate(t, m, QuoteBatchMsg{uiTestQuote("A", "USD", 10, 9)})
	uiTestUpdate(t, m, QuoteBatchMsg{uiTestQuote("A", "USD", 11, 10)})
	rows := reflect.ValueOf(m.watchlist).Elem().FieldByName("rows")
	id := int(rows.Index(0).Elem().FieldByName("id").Int())
	quote, summary := m.snapshot.Quotes["A"], m.summary.View()
	generation := rows.Index(0).Elem().FieldByName("flashGeneration").Uint()
	if rows.Index(0).Elem().FieldByName("priceChangeDirection").Int() != 1 {
		t.Fatal("price update must start an upward flash")
	}
	if cmd := uiTestUpdate(t, m, row.FrameMsg{ID: id, Generation: generation}); cmd != nil || rows.Index(0).Elem().FieldByName("priceChangeDirection").Int() != 0 {
		t.Fatal("row flash expiry was not forwarded")
	}
	if m.viewport.GetContent() != strings.TrimSuffix(m.watchlist.View(), "\n") || m.snapshot.Quotes["A"] != quote || m.summary.View() != summary {
		t.Fatal("expiry did not refresh the renderer or mutated portfolio data")
	}
	if cmd := uiTestUpdate(t, m, row.FrameMsg{ID: id + 1, Generation: generation}); cmd != nil {
		t.Fatal("unrelated timer scheduled work")
	}
}

func TestModelSubscriptionResultsAndUnrelatedMessagesDoNotMutateView(t *testing.T) {
	m := uiTestModel(t, nil, nil)
	uiTestUpdate(t, m, tea.WindowSizeMsg{Width: 100, Height: 10})
	before := m.View().Content
	for _, msg := range []tea.Msg{struct{}{}, nil, tea.KeyReleaseMsg(tea.Key{Code: tea.KeyTab})} {
		if cmd := uiTestUpdate(t, m, msg); cmd != nil || m.View().Content != before {
			t.Fatal("non-data result changed display state or started feed work")
		}
	}
}

func TestMutationWorkerRunsFilteredTXAfterCommit(t *testing.T) {
	for _, test := range []struct {
		name string
		args map[string]string
		want map[string]string
	}{
		{"ATX", map[string]string{"broker": "IB", "side": "BUY", "date": "20260101", "ticker": "AAPL", "price": "8", "shares": "2", "fee": "0"}, map[string]string{"broker": "IB", "ticker": "AAPL"}},
		{"TRANS", map[string]string{"broker": "IB", "broker2": "IB2", "date": "20260101", "ticker": "AAPL"}, map[string]string{"ticker": "AAPL"}},
	} {
		b := &mutationFollowupBackend{uiTestBackend: &uiTestBackend{}}
		app := uiTestApp(b.uiTestBackend)
		app.Db = b
		ctx, cancel := context.WithCancel(context.Background())
		inv := &commandInvocation{id: 1, name: test.name, args: test.args, ctx: ctx, cancel: cancel}
		msg := executeCommand(inv, ctx, false, app)().(commandResultMsg)
		if msg.err != nil {
			t.Fatalf("%s: %v", test.name, msg.err)
		}
		if !reflect.DeepEqual(b.events, []string{"write", "tx"}) || !reflect.DeepEqual(b.filters, test.want) {
			t.Fatalf("%s follow-up events=%v filters=%v, want write then TX %v", test.name, b.events, b.filters, test.want)
		}
		if msg.tableName != "TX" || msg.table == nil {
			t.Fatalf("%s follow-up table = %q, %v", test.name, msg.tableName, msg.table)
		}
		m, err := NewModel(ctx, app)
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		m.commandInvocation = inv
		uiTestUpdate(t, m, tea.WindowSizeMsg{Width: 100, Height: 12})
		uiTestUpdate(t, m, msg)
		if !m.result.Active() || m.alert.HasActiveAlert() || !strings.Contains(m.result.View(), "TX") {
			cancel()
			t.Fatalf("%s did not present the follow-up TX table", test.name)
		}
		uiTestUpdate(t, m, QuoteBatchMsg{})
		if m.alert.HasActiveAlert() || !m.result.Active() || !reflect.DeepEqual(b.events, []string{"write", "tx"}) {
			cancel()
			t.Fatalf("%s quote event changed committed table/work: active=%t events=%v", test.name, m.result.Active(), b.events)
		}
		cancel()
	}
}

func TestMutationWorkerRefreshesOpenAndClosedPositionWhenFollowupReadFails(t *testing.T) {
	b := &mutationFollowupBackend{uiTestBackend: &uiTestBackend{positions: map[string]databackend.Position{}}, txErr: errors.New("read failed")}
	app := uiTestApp(b.uiTestBackend)
	app.Db = b
	ctx := t.Context()
	m, err := NewModel(ctx, app)
	if err != nil {
		t.Fatal(err)
	}
	feed := newSessionTestFeed(t)
	t.Cleanup(m.portfolio.Close)
	m.app.MktData = feed
	m.startPortfolio()
	for i, side := range []string{"BUY", "SELL"} {
		inv := &commandInvocation{id: 2, name: "ATX", args: map[string]string{"broker": "IB", "side": side, "date": "20260101", "ticker": "AAPL", "price": "8", "shares": "2", "fee": "0"}, ctx: ctx, portfolio: m.portfolio}
		msg := executeCommand(inv, ctx, false, app)().(commandResultMsg)
		if msg.err != nil || msg.table != nil || !strings.Contains(msg.content, "ATX added") || !strings.Contains(msg.content, "TX read warning:") || !strings.Contains(msg.content, "read failed") {
			t.Fatalf("follow-up failure hid committed write: %+v", msg)
		}
		m.Update(portfolioChangedMsg{})
		want := 1 - i
		if len(m.visibleSymbols()) != want || len(m.snapshot.Positions) != want || len(feed.snapshot().subscriptions) != 1 {
			t.Fatalf("%s positions = %v, visible %v, subscriptions %v", side, m.snapshot.Positions, m.visibleSymbols(), feed.snapshot().subscriptions)
		}
		if b.watchCalls != i+2 {
			t.Fatalf("%s refresh called %d times", side, b.watchCalls-1)
		}
	}
	if !reflect.DeepEqual(b.events, []string{"write", "tx", "write", "tx"}) {
		t.Fatalf("follow-up failure events = %v", b.events)
	}
}

func TestApplySnapshotUsesListsRevisionAndSkipsIdenticalQuoteValues(t *testing.T) {
	m := uiTestModel(t, []databackend.Watchlist{{Name: "Main", Tickers: []string{"AAPL"}}}, nil)
	uiTestUpdate(t, m, tea.WindowSizeMsg{Width: 100, Height: 12})
	q1 := c.NewQuoteUpdate(c.AssetQuote{
		Symbol: "AAPL", Name: "Apple", Class: c.AssetClassStock,
		Currency:    c.Currency{FromCurrencyCode: "USD"},
		QuotePrice:  c.QuotePrice{Price: 100, PricePrevClose: 99, Change: 1},
		Fundamental: &c.Fundamental{Sector: "Tech", FiftyTwoWeekHigh: 120},
	}, 0, 1)
	uiTestUpdate(t, m, QuoteBatchMsg{q1})

	// Open filter popup; a quote-only update (same ListsRevision) must not close it.
	m.openFilter()
	m.viewport.SetContent("SENTINEL")
	// Fresh *Fundamental pointer with identical field values must not trigger refreshContent.
	q2 := c.NewQuoteUpdate(c.AssetQuote{
		Symbol: "AAPL", Name: "Apple", Class: c.AssetClassStock,
		Currency:    c.Currency{FromCurrencyCode: "USD"},
		QuotePrice:  c.QuotePrice{Price: 100, PricePrevClose: 99, Change: 1},
		Fundamental: &c.Fundamental{Sector: "Tech", FiftyTwoWeekHigh: 120},
	}, 0, 2)
	uiTestUpdate(t, m, QuoteBatchMsg{q2})
	if !m.filterOpen {
		t.Fatal("quote-only update closed open filter popup")
	}
	if got := m.viewport.GetContent(); got != "SENTINEL" {
		t.Fatalf("identical quote with new Fundamental pointer triggered refreshContent: %q", got)
	}

	// Mutating Lists without bumping ListsRevision must not trigger membership reset.
	sameRev := m.snapshot
	sameRev.Lists = []databackend.Watchlist{{Name: "Renamed", Tickers: []string{"AAPL"}}}
	m.applySnapshot(sameRev)
	if !m.filterOpen || m.app.Settings.SelectedWatchlist != "Main" {
		t.Fatal("applySnapshot invalidated membership without ListsRevision change")
	}

	// Bumping ListsRevision closes filter and updates selection.
	nextRev := sameRev
	nextRev.ListsRevision++
	m.applySnapshot(nextRev)
	if m.filterOpen || m.app.Settings.SelectedWatchlist != "Renamed" {
		t.Fatalf("ListsRevision bump did not reset membership: filterOpen=%v selected=%q", m.filterOpen, m.app.Settings.SelectedWatchlist)
	}
}

func TestWatchCommandCancelsActiveRefreshOnMarketDataInvocation(t *testing.T) {
	m := uiTestModel(t, []databackend.Watchlist{{Name: "Main", Tickers: []string{"AAPL"}}, {Name: "Alt", Tickers: []string{"MSFT"}}}, nil)
	uiTestUpdate(t, m, tea.WindowSizeMsg{Width: 100, Height: 12})

	ctx, cancel := context.WithCancel(m.ctx)
	inv := &commandInvocation{
		id: 7, line: "OPT", name: "OPT",
		ctx: ctx, cancel: cancel,
		updates:      make(chan struct{}, 1),
		requirements: registry.TUIRequirements{RefreshOnMarketData: true},
	}
	runCtx := inv.nextRunContext()
	m.commandInvocation = inv
	m.commandWorkerID = inv.id
	m.result, _ = m.result.Update(cmdview.SetResultMsg{Header: "OPT", Content: "option view"})

	m.commandInput.SetValue("WATCH Alt")
	uiTestUpdate(t, m, uiTestKey(tea.KeyEnter))

	if m.selected != 1 || m.result.Active() {
		t.Fatalf("WATCH Alt did not switch watchlist and clear result: selected=%d active=%v", m.selected, m.result.Active())
	}
	if m.commandInvocation != nil || m.commandRunning || m.commandWorkerID != 0 {
		t.Fatalf("WATCH Alt did not reset invocation state: inv=%v running=%v workerID=%d", m.commandInvocation, m.commandRunning, m.commandWorkerID)
	}
	if ctx.Err() == nil || runCtx.Err() == nil {
		t.Fatal("WATCH Alt did not cancel invocation and active run contexts")
	}

	// Stale market update and late command result must not re-open the dismissed view.
	uiTestUpdate(t, m, marketUpdateMsg{id: inv.id})
	uiTestUpdate(t, m, commandResultMsg{id: inv.id, name: "OPT", content: "stale", refresh: true})
	if m.result.Active() || m.commandInvocation != nil {
		t.Fatal("stale refresh event re-opened dismissed command view")
	}
}

func TestMarketUpdateCancelsPreviousRefreshRunContext(t *testing.T) {
	m := uiTestModel(t, nil, nil)
	ctx, cancel := context.WithCancel(m.ctx)
	defer cancel()
	inv := &commandInvocation{
		id: 9, line: "OPT", name: "OPT",
		ctx: ctx, cancel: cancel,
		updates:      make(chan struct{}, 1),
		requirements: registry.TUIRequirements{RefreshOnMarketData: true},
	}
	firstRunCtx := inv.nextRunContext()
	m.commandInvocation = inv

	cmd := uiTestUpdate(t, m, marketUpdateMsg{id: inv.id})
	if cmd == nil {
		t.Fatal("marketUpdateMsg did not start refresh command")
	}
	if firstRunCtx.Err() == nil {
		t.Fatal("marketUpdateMsg did not cancel previous run context")
	}
	if ctx.Err() != nil {
		t.Fatal("marketUpdateMsg canceled parent invocation context")
	}
	if !inv.refreshing {
		t.Fatal("marketUpdateMsg did not mark invocation refreshing")
	}
	// Duplicate rapid update while refreshing is ignored.
	if dup := uiTestUpdate(t, m, marketUpdateMsg{id: inv.id}); dup != nil {
		t.Fatal("rapid duplicate marketUpdateMsg started overlapping refresh")
	}
}

func TestCommandRegionWidthKeepsPromptWithinRegionAfterResize(t *testing.T) {
	m := uiTestModel(t, nil, nil)
	for _, width := range []int{80, 100, 110, 120} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			uiTestUpdate(t, m, tea.WindowSizeMsg{Width: width, Height: 12})
			// First footer call activates the emoji prompt; a subsequent resize must
			// keep the input width derived from the active prompt width.
			_ = m.footer()
			uiTestUpdate(t, m, tea.WindowSizeMsg{Width: width, Height: 14})
			if got, want := ansi.StringWidth(m.commandInput.View()), m.commandRegionWidth(); got > want {
				t.Fatalf("command input width = %d, want <= region %d", got, want)
			}
			footer := m.footer()
			if got := ansi.StringWidth(footer); got > width {
				t.Fatalf("footer width after resize = %d, want <= %d: %q", got, width, footer)
			}
		})
	}
}

func TestFrameMsgSkipsRefreshForMissingAndStaleRowFrames(t *testing.T) {
	m := uiTestModel(t, []databackend.Watchlist{{Name: "Main", Tickers: []string{"AAPL"}}}, nil)
	uiTestUpdate(t, m, tea.WindowSizeMsg{Width: 100, Height: 12})
	uiTestUpdate(t, m, QuoteBatchMsg{c.NewQuoteUpdate(c.AssetQuote{
		Symbol: "AAPL", Class: c.AssetClassStock, Currency: c.Currency{FromCurrencyCode: "USD"},
		QuotePrice: c.QuotePrice{Price: 100},
	}, 0, 1)})
	// Advance flash generation from 1 to 2.
	frame1Cmd := uiTestUpdate(t, m, QuoteBatchMsg{c.NewQuoteUpdate(c.AssetQuote{
		Symbol: "AAPL", Class: c.AssetClassStock, Currency: c.Currency{FromCurrencyCode: "USD"},
		QuotePrice: c.QuotePrice{Price: 101},
	}, 0, 2)})
	if frame1Cmd == nil {
		t.Fatal("first price change did not schedule flash frame")
	}
	frame2Cmd := uiTestUpdate(t, m, QuoteBatchMsg{c.NewQuoteUpdate(c.AssetQuote{
		Symbol: "AAPL", Class: c.AssetClassStock, Currency: c.Currency{FromCurrencyCode: "USD"},
		QuotePrice: c.QuotePrice{Price: 102},
	}, 0, 3)})
	if frame2Cmd == nil {
		t.Fatal("second price change did not schedule flash frame")
	}
	var idA int
	for candidate := 1; candidate < 100000; candidate++ {
		if m.watchlist.HasRow(candidate) {
			idA = candidate
			break
		}
	}
	if idA == 0 {
		t.Fatal("could not locate row ID for AAPL")
	}

	// Initial row starts at generation 0; first quote (unavailable->100) bumps to 1,
	// 100->101 bumps to 2, and 101->102 bumps to 3.
	m.viewport.SetContent("SENTINEL")
	// Unknown row ID must skip refreshContent.
	uiTestUpdate(t, m, row.FrameMsg{ID: idA + 999, Generation: 3})
	if got := m.viewport.GetContent(); got != "SENTINEL" {
		t.Fatalf("missing row FrameMsg refreshed viewport: %q", got)
	}
	// Superseded generation on existing active row must skip refreshContent.
	uiTestUpdate(t, m, row.FrameMsg{ID: idA, Generation: 2})
	if got := m.viewport.GetContent(); got != "SENTINEL" {
		t.Fatalf("stale row FrameMsg refreshed viewport: %q", got)
	}
	// Current generation on existing active row must refresh viewport.
	uiTestUpdate(t, m, row.FrameMsg{ID: idA, Generation: 3})
	if got := m.viewport.GetContent(); got == "SENTINEL" {
		t.Fatal("active row FrameMsg did not refresh viewport")
	}
	// Already-expired generation must skip refreshContent.
	m.viewport.SetContent("SENTINEL")
	uiTestUpdate(t, m, row.FrameMsg{ID: idA, Generation: 3})
	if got := m.viewport.GetContent(); got != "SENTINEL" {
		t.Fatalf("expired row FrameMsg refreshed viewport: %q", got)
	}
}

func TestMarketUpdateCallbackSkipsCanceledRunContext(t *testing.T) {
	m := uiTestModel(t, nil, nil)
	ctx, cancel := context.WithCancel(m.ctx)
	defer cancel()
	inv := &commandInvocation{
		id: 11, line: "OPT", name: "OPT",
		ctx: ctx, cancel: cancel,
		updates:      make(chan struct{}, 1),
		requirements: registry.TUIRequirements{RefreshOnMarketData: true},
	}
	firstRunCtx := inv.nextRunContext()
	onUpdate := marketUpdateCallback(inv, firstRunCtx)

	onUpdate()
	if len(inv.updates) != 1 {
		t.Fatalf("active run callback queued %d updates, want 1", len(inv.updates))
	}
	// Drain queued token, cancel runCtx via marketUpdateMsg, then verify callback is a no-op.
	m.commandInvocation = inv
	_ = uiTestUpdate(t, m, marketUpdateMsg{id: inv.id})
	if len(inv.updates) != 0 {
		t.Fatalf("marketUpdateMsg did not drain buffered stale token: %d left", len(inv.updates))
	}
	if firstRunCtx.Err() == nil {
		t.Fatal("marketUpdateMsg did not cancel prior runCtx")
	}
	onUpdate()
	if len(inv.updates) != 0 {
		t.Fatalf("canceled run callback queued %d updates, want 0", len(inv.updates))
	}
}

func TestApplySnapshotResizesViewportWhenOffscreenSummaryGrows(t *testing.T) {
	m := uiTestModel(t, []databackend.Watchlist{
		{Name: "Main", Tickers: []string{"AAPL"}},
		{Name: "Alt", Tickers: []string{"MSFT", "SAP", "7203.T"}},
	}, nil)
	m.app.Settings.FollowWatchlist = false
	m.app.Settings.ShowSummary = true
	uiTestUpdate(t, m, tea.WindowSizeMsg{Width: 100, Height: 24})
	initialSummaryHeight := m.summary.Height()
	initialViewportHeight := m.viewport.Height()

	// Update only offscreen symbols with distinct currencies so summary grows while visibleSymbols stays ["AAPL"].
	next := m.snapshot
	next.Symbols = slices.Clone(m.snapshot.Symbols)
	next.Positions = maps.Clone(m.snapshot.Positions)
	if next.Positions == nil {
		next.Positions = make(map[string]databackend.Position)
	}
	next.Quotes = maps.Clone(m.snapshot.Quotes)
	if next.Quotes == nil {
		next.Quotes = make(map[string]c.AssetQuote)
	}
	for _, item := range []struct {
		sym, cur string
		price    float64
	}{
		{"MSFT", "EUR", 300},
		{"SAP", "GBP", 150},
		{"7203.T", "JPY", 2500},
		{"RY.TO", "CAD", 140},
		{"NESN.SW", "CHF", 100},
	} {
		if !slices.Contains(next.Symbols, item.sym) {
			next.Symbols = append(next.Symbols, item.sym)
		}
		next.Positions[item.sym] = databackend.Position{Sym: item.sym, Shares: 10, VWAP: item.price, AvgCost: item.price, Ccy: item.cur}
		next.Quotes[item.sym] = c.AssetQuote{
			Symbol:     item.sym,
			Class:      c.AssetClassStock,
			Currency:   c.Currency{FromCurrencyCode: item.cur, ToCurrencyCode: "USD", Rate: 1},
			QuotePrice: c.QuotePrice{Price: item.price},
		}
	}
	m.applySnapshot(next)

	if m.summary.Height() <= initialSummaryHeight {
		t.Fatalf("offscreen currencies did not grow summary height: before=%d after=%d", initialSummaryHeight, m.summary.Height())
	}
	wantViewport := m.height - m.summary.Height() - 2
	if m.viewport.Height() != wantViewport || m.viewport.Height() >= initialViewportHeight {
		t.Fatalf("viewport height = %d (before %d), want %d (height=%d summary=%d)", m.viewport.Height(), initialViewportHeight, wantViewport, m.height, m.summary.Height())
	}
}

func TestAssetQuotesEqualTreatsNaNAsEqual(t *testing.T) {
	q1 := c.AssetQuote{
		Symbol:      "AAPL",
		Name:        "Apple",
		QuotePrice:  c.QuotePrice{Price: 100, Change: math.NaN()},
		Fundamental: &c.Fundamental{Sector: "Tech", FiftyTwoWeekHigh: math.NaN()},
	}
	q2 := c.AssetQuote{
		Symbol:      "AAPL",
		Name:        "Apple",
		QuotePrice:  c.QuotePrice{Price: 100, Change: math.NaN()},
		Fundamental: &c.Fundamental{Sector: "Tech", FiftyTwoWeekHigh: math.NaN()},
	}
	if !assetQuotesEqual(q1, q2) {
		t.Fatal("identical quotes with NaN fields reported unequal")
	}
	q3 := q2
	q3.QuotePrice.Change = 1.0
	if assetQuotesEqual(q1, q3) {
		t.Fatal("NaN vs numeric Change reported equal")
	}
	q4 := q2
	q4.Fundamental = nil
	if assetQuotesEqual(q1, q4) {
		t.Fatal("non-nil vs nil Fundamental reported equal")
	}
	q5 := q2
	q5.Name = "Apple Inc."
	if assetQuotesEqual(q1, q5) {
		t.Fatal("different Name reported equal")
	}
}

type mktxFakeInteractive struct {
	keys    []string
	nonKeys []string
	view    string
}

var currentInteractive *mktxFakeInteractive

type mktxProbeMsg struct{}

func (f *mktxFakeInteractive) Init() tea.Cmd { return nil }

func (f *mktxFakeInteractive) Update(msg tea.Msg) (registry.InteractiveModel, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		f.keys = append(f.keys, msg.Keystroke())
		switch msg.Keystroke() {
		case "esc":
			return f, func() tea.Msg { return registry.InteractiveCloseMsg{} }
		case "home":
			return f, func() tea.Msg { return registry.InteractiveCloseMsg{} }
		}
	case tea.WindowSizeMsg:
	default:
		f.nonKeys = append(f.nonKeys, fmt.Sprintf("%T", msg))
	}
	return f, nil
}

func (f *mktxFakeInteractive) View() string { return f.view }

func (f *mktxFakeInteractive) SetSize(width, height int) {}

func TestInteractiveCommandFocusRoutingAndClose(t *testing.T) {
	m := uiTestModel(t, []databackend.Watchlist{{Name: "main", Tickers: []string{"AAPL"}}},
		map[string]databackend.Position{"AAPL": {Sym: "AAPL", Shares: 10}})
	uiTestUpdate(t, m, tea.WindowSizeMsg{Width: 100, Height: 20})

	fake := &mktxFakeInteractive{view: "MARK BODY"}
	currentInteractive = fake
	uiTestUpdate(t, m, commandResultMsg{name: "MKTX", interactive: fake})

	// command input must be blurred while interactive, and the body rendered.
	if m.commandInput.Focused() {
		t.Fatal("command input still focused during interactive mode")
	}
	if !m.result.Interactive() || !strings.Contains(ansi.Strip(m.result.View()), "MARK BODY") {
		t.Fatalf("interactive body missing: %q", m.result.View())
	}

	// keys reach the interactive model, not the command input or watchlist.
	uiTestUpdate(t, m, tea.KeyPressMsg{Code: tea.KeySpace})
	uiTestUpdate(t, m, tea.KeyPressMsg{Code: tea.KeyDown})
	if len(fake.keys) != 2 || fake.keys[0] != "space" || fake.keys[1] != "down" {
		t.Fatalf("keys not forwarded: %v", fake.keys)
	}
	if m.commandInput.Value() != "" {
		t.Fatalf("keys leaked into command input: %q", m.commandInput.Value())
	}

	// unhandled non-key messages are forwarded to the interactive model too.
	uiTestUpdate(t, m, mktxProbeMsg{})
	if len(fake.nonKeys) != 1 {
		t.Fatalf("non-key msg not forwarded to interactive model: %v", fake.nonKeys)
	}

	// Esc closes: the model emits InteractiveCloseMsg, which restores focus.
	if escCmd := uiTestUpdate(t, m, tea.KeyPressMsg{Code: tea.KeyEscape}); escCmd != nil {
		uiTestUpdate(t, m, escCmd())
	}
	if !m.commandInput.Focused() {
		t.Fatal("command input not refocused after close")
	}
	if m.result.Interactive() {
		t.Fatal("cmdview still interactive after close")
	}
}

func TestInteractiveCommandAlertAndQuitKeys(t *testing.T) {
	m := uiTestModel(t, []databackend.Watchlist{{Name: "main", Tickers: []string{"AAPL"}}},
		map[string]databackend.Position{"AAPL": {Sym: "AAPL", Shares: 10}})
	uiTestUpdate(t, m, tea.WindowSizeMsg{Width: 100, Height: 20})

	fake := &mktxFakeInteractive{view: "MARK BODY"}
	currentInteractive = fake
	uiTestUpdate(t, m, commandResultMsg{name: "MKTX", interactive: fake})

	// An active info alert must not swallow Esc while a command is interactive:
	// raise an alert via InteractiveAlertMsg, then press Esc.
	if alertCmd := uiTestUpdate(t, m, registry.InteractiveAlertMsg{IsError: false, Text: "Updated 2 trade(s)"}); alertCmd != nil {
		uiTestUpdate(t, m, alertCmd())
	}
	if !m.alert.HasActiveAlert() {
		t.Fatal("InteractiveAlertMsg did not raise an alert")
	}
	if escCmd := uiTestUpdate(t, m, tea.KeyPressMsg{Code: tea.KeyEscape}); escCmd != nil {
		uiTestUpdate(t, m, escCmd())
	}
	if !m.commandInput.Focused() || m.result.Interactive() {
		t.Fatal("alert swallowed Esc during interactive mode")
	}

	// quit keys still quit from interactive mode.
	currentInteractive = &mktxFakeInteractive{view: "BODY"}
	uiTestUpdate(t, m, commandResultMsg{name: "MKTX", interactive: currentInteractive})
	uiTestUpdate(t, m, tea.KeyPressMsg{Code: tea.KeyF10})
}

func TestEscClosesStaticCommandResult(t *testing.T) {
	m := uiTestModel(t, []databackend.Watchlist{{Name: "main", Tickers: []string{"AAPL"}}},
		map[string]databackend.Position{"AAPL": {Sym: "AAPL", Shares: 10}})
	uiTestUpdate(t, m, tea.WindowSizeMsg{Width: 100, Height: 20})

	// Static result, e.g. MKTX with zero trades: command input stays focused.
	uiTestUpdate(t, m, commandResultMsg{name: "MKTX", content: "No trades found for AAPL in the last 7 day(s)."})
	if !m.result.Active() || m.result.Interactive() || !m.commandInput.Focused() {
		t.Fatalf("static result state: active=%t interactive=%t focused=%t",
			m.result.Active(), m.result.Interactive(), m.commandInput.Focused())
	}

	// Typing then Esc keeps the result and only resets the input.
	uiTestUpdate(t, m, tea.KeyPressMsg(tea.Key{Code: 't', Text: "t"}))
	if m.commandInput.Value() == "" {
		t.Fatalf("letter did not reach input: %q", m.commandInput.Value())
	}
	uiTestUpdate(t, m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if !m.result.Active() || m.commandInput.Value() != "" {
		t.Fatalf("esc while typing: active=%t value=%q", m.result.Active(), m.commandInput.Value())
	}

	// Esc with empty input closes the result and keeps the input focused.
	uiTestUpdate(t, m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.result.Active() || m.result.Interactive() {
		t.Fatal("esc did not close static result")
	}
	if !m.commandInput.Focused() {
		t.Fatal("command input not focused after closing result")
	}
}
