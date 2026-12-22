package ui

import (
	"context"
	"errors"
	"fmt"
	"image/color"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	databackend "github.com/murphytalk/urphin/data/backend"
	c "github.com/murphytalk/urphin/internal"
	mktdata "github.com/murphytalk/urphin/internal/marketdata"
	"github.com/murphytalk/urphin/tui/commands"
	"github.com/murphytalk/urphin/tui/setup"
	"github.com/murphytalk/urphin/tui/ui/textinput"
)

func TestStartupDefersQuoteSubscriptionUntilMarketDataReady(t *testing.T) {
	feed := newSessionTestFeed(t)
	backend := &uiTestBackend{lists: []databackend.Watchlist{{Name: "home", Tickers: []string{"AAPL"}}}}
	app := uiTestApp(backend)
	app.Cfg = &c.Config{}
	m := &startupModel{ctx: context.Background(), init: func(context.Context) (setup.AppCtx, mktdata.MktData, func() error, func() error, error) {
		return app, feed, func() error { return nil }, func() error { return nil }, nil
	}}
	// The initializer is one of the batch commands; spinner ticks are irrelevant here.
	var result startupResult
	for _, cmd := range m.Init()().(tea.BatchMsg) {
		if msg, ok := cmd().(startupResult); ok {
			result = msg
		}
	}
	closed := false
	t.Cleanup(func() {
		if !closed && m.close != nil {
			_ = m.close()
		}
	})
	if result.err != nil || result.model == nil {
		t.Fatalf("startup result = %+v", result)
	}
	if result.model.portfolioReady {
		t.Fatal("startup created a session whose updates would be discarded while loading")
	}
	if result.model.app.Dashboard == nil {
		t.Fatal("startup did not attach the dashboard to the command context")
	}
	_, start := m.Update(result)
	for _, cmd := range start().(tea.BatchMsg) {
		if ready, ok := cmd().(marketDataResult); ok {
			m.Update(ready)
		}
	}
	if !m.app.portfolioReady {
		t.Fatal("ready market data has no quote session")
	}
	if m.app.app.MktData != feed {
		t.Fatal("ready market data was not attached to command context")
	}
	if got := len(feed.snapshot().subscriptions); got != 1 {
		t.Fatalf("subscriptions = %d, want 1", got)
	}
	first, err := commands.RunTUI(context.Background(), &m.app.app, "G", nil)
	if err != nil {
		t.Fatal(err)
	}
	second, err := commands.RunTUI(context.Background(), &m.app.app, "G", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(first.Content, "Portfolio dashboard started") || !strings.Contains(second.Content, "Portfolio dashboard already running") {
		t.Fatalf("G results = %q / %q", first.Content, second.Content)
	}
	if got := len(feed.snapshot().subscriptions); got != 1 {
		t.Fatalf("opening G changed subscriptions to %d", got)
	}
	firstURL := strings.TrimSpace(strings.Split(ansi.Strip(first.Content), "\n")[1])
	secondURL := strings.TrimSpace(strings.Split(ansi.Strip(second.Content), "\n")[1])
	if firstURL == "" || firstURL != secondURL {
		t.Fatalf("repeated G result changed URL: %q != %q", firstURL, secondURL)
	}
	historyPath := filepath.Join(t.TempDir(), "history.log")
	result.model.commandHistory = textinput.NewFileHistory(historyPath, nil)
	result.model.commandHistory.Add("TX AAPL")
	if err := m.close(); err != nil {
		t.Fatal(err)
	}
	closed = true
	if history, err := os.ReadFile(historyPath); err != nil || string(history) != "TX AAPL\n" {
		t.Fatalf("persisted command history = %q, err = %v", history, err)
	}
}

func TestStartupReplaysPendingTerminalState(t *testing.T) {
	feed := newSessionTestFeed(t)
	app := uiTestApp(&uiTestBackend{lists: []databackend.Watchlist{{Name: "home"}}})
	app.Cfg = &c.Config{}
	m := &startupModel{ctx: context.Background(), init: func(context.Context) (setup.AppCtx, mktdata.MktData, func() error, func() error, error) {
		return app, feed, func() error { return nil }, func() error { return nil }, nil
	}}
	var result startupResult
	for _, cmd := range m.Init()().(tea.BatchMsg) {
		if msg, ok := cmd().(startupResult); ok {
			result = msg
		}
	}
	t.Cleanup(func() {
		if m.close != nil {
			_ = m.close()
		}
	})
	if result.err != nil || result.model == nil {
		t.Fatalf("startup result = %+v", result)
	}
	// Terminal state arrives while the spinner is showing, before the app model exists.
	m.Update(tea.WindowSizeMsg{Width: 96, Height: 26})
	m.Update(tea.BackgroundColorMsg{Color: color.White})
	m.Update(result)
	if m.app.width != 96 || m.app.height != 26 {
		t.Fatalf("size = %dx%d, want 96x26", m.app.width, m.app.height)
	}
	if m.app.terminalDark {
		t.Fatal("light terminal background was not replayed after startup")
	}
	if !m.app.marketLoading {
		t.Fatal("startup did not enter market loading state")
	}
}

func TestStartupReplaySkipsZeroSize(t *testing.T) {
	feed := newSessionTestFeed(t)
	app := uiTestApp(&uiTestBackend{lists: []databackend.Watchlist{{Name: "home"}}})
	app.Cfg = &c.Config{}
	m := &startupModel{ctx: context.Background(), init: func(context.Context) (setup.AppCtx, mktdata.MktData, func() error, func() error, error) {
		return app, feed, func() error { return nil }, func() error { return nil }, nil
	}}
	var result startupResult
	for _, cmd := range m.Init()().(tea.BatchMsg) {
		if msg, ok := cmd().(startupResult); ok {
			result = msg
		}
	}
	t.Cleanup(func() {
		if m.close != nil {
			_ = m.close()
		}
	})
	if result.err != nil || result.model == nil {
		t.Fatalf("startup result = %+v", result)
	}
	// No WindowSizeMsg arrived before startupResult: replaying the zero value
	// would blank the screen, so the app model must keep waiting for a real one.
	m.Update(result)
	if m.app.width != 0 || m.app.height != 0 {
		t.Fatalf("zero-size replay set %dx%d", m.app.width, m.app.height)
	}
}

func TestInitRequestsBackgroundOnlyAfterPortfolioReady(t *testing.T) {
	app := uiTestApp(&uiTestBackend{lists: []databackend.Watchlist{{Name: "home"}}})
	app.Cfg = &c.Config{}
	model, err := NewModel(context.Background(), app)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(model.portfolio.Close)
	initCmd := model.Init()
	if initCmd == nil {
		t.Fatal("Init returned no command before portfolioReady")
	}
	if _, isBatch := initCmd().(tea.BatchMsg); isBatch {
		t.Fatal("Init requested background color before portfolioReady")
	}
	model.startPortfolio()
	cmds, ok := model.Init()().(tea.BatchMsg)
	if !ok || len(cmds) != 3 {
		t.Fatalf("Init commands = %v, want cursor, portfolio waiter and background request", cmds)
	}
	if msg := cmds[2](); msg == nil || fmt.Sprintf("%T", msg) != "tea.backgroundColorMsg" {
		t.Fatalf("third Init command returned %v, want background color request", msg)
	}
}

func TestRunSessionPersistsCommandHistory(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	feed := newSessionTestFeed(t)
	app := uiTestApp(&uiTestBackend{lists: []databackend.Watchlist{{Name: "home"}}})
	app.Cfg = &c.Config{}
	m, err := NewModel(context.Background(), app)
	if err != nil {
		t.Fatal(err)
	}
	m.app.MktData = feed
	m.startPortfolio()
	t.Cleanup(m.portfolio.Close)
	// ui.Run wires history via attachCommandHistory and tears the session down
	// through closeSession; exercise that exact shared path.
	attachCommandHistory(m)
	m.commandHistory.Add("TX AAPL")
	if err := closeSession(m, nil)(); err != nil {
		t.Fatalf("closeSession error = %v", err)
	}
	home, _ := os.UserHomeDir()
	history, err := os.ReadFile(filepath.Join(home, ".urphin", "history.log"))
	if err != nil || string(history) != "TX AAPL\n" {
		t.Fatalf("persisted command history = %q, err = %v", history, err)
	}
}

func TestHomeAndDashboardSharePortfolioWithoutSharingSelection(t *testing.T) {
	db := &uiTestBackend{
		lists:      []databackend.Watchlist{{Name: "First", Tickers: []string{"A", "WATCH"}}, {Name: "Second", Tickers: []string{"A"}}},
		candidates: []string{"A", "SHORT", "CLOSED"},
		positions:  map[string]databackend.Position{"A": {Shares: 2, Ccy: "USD"}, "SHORT": {Shares: -2, Ccy: "EUR"}},
	}
	app := uiTestApp(db)
	app.Settings.FollowWatchlist = false
	app.Cfg = &c.Config{App: c.AppCfg{FxPairs: []string{"EURUSD"}, Index: []string{"^GSPC"}, RandomMktData: true}}
	m, err := NewModel(t.Context(), app)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(db.positionCalls, []string{"A", "CLOSED", "SHORT", "WATCH"}) {
		t.Fatalf("startup reads: %v", db.positionCalls)
	}
	feed := newSessionTestFeed(t)
	provider := &sessionTestProvider{}
	feed.RegisterMktDataFeed(c.QuoteSourceYahoo, provider)
	if err := feed.Service.Start(mktdata.MktDataConfig{RandomMktData: true, FxPairs: app.Cfg.App.FxPairs, Index: app.Cfg.App.Index, TargetCurrency: "USD", CachePath: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := closeSession(m, nil)(); err != nil {
			t.Error(err)
		}
	})
	m.app.MktData = feed
	m.startPortfolio()
	provider.publish(uiTestQuote("A", "USD", 10, 9))
	provider.publish(uiTestQuote("SHORT", "EUR", 13, 12))
	provider.publish(c.NewQuoteUpdate(c.AssetQuote{Symbol: "^GSPC", QuotePrice: c.QuotePrice{Price: 5000, PricePrevClose: 4900}}, 0, 0))
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	for {
		snapshot, changed := m.portfolio.Observe()
		if snapshot.Quotes["A"].QuotePrice.Price == 10 && snapshot.Quotes["SHORT"].QuotePrice.Price == 13 && snapshot.FXRates()["EURUSD"] > 0 && snapshot.Quotes["^GSPC"].QuotePrice.Price == 5000 {
			break
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatalf("waiting for asset prices and FX: %+v", snapshot.Quotes)
		}
	}
	m.Update(portfolioChangedMsg{})
	uiTestFloat(t, "home EUR", uiTestSummary(t, m, "EUR").Value, -26)
	uiTestFloat(t, "home USD", uiTestSummary(t, m, "USD").Value, 20)

	url, _, err := m.app.Dashboard.Start(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	get := func(scope string) string {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, "GET", url+"/?scope="+scope, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("HX-Request", "true")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s: %d %v", scope, resp.StatusCode, err)
		}
		return string(body)
	}
	all := get("__all")
	if !strings.Contains(all, "-26.00") || !strings.Contains(all, "20.00") || !strings.Contains(all, fmt.Sprintf("%.2f", uiTestSummary(t, m, "EUR").BaseValue)) {
		t.Fatal("whole portfolio values differ between home and dashboard")
	}
	second := get("list%3ASecond")
	if !strings.Contains(second, ">A</strong>") || strings.Contains(second, ">SHORT</strong>") || m.listName() != "First" || db.watchCalls != 1 {
		t.Fatal("browser scope affected home selection, queried the backend, or included the unlisted position")
	}
	db.lists = []databackend.Watchlist{{Name: "Second", Tickers: []string{"A"}}, {Name: "First", Tickers: []string{"WATCH", "SHORT"}}}
	if err := m.portfolio.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	m.Update(portfolioChangedMsg{})
	if m.listName() != "First" || !slices.Equal(m.visibleSymbols(), []string{"WATCH", "SHORT"}) || len(feed.snapshot().subscriptions) != 1 {
		t.Fatal("membership refresh lost the home selection or created an extra subscription")
	}
}

// TestRunWiresCommandHistoryPersistence drives ui.Run end to end (through the
// runProgram seam) and fails when Run stops attaching command history: the
// stub-added entry only reaches disk because Run wired the FileHistory and
// closeSession persisted it.
func TestRunWiresCommandHistoryPersistence(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	feed := newSessionTestFeed(t)
	app := uiTestApp(&uiTestBackend{lists: []databackend.Watchlist{{Name: "home"}}})
	app.Cfg = &c.Config{}
	original := runProgram
	runProgram = func(m *Model, ctx context.Context) error {
		m.commandHistory.Add("TX TSLA")
		return nil
	}
	t.Cleanup(func() { runProgram = original })
	if err := Run(context.Background(), app, feed); err != nil {
		t.Fatalf("Run error = %v", err)
	}
	home, _ := os.UserHomeDir()
	history, err := os.ReadFile(filepath.Join(home, ".urphin", "history.log"))
	if err != nil || string(history) != "TX TSLA\n" {
		t.Fatalf("persisted history = %q, err = %v; want Run-wired persistence", history, err)
	}
}

// TestRunWithStartupPropagatesValidationErrorsWithoutClosingBackend drives the
// second session entry point end to end: validation errors surface from
// RunWithStartup, and the application-owned backend is never closed by the UI
// (only the initializer's own cleanup runs). Run's equivalent table lives in
// home_screen_test.go; together they cover both session entry points.
func TestRunWithStartupPropagatesValidationErrorsWithoutClosingBackend(t *testing.T) {
	sentinel := errors.New("watchlist read failed")
	for _, tc := range []struct {
		name string
		app  setup.AppCtx
		want string
		wrap bool
	}{
		{"missing backend", setup.AppCtx{Settings: &c.Settings{}}, "data backend and settings", false},
		{"missing settings", setup.AppCtx{Db: &uiTestBackend{}}, "data backend and settings", false},
		{"backend failure", setup.AppCtx{Db: &uiTestBackend{watchErr: sentinel}, Settings: &c.Settings{}}, "load watchlists", true},
		{"missing feed", uiTestApp(&uiTestBackend{}), "UI requires market data", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			backend, _ := tc.app.Db.(*uiTestBackend)
			closeCalls := 0
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			original := runStartupProgram
			// In-test event loop: run the initializer, deliver its result to the
			// model, and quit — the same messages a terminal program receives.
			runStartupProgram = func(m *startupModel, ctx context.Context) error {
				var result startupResult
				for _, cmd := range m.Init()().(tea.BatchMsg) {
					if msg, ok := cmd().(startupResult); ok {
						result = msg
					}
				}
				updated, cmd := m.Update(result)
				if updated != m || cmd != nil {
					t.Fatalf("Update(startupResult error) = (%T, %v), want same model and nil cmd", updated, cmd)
				}
				return nil
			}
			t.Cleanup(func() { runStartupProgram = original })
			err := RunWithStartup(ctx, func(context.Context) (setup.AppCtx, mktdata.MktData, func() error, func() error, error) {
				return tc.app, nil, nil, func() error { closeCalls++; return nil }, nil
			})
			if err == nil || !strings.Contains(err.Error(), tc.want) || (tc.wrap && !errors.Is(err, sentinel)) {
				t.Fatalf("RunWithStartup error %v, want %q (wrapped=%t)", err, tc.want, tc.wrap)
			}
			if backend != nil && backend.closeCalls != 0 {
				t.Fatal("RunWithStartup closed the application-owned backend on failure")
			}
			if closeCalls != 1 {
				t.Fatalf("initializer close calls = %d, want exactly one cleanup invocation", closeCalls)
			}
		})
	}
}
