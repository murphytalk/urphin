package ui

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/evertras/bubble-table/table"
	databackend "github.com/murphytalk/urphin/data/backend"
	c "github.com/murphytalk/urphin/internal"
	mktdata "github.com/murphytalk/urphin/internal/marketdata"
	"github.com/murphytalk/urphin/internal/summary"
	"github.com/murphytalk/urphin/internal/theme"
	"github.com/murphytalk/urphin/internal/watchlist"
	"github.com/murphytalk/urphin/internal/watchlist/row"
	"github.com/murphytalk/urphin/shared/marketmove"
	"github.com/murphytalk/urphin/shared/portfolio"
	"github.com/murphytalk/urphin/tui/commands"
	"github.com/murphytalk/urphin/tui/commands/registry"
	"github.com/murphytalk/urphin/tui/dashboard"
	"github.com/murphytalk/urphin/tui/setup"
	"github.com/murphytalk/urphin/tui/ui/cmdview"
	"github.com/murphytalk/urphin/tui/ui/runeutil"
	"github.com/murphytalk/urphin/tui/ui/textinput"
	"go.dalton.dog/bubbleup/v2"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

// Model owns terminal display state and reads session portfolio snapshots.
type Model struct {
	ctx                    context.Context
	app                    setup.AppCtx
	snapshot               portfolio.Snapshot
	portfolio              *portfolio.Service
	changed                <-chan struct{}
	portfolioReady         bool
	marketResolver         marketmove.Resolver
	terminalDark           bool
	selected               int
	width, height          int
	ready                  bool
	viewport               viewport.Model
	watchlist              *watchlist.Model
	summary                *summary.Model
	commandInput           textinput.Model
	filterInput            textinput.Model
	filterOpen             bool
	filterEnabled          bool
	filterTickers          []string
	filterFocus            int
	filterError            string
	filterOffset           int
	jumpInput              textinput.Model
	jumpOpen               bool
	jumpFocus              int
	jumpError              string
	jumpOffset             int
	commandErr             error
	commandHint            string
	commandHistory         textinput.TextHistory
	commandHistoryPrefix   string
	commandHistoryBrowsing bool
	result                 *cmdview.Model
	commandRunning         bool
	commandInvocation      *commandInvocation
	nextCommandID          uint64
	commandWorkerID        uint64
	marketLoading          bool
	marketSpinner          spinner.Model
	marketError            error
	alert                  bubbleup.AlertModel
}

type commandInvocation struct {
	id           uint64
	line, name   string
	args         map[string]string
	ctx          context.Context
	cancel       context.CancelFunc
	runCancel    context.CancelFunc
	updates      chan struct{}
	requirements registry.TUIRequirements
	refreshing   bool
	portfolio    *portfolio.Service
}

func (inv *commandInvocation) nextRunContext() context.Context {
	if inv.runCancel != nil {
		inv.runCancel()
	}
	runCtx, runCancel := context.WithCancel(inv.ctx)
	inv.runCancel = runCancel
	return runCtx
}

type portfolioChangedMsg struct{}

type commandResultMsg struct {
	id          uint64
	line        string
	name        string
	content     string
	tableName   string
	table       *table.Model
	err         error
	refresh     bool
	interactive registry.InteractiveModel
}

type marketUpdateMsg struct{ id uint64 }

// NewModel loads each unique position once, independently of the visible watchlist.
func NewModel(ctx context.Context, app setup.AppCtx) (*Model, error) {
	if app.Db == nil || app.Settings == nil {
		return nil, errors.New("UI requires a data backend and settings")
	}
	var fxPairConfigs []string
	var indexConfigs []string
	marketConfig := marketmove.Config{}
	if app.Cfg != nil {
		fxPairConfigs = app.Cfg.App.FxPairs
		indexConfigs = app.Cfg.App.Index
		marketConfig = marketmove.Config{
			ValueCapPercent: app.Cfg.App.MarketMoveValueCapPercent,
			DailyCapPercent: app.Cfg.App.MarketMoveDailyCapPercent,
			Curve:           app.Cfg.App.MarketMoveCurve,
		}
	}
	marketResolver, err := marketmove.New(marketConfig)
	if err != nil {
		return nil, err
	}
	service, err := portfolio.New(ctx, app.Db, fxPairConfigs, indexConfigs)
	if err != nil {
		return nil, err
	}
	snapshot, changed := service.Observe()
	app.Watchlists = snapshot.Lists
	lists := snapshot.Lists
	if app.Dashboard == nil {
		app.Dashboard, err = dashboard.New(ctx, service, app.Settings.BaseCurrency, marketResolver)
		if err != nil {
			return nil, err
		}
	}
	selected := 0
	for i, list := range lists {
		if list.Name == app.Settings.SelectedWatchlist {
			selected = i
			break
		}
	}
	app.Settings.SelectedWatchlist = ""
	if len(lists) > 0 {
		app.Settings.SelectedWatchlist = lists[selected].Name
	}
	marketStyles := theme.BuildMarketStyles(app.Styles, marketResolver, true, false)
	m := &Model{
		ctx: ctx, app: app, snapshot: snapshot, portfolio: service, changed: changed, selected: selected,
		alert:    bubbleup.NewAlertModel(56, false, 6*time.Second).WithUnicodePrefix().WithAllowEscToClose().WithPosition(bubbleup.BottomRightPosition),
		viewport: viewport.New(), summary: summary.NewModel(marketStyles, snapshot.FXPairs, snapshot.Indexes), result: cmdview.NewModel(app.Styles),
		marketResolver: marketResolver, terminalDark: true,
		watchlist: watchlist.NewModel(watchlist.Config{
			Sort: app.Settings.Sort, Separate: app.Settings.Separate, ShowPositions: app.Settings.ShowPositions,
			ExtraInfoExchange: app.Settings.ExtraInfoExchange, ExtraInfoFundamentals: app.Settings.ExtraInfoFundamentals,
			Styles: marketStyles,
		}),
	}
	if app.Settings != nil && app.Settings.TableAlignment != "" {
		m.result.SetTableAlignment(app.Settings.TableAlignment)
	}
	_ = service.Select(app.Settings.SelectedWatchlist)
	// Reserve all letter keys for the future command-input consumer.
	m.viewport.KeyMap.Up = key.NewBinding(key.WithKeys("up"))
	m.viewport.KeyMap.Down = key.NewBinding(key.WithKeys("down"))
	m.viewport.KeyMap.Left = key.NewBinding(key.WithKeys("left"))
	m.viewport.KeyMap.Right = key.NewBinding(key.WithKeys("right"))
	m.viewport.KeyMap.PageUp = key.NewBinding(key.WithKeys("pgup"))
	m.viewport.KeyMap.PageDown = key.NewBinding(key.WithKeys("pgdown"))
	m.viewport.KeyMap.HalfPageUp.SetEnabled(false)
	m.viewport.KeyMap.HalfPageDown.SetEnabled(false)
	m.viewport.FillHeight = true
	m.commandInput = textinput.New()
	m.filterInput = textinput.New()
	styles := textinput.DefaultStyles(app.Styles)
	styles.Valid = app.Styles.Gain
	m.commandInput.SetStyles(styles)
	if _, noColor := app.Styles.ErrorColor.(lipgloss.NoColor); noColor {
		m.commandInput.SetVirtualCursor(false)
	}
	m.commandInput.AutoCase = true
	m.commandInput.ShowSuggestions = true
	m.commandInput.KeyMap.NextSuggestion.SetEnabled(false)
	m.commandInput.KeyMap.PrevSuggestion.SetEnabled(false)
	m.commandInput.SetValidator(func(raw string) textinput.Validation {
		v, hint, err := validateCommand(raw)
		m.commandErr = err
		m.commandHint = hint
		return v
	})
	m.setWatchlist()
	m.updateSummary()
	return m, nil
}

// runProgram is the tea program entry point, separable for tests that drive
// Run's session lifecycle without a terminal.
var runProgram = func(m *Model, ctx context.Context) error {
	_, err := tea.NewProgram(m, tea.WithContext(ctx)).Run()
	return err
}

// Run owns the UI session; the application owner starts/stops feeds and closes the backend.
func Run(ctx context.Context, app setup.AppCtx, marketData mktdata.MktData) (err error) {
	app.MktData = marketData
	m, err := NewModel(ctx, app)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, closeSession(m, nil)()) }()
	if marketData == nil {
		return errors.New("UI requires market data")
	}
	m.startPortfolio()
	attachCommandHistory(m)
	return runProgram(m, ctx)
}

func (m *Model) startPortfolio() {
	m.portfolioReady = true
	if err := m.portfolio.Start(m.app.MktData); err != nil {
		slog.Error("Portfolio quote subscription failed", "error", err)
	}
}

func (m *Model) Init() tea.Cmd {
	cursor := m.commandInput.Focus()
	if !m.portfolioReady {
		return cursor
	}
	return tea.Batch(cursor, m.waitForPortfolio(), func() tea.Msg { return tea.RequestBackgroundColor() })
}

func (m *Model) waitForPortfolio() tea.Cmd {
	changed, done := m.changed, m.portfolio.Done()
	return func() tea.Msg {
		select {
		case <-changed:
			return portfolioChangedMsg{}
		case <-done:
			return nil
		}
	}
}

func floatsEqual(a, b float64) bool {
	return a == b || (math.IsNaN(a) && math.IsNaN(b))
}

func assetQuotesEqual(a, b c.AssetQuote) bool {
	if (a.Fundamental == nil) != (b.Fundamental == nil) {
		return false
	}
	if a.Fundamental != nil {
		fa, fb := *a.Fundamental, *b.Fundamental
		if !floatsEqual(fa.FiftyTwoWeekHigh, fb.FiftyTwoWeekHigh) || !floatsEqual(fa.FiftyTwoWeekLow, fb.FiftyTwoWeekLow) {
			return false
		}
		fa.FiftyTwoWeekHigh, fb.FiftyTwoWeekHigh = 0, 0
		fa.FiftyTwoWeekLow, fb.FiftyTwoWeekLow = 0, 0
		if fa != fb {
			return false
		}
	}
	if !floatsEqual(a.Currency.Rate, b.Currency.Rate) ||
		!floatsEqual(a.QuotePrice.Price, b.QuotePrice.Price) ||
		!floatsEqual(a.QuotePrice.PricePrevClose, b.QuotePrice.PricePrevClose) ||
		!floatsEqual(a.QuotePrice.PriceOpen, b.QuotePrice.PriceOpen) ||
		!floatsEqual(a.QuotePrice.PriceDayHigh, b.QuotePrice.PriceDayHigh) ||
		!floatsEqual(a.QuotePrice.PriceDayLow, b.QuotePrice.PriceDayLow) ||
		!floatsEqual(a.QuotePrice.Change, b.QuotePrice.Change) ||
		!floatsEqual(a.QuotePrice.ChangePercent, b.QuotePrice.ChangePercent) ||
		!floatsEqual(a.QuoteExtended.MarketCap, b.QuoteExtended.MarketCap) ||
		!floatsEqual(a.QuoteExtended.Volume, b.QuoteExtended.Volume) ||
		!floatsEqual(a.QuoteFutures.IndexPrice, b.QuoteFutures.IndexPrice) ||
		!floatsEqual(a.QuoteFutures.Basis, b.QuoteFutures.Basis) ||
		!floatsEqual(a.QuoteFutures.OpenInterest, b.QuoteFutures.OpenInterest) ||
		!floatsEqual(a.QuoteFutures.ContractSize, b.QuoteFutures.ContractSize) ||
		!floatsEqual(a.Exchange.Delay, b.Exchange.Delay) {
		return false
	}
	a.Fundamental, b.Fundamental = nil, nil
	a.Currency.Rate, b.Currency.Rate = 0, 0
	a.QuotePrice, b.QuotePrice = c.QuotePrice{}, c.QuotePrice{}
	a.QuoteExtended, b.QuoteExtended = c.QuoteExtended{}, c.QuoteExtended{}
	a.QuoteFutures.IndexPrice, b.QuoteFutures.IndexPrice = 0, 0
	a.QuoteFutures.Basis, b.QuoteFutures.Basis = 0, 0
	a.QuoteFutures.OpenInterest, b.QuoteFutures.OpenInterest = 0, 0
	a.QuoteFutures.ContractSize, b.QuoteFutures.ContractSize = 0, 0
	a.Exchange.Delay, b.Exchange.Delay = 0, 0
	return a == b
}

func (m *Model) applySnapshot(next portfolio.Snapshot) tea.Cmd {
	membershipChanged := m.snapshot.ListsRevision != next.ListsRevision
	previous := m.snapshot
	previousVisible := m.visibleSymbols()
	m.snapshot, m.app.Watchlists = next, next.Lists
	var cmd tea.Cmd
	if membershipChanged {
		if m.filterOpen {
			m.closeFilter()
		}
		if m.jumpOpen {
			m.closeJump()
		}
		m.selected = max(0, slices.IndexFunc(next.Lists, func(list databackend.Watchlist) bool {
			return list.Name == m.app.Settings.SelectedWatchlist
		}))
		m.app.Settings.SelectedWatchlist = ""
		if len(next.Lists) > 0 {
			m.app.Settings.SelectedWatchlist = next.Lists[m.selected].Name
		}
		if err := m.portfolio.Select(m.app.Settings.SelectedWatchlist); err != nil {
			slog.Warn("Update portfolio quote priority", "error", err)
		}
	}
	visibleChanged := false
	if membershipChanged || !slices.Equal(previousVisible, m.visibleSymbols()) {
		cmd = m.setWatchlistAssets()
		visibleChanged = true
	} else {
		for _, symbol := range m.visibleSymbols() {
			prevQuote, prevOK := previous.Quotes[symbol]
			nextQuote, nextOK := next.Quotes[symbol]
			if previous.Positions[symbol] != next.Positions[symbol] ||
				(previous.PositionErrors[symbol] == nil) != (next.PositionErrors[symbol] == nil) ||
				prevOK != nextOK || !assetQuotesEqual(prevQuote, nextQuote) {
				m.watchlist, cmd = m.watchlist.Update(watchlist.UpdateAssetsMsg(m.displayedAssets()))
				visibleChanged = true
				break
			}
		}
	}
	prevSummaryHeight := m.summary.Height()
	m.updateSummary()
	if visibleChanged || m.summary.Height() != prevSummaryHeight {
		m.resize()
	}
	return cmd
}

// Update consumes terminal events and portfolio notifications.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	// While an interactive command model is open, its own Esc handling wins over
	// letting a lingering bubbleup toast swallow the key.
	if key, ok := msg.(tea.KeyPressMsg); ok && key.Keystroke() == "esc" && !m.jumpOpen && !m.result.Interactive() && m.alert.HasActiveAlert() {
		updated, cmd := m.alert.Update(msg)
		m.alert = updated.(bubbleup.AlertModel)
		return m, cmd
	}
	updatedAlert, alertCmd := m.alert.Update(msg)
	m.alert = updatedAlert.(bubbleup.AlertModel)
	if alertCmd != nil {
		return m, alertCmd
	}
	var resultAlertCmd tea.Cmd
	var initCmd tea.Cmd
	switch msg := msg.(type) {
	case tea.BackgroundColorMsg:
		m.terminalDark = msg.IsDark()
		styles := theme.BuildMarketStyles(m.app.Styles, m.marketResolver, m.terminalDark, true)
		m.watchlist.SetStyles(styles)
		m.summary.SetStyles(styles)
		m.refreshContent()
		return m, nil
	case tea.WindowSizeMsg:
		m.width, m.height, m.ready = max(0, msg.Width), max(0, msg.Height), true
		if m.filterOpen {
			m.filterInput.SetWidth(max(8, min(m.width/2, 60)-16))
		}
		if m.jumpOpen {
			m.jumpInput.SetWidth(max(8, m.jumpWidth()-17))
			m.scrollJumpToFocus()
		}
		m.watchlist, _ = m.watchlist.Update(msg)
		m.summary, _ = m.summary.Update(msg)
		m.resize()
		if m.jumpOpen {
			return m, nil
		}
		if m.result.Interactive() {
			// Interactive command owns the keyboard; keep the input blurred.
			return m, nil
		}
		if m.commandVisible() && !m.commandInput.Focused() {
			return m, m.commandInput.Focus()
		}
		if !m.commandVisible() && m.commandInput.Focused() {
			m.commandInput.Blur()
		}
	case portfolioChangedMsg:
		next, changed := m.portfolio.Observe()
		m.changed = changed
		return m, tea.Batch(m.applySnapshot(next), m.waitForPortfolio())
	case registry.InteractiveCloseMsg:
		m.cancelCommandInvocation()
		m.result.Clear()
		m.resize()
		if m.commandVisible() {
			m.commandInput.Focus()
		}
		return m, nil
	case registry.InteractiveAlertMsg:
		if msg.IsError {
			resultAlertCmd = m.alert.NewAlertCmd(bubbleup.ErrorKey, cleanAlertText(msg.Text))
		} else {
			resultAlertCmd = m.alert.NewAlertCmd(bubbleup.InfoKey, cleanAlertText(msg.Text))
		}
		return m, resultAlertCmd
	case commandResultMsg:
		if msg.interactive != nil {
			// Mount interactive model: blur command input, resize, and return init cmd
			var newModel tea.Cmd
			m.result, newModel = m.result.Update(cmdview.SetResultMsg{
				Header:         commandResultHeader(msg.name),
				Content:        msg.content,
				Table:          msg.table,
				TableHeader:    msg.tableName,
				TableAlignment: "",
				Interactive:    msg.interactive,
			})
			initCmd = newModel
			m.commandInput.Blur()
			m.resize()
			if msg.name != "" && (msg.content != "" || msg.table != nil) {
				kind, message := bubbleup.InfoKey, cleanAlertText(msg.name+" ready")
				if ansi.StringWidth(message) > 160 {
					message = ansi.Truncate(message, 157, "...")
				}
				resultAlertCmd = m.alert.NewAlertCmd(kind, message)
			}
			return m, tea.Batch(initCmd, resultAlertCmd, waitForMarketUpdate(m.commandInvocation))
		}
		if msg.id != 0 && (m.commandInvocation == nil || msg.id != m.commandInvocation.id) {
			if msg.id == m.commandWorkerID {
				m.commandRunning = false
				m.commandWorkerID = 0
			}
			return m, nil
		}
		if !msg.refresh {
			kind, message := bubbleup.ErrorKey, ""
			showAlert := msg.err != nil
			if msg.err != nil {
				message = cleanAlertText(msg.err.Error())
			} else if msg.name == "G" || (msg.content == "" && msg.table == nil) {
				kind, message = bubbleup.InfoKey, cleanAlertText(msg.content)
				showAlert = true
			}
			if showAlert && msg.name != "" {
				if message == "" {
					message = msg.name + " completed"
				}
				if ansi.StringWidth(message) > 160 {
					message = ansi.Truncate(message, 157, "...")
				}
				resultAlertCmd = m.alert.NewAlertCmd(kind, message)
			}
		}
		oldDiagnostic := m.commandDiagnosticRows()
		invocation := m.commandInvocation
		if !msg.refresh {
			m.commandRunning = false
			m.commandWorkerID = 0
		}
		if invocation != nil {
			invocation.refreshing = false
		}
		if msg.refresh {
			if msg.err == nil && (msg.content != "" || msg.table != nil) {
				align := m.app.Settings.TableAlignment
				m.result, _ = m.result.Update(cmdview.SetResultMsg{Header: commandResultHeader(msg.name), Content: msg.content, Table: msg.table, TableHeader: msg.tableName, TableAlignment: align})
				m.resize()
			}
			return m, tea.Batch(resultAlertCmd, waitForMarketUpdate(invocation))
		}
		m.commandErr = msg.err
		if msg.err != nil {
			m.commandErr = errors.New(cleanAlertText(msg.err.Error()))
		}
		if msg.err == nil && m.commandInput.Value() == msg.line {
			m.commandInput.Reset()
			m.refreshCommandSuggestions()
		}
		m.syncCommandPromptStyle()
		if msg.name == "G" {
			m.cancelCommandInvocation()
			if oldDiagnostic != m.commandDiagnosticRows() {
				m.resize()
			}
			return m, resultAlertCmd
		}
		if msg.err == nil && msg.name != "" && (msg.content != "" || msg.table != nil) {
			align := ""
			if m.app.Settings != nil {
				align = m.app.Settings.TableAlignment
			}
			m.result, _ = m.result.Update(cmdview.SetResultMsg{
				Header:         commandResultHeader(msg.name),
				Content:        msg.content,
				Table:          msg.table,
				TableHeader:    msg.tableName,
				TableAlignment: align,
			})
			m.resize()
		} else if m.result.Active() {
			m.result.Clear()
			m.resize()
		}
		if oldDiagnostic != m.commandDiagnosticRows() {
			m.resize()
		}
		if invocation != nil && (msg.err != nil || (msg.content == "" && msg.table == nil)) {
			m.cancelCommandInvocation()
		} else if invocation != nil && invocation.requirements.RefreshOnMarketData {
			return m, waitForMarketUpdate(invocation)
		}
	case marketUpdateMsg:
		inv := m.commandInvocation
		if inv == nil || msg.id != inv.id || inv.refreshing {
			return m, nil
		}
		inv.refreshing = true
		runCtx := inv.nextRunContext()
		select {
		case <-inv.updates:
		default:
		}
		return m, executeCommand(inv, runCtx, true, m.app)
	case spinner.TickMsg:
		if m.marketLoading {
			var cmd tea.Cmd
			m.marketSpinner, cmd = m.marketSpinner.Update(msg)
			return m, cmd
		}
		var cmd tea.Cmd
		m.result, cmd = m.result.Update(msg)
		return m, cmd
	case row.FrameMsg:
		// Row animation timers feed the watchlist renderer, never the market-data producer.
		changed, cmd := m.watchlist.HandleFrame(msg)
		if !changed {
			return m, nil
		}
		m.refreshContent()
		return m, cmd
	case tea.KeyPressMsg:
		if m.jumpOpen {
			return m.updateJump(msg)
		}
		if m.filterOpen {
			return m.updateFilter(msg)
		}
		if m.result.Interactive() {
			switch msg.Keystroke() {
			case "f10", "ctrl+c", "ctrl+d":
				m.cancelCommandInvocation()
				slog.Debug("UI quit key received", "key", msg.Keystroke())
				return m, tea.Quit
			case "home":
				m.cancelCommandInvocation()
				m.result.Clear()
				m.viewport.GotoTop()
				m.resize()
				if m.commandVisible() {
					return m, m.commandInput.Focus()
				}
				return m, nil
			default:
				var cmd tea.Cmd
				m.result, cmd = m.result.Update(msg)
				return m, cmd
			}
		}
		if msg.Keystroke() == "home" && (m.result.Active() || m.commandInvocation != nil) {
			m.cancelCommandInvocation()
			m.result.Clear()
			m.viewport.GotoTop()
			m.resize()
			return m, nil
		}
		switch msg.Keystroke() {
		case "f10", "ctrl+c", "ctrl+d":
			m.cancelCommandInvocation()
			slog.Debug("UI quit key received", "key", msg.Keystroke())
			return m, tea.Quit
		case "tab":
			if m.commandInput.CurrentSuggestion() != "" {
				m.resetCommandHistoryNavigation()
				oldDiagnostic := m.commandDiagnosticRows()
				var cmd tea.Cmd
				m.commandInput, cmd = m.commandInput.Update(msg)
				m.refreshCommandSuggestions()
				m.syncCommandPromptStyle()
				if oldDiagnostic != m.commandDiagnosticRows() {
					m.resize()
				}
				return m, cmd
			}
			// Typing a command must not pop the jump dialog; only an empty input
			// turns Tab into the jump shortcut.
			if m.commandVisible() && strings.TrimSpace(m.commandInput.Value()) == "" &&
				!m.result.Active() && len(m.app.Watchlists) > 0 {
				return m, m.openJump()
			}
			return m, nil
		case "shift+tab":
			return m, m.changeWatchlist(1)
		case "ctrl+tab":
			return m, m.changeWatchlist(-1)
		case "f3":
			m.app.Settings.FollowWatchlist = !m.app.Settings.FollowWatchlist
			m.updateSummary()
			m.resize()
		case "f2":
			modes := []string{"ticker", "value", "change", "user"}
			index := slices.Index(modes, m.app.Settings.Sort)
			if m.app.Settings.Sort == "alpha" {
				index = 0
			}
			m.app.Settings.Sort = modes[(index+1)%len(modes)]
			var cmd tea.Cmd
			m.watchlist, cmd = m.watchlist.Update(watchlist.ChangeSortMsg(m.app.Settings.Sort))
			m.refreshContent()
			return m, cmd
		case "f4":
			if m.ready && m.width >= 80 && !m.result.Active() && len(m.app.Watchlists) > 0 {
				m.openFilter()
			}
			return m, nil
		case "enter":
			if m.commandRunning {
				return m, nil
			}
			m.resetCommandHistoryNavigation()
			line := m.commandInput.Value()
			if m.commandHistory != nil {
				m.commandHistory.Add(line)
			}
			m.refreshCommandSuggestions()
			name, args, err := commands.Parse(line)
			if err != nil {
				return m, nil
			}
			if name == "WATCH" {
				if portfolio, ok := args["portfolio"]; ok {
					selected := slices.IndexFunc(m.app.Watchlists, func(list databackend.Watchlist) bool {
						return strings.EqualFold(list.Name, portfolio)
					})
					if selected < 0 {
						m.commandErr = fmt.Errorf("watchlist %q not found", portfolio)
						m.syncCommandPromptStyle()
						return m, nil
					}
					m.cancelCommandInvocation()
					m.selected = selected
					m.commandInput.Reset()
					m.commandErr = nil
					m.result.Clear()
					m.syncCommandPromptStyle()
					return m, m.changeWatchlist(0)
				}
			}
			m.commandErr = nil
			m.cancelCommandInvocation()
			m.nextCommandID++
			ctx, cancel := context.WithCancel(m.ctx)
			inv := &commandInvocation{id: m.nextCommandID, line: line, name: name, args: maps.Clone(args), ctx: ctx, cancel: cancel, requirements: commands.RequirementsForTUI(name), portfolio: m.portfolio}
			if inv.requirements.RefreshOnMarketData {
				inv.updates = make(chan struct{}, 1)
			}
			m.commandInvocation = inv

			m.syncCommandPromptStyle()
			m.commandRunning = true
			m.commandWorkerID = inv.id
			var cmd tea.Cmd
			if !commands.RequirementsForTUI(name).SkipLoadingView {
				m.result, cmd = m.result.Update(cmdview.StartResultMsg{Header: commandResultHeader(name)})
			}
			m.resize()
			return m, tea.Batch(cmd, executeCommand(inv, inv.nextRunContext(), false, m.app))
		case "esc":
			// A static command result (e.g. MKTX with no trades) is dismissed by
			// Esc once the input is empty; while typing, Esc still just resets the
			// input. Interactive results are routed to the model above.
			if m.result.Active() && !m.result.Interactive() && strings.TrimSpace(m.commandInput.Value()) == "" {
				m.result.Clear()
				m.viewport.GotoTop()
				m.resize()
				if m.commandVisible() {
					return m, m.commandInput.Focus()
				}
				return m, nil
			}
			m.resetCommandHistoryNavigation()
			m.commandInput.Reset()
			m.commandInput.Err = nil
			m.commandErr = nil
			m.commandHint = ""
			m.syncCommandPromptStyle()
			m.resize()
			return m, nil
		case "up", "down", "ctrl+p", "ctrl+n", "pgup", "pgdown", "ctrl+home", "ctrl+end":
			keystroke := msg.Keystroke()
			navigationMsg := msg
			if keystroke == "ctrl+p" {
				navigationMsg = tea.KeyPressMsg(tea.Key{Code: tea.KeyUp})
			} else if keystroke == "ctrl+n" {
				navigationMsg = tea.KeyPressMsg(tea.Key{Code: tea.KeyDown})
			}
			if m.commandInput.Focused() && (keystroke == "up" || keystroke == "ctrl+p" || keystroke == "down" || keystroke == "ctrl+n") {
				if m.commandHistory == nil {
					return m, nil
				}
				previous := keystroke == "up" || keystroke == "ctrl+p"
				prefix := m.commandHistoryPrefix
				if !m.commandHistoryBrowsing {
					prefix = m.commandInput.Value()
				}
				if !previous && !m.commandHistoryBrowsing && prefix == "" {
					return m, nil
				}
				var line string
				if prefix == "" {
					if previous {
						line = m.commandHistory.Previous()
					} else {
						line = m.commandHistory.Next()
					}
				} else if previous || !m.commandHistoryBrowsing {
					line = m.commandHistory.PreviousMatching(prefix)
				} else {
					line = m.commandHistory.NextMatching(prefix)
				}
				if line == "" {
					return m, nil
				}
				m.commandHistoryPrefix = prefix
				m.commandHistoryBrowsing = true
				m.commandInput.SetValue(line)
				m.commandInput.SetCursor(len([]rune(line)))
				m.refreshCommandSuggestions()
				m.syncCommandPromptStyle()
				m.resize()
				return m, nil
			}
			if m.result.Active() {
				var cmd tea.Cmd
				m.result, cmd = m.result.Update(navigationMsg)
				return m, cmd
			}
			if msg.Keystroke() == "ctrl+home" {
				m.viewport.GotoTop()
			} else if msg.Keystroke() == "ctrl+end" {
				m.viewport.GotoBottom()
			} else {
				var cmd tea.Cmd
				m.viewport, cmd = m.viewport.Update(navigationMsg)
				return m, cmd
			}
			return m, nil
		default:
			if m.commandVisible() {
				m.resetCommandHistoryNavigation()
				oldDiagnostic := m.commandDiagnosticRows()
				var cmd tea.Cmd
				m.commandInput, cmd = m.commandInput.Update(msg)
				m.refreshCommandSuggestions()
				m.syncCommandPromptStyle()
				if oldDiagnostic != m.commandDiagnosticRows() {
					m.resize()
				}
				return m, cmd
			}
			if msg.Key().Code == tea.KeyHome {
				m.viewport.GotoTop()
			} else if msg.Key().Code == tea.KeyEnd {
				m.viewport.GotoBottom()
			} else {
				var cmd tea.Cmd
				m.viewport, cmd = m.viewport.Update(msg)
				return m, cmd
			}
		}
	}
	if _, isKey := msg.(tea.KeyPressMsg); !isKey && m.jumpOpen {
		var cmd tea.Cmd
		if m.jumpFocus == 0 {
			previous := m.jumpInput.Value()
			m.jumpInput, cmd = m.jumpInput.Update(msg)
			refreshPopupSuggestions(&m.jumpInput, m.watchlistNames())
			if m.jumpInput.Value() != previous {
				m.jumpError = ""
			}
		}
		return m, tea.Batch(cmd, resultAlertCmd)
	}
	if _, isKey := msg.(tea.KeyPressMsg); !isKey && m.filterOpen && m.filterFocus == 0 {
		var cmd tea.Cmd
		m.filterInput, cmd = m.filterInput.Update(msg)
		m.refreshFilterSuggestions()
		return m, tea.Batch(cmd, resultAlertCmd)
	}
	if _, isKey := msg.(tea.KeyPressMsg); !isKey && m.result.Interactive() {
		// Interactive commands own their async messages (huh internals, DB reloads);
		// never feed them to the command input.
		var cmd tea.Cmd
		m.result, cmd = m.result.Update(msg)
		return m, tea.Batch(cmd, resultAlertCmd)
	}
	if _, isKey := msg.(tea.KeyPressMsg); !isKey && m.commandVisible() {
		m.resetCommandHistoryNavigation()
		oldDiagnostic := m.commandDiagnosticRows()
		var cmd tea.Cmd
		m.commandInput, cmd = m.commandInput.Update(msg)
		m.refreshCommandSuggestions()
		m.syncCommandPromptStyle()
		if oldDiagnostic != m.commandDiagnosticRows() {
			m.resize()
		}
		return m, tea.Batch(cmd, resultAlertCmd)
	}
	return m, resultAlertCmd
}

func (m *Model) resetCommandHistoryNavigation() {
	m.commandHistoryBrowsing = false
	m.commandHistoryPrefix = ""
}

func (m *Model) cancelCommandInvocation() {
	if m.commandInvocation != nil {
		if m.commandInvocation.runCancel != nil {
			m.commandInvocation.runCancel()
			m.commandInvocation.runCancel = nil
		}
		m.commandInvocation.cancel()
		m.commandInvocation = nil
	}
	m.commandRunning = false
	m.commandWorkerID = 0
}

func marketUpdateCallback(inv *commandInvocation, runCtx context.Context) func() {
	return func() {
		if runCtx.Err() != nil {
			return
		}
		select {
		case inv.updates <- struct{}{}:
		default:
		}
	}
}

func executeCommand(inv *commandInvocation, runCtx context.Context, refresh bool, app setup.AppCtx) tea.Cmd {
	if app.Settings != nil {
		settings := *app.Settings
		app.Settings = &settings
	}
	return func() tea.Msg {
		local := app
		if inv.requirements.RefreshOnMarketData {
			local.OnMarketDataUpdate = marketUpdateCallback(inv, runCtx)
		}
		result, err := commands.RunTUI(runCtx, &local, inv.name, maps.Clone(inv.args))
		if err == nil && result.FollowupName != "" {
			followup, followupErr := commands.RunTUI(runCtx, &local, result.FollowupName, maps.Clone(result.FollowupArgs))
			if followupErr != nil {
				result.Content += "\nTX read warning: " + cleanAlertText(followupErr.Error())
			} else {
				result.Table = followup.Table
			}
			if inv.portfolio != nil {
				if refreshErr := inv.portfolio.Refresh(context.WithoutCancel(runCtx)); refreshErr != nil {
					result.Content += "\nPortfolio refresh warning: " + cleanAlertText(refreshErr.Error())
				}
			}
		}
		return commandResultMsg{id: inv.id, line: inv.line, name: inv.name, content: result.Content, tableName: result.FollowupName, table: result.Table, err: err, refresh: refresh, interactive: result.Interactive}
	}
}

func cleanAlertText(input string) string {
	input = ansi.Strip(input)
	input = alertURLCredentials.ReplaceAllString(input, "$1[redacted]@")
	input = alertKeyCredentials.ReplaceAllString(input, "$1=[redacted]")
	return strings.Join(strings.Fields(input), " ")
}

var (
	alertURLCredentials = regexp.MustCompile(`(?i)(://[^:/@\s]+:)[^@/\s]+@`)
	alertKeyCredentials = regexp.MustCompile(`(?i)\b(password|passwd|token|secret)=\S+`)
)

func (m *Model) renderAlert(content string) string {
	if m.width < 64 || m.height < 5 {
		return content
	}
	if m.commandVisible() {
		lines := strings.Split(content, "\n")
		if len(lines) > 1 {
			footer := lines[len(lines)-1]
			alertArea := m.alert.Render(strings.Join(lines[:len(lines)-1], "\n"))
			return alertArea + "\n" + footer
		}
	}
	return m.alert.Render(content)
}

func waitForMarketUpdate(inv *commandInvocation) tea.Cmd {
	if inv == nil || inv.updates == nil {
		return nil
	}
	return func() tea.Msg {
		select {
		case <-inv.ctx.Done():
			return nil
		case <-inv.updates:
			return marketUpdateMsg{id: inv.id}
		}
	}
}

func (m *Model) visibleSymbols() []string {
	if len(m.app.Watchlists) == 0 {
		return m.snapshot.Symbols
	}
	return m.app.Watchlists[m.selected].Tickers
}

func (m *Model) openFilter() {
	filter := m.activeFilter()
	m.filterEnabled = filter.Enabled
	m.filterTickers = slices.Clone(filter.Tickers)
	m.filterInput = newPopupInput(m.app.Styles, max(8, m.width/2-16), m.validateFilterTicker)
	m.filterFocus, m.filterError, m.filterOpen = 0, "", true
	m.filterInput.Focus()
}

func (m *Model) closeFilter() {
	m.filterOpen = false
	m.filterInput.Blur()
	if m.commandVisible() {
		m.commandInput.Focus()
	}
}

func (m *Model) updateFilter(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.Keystroke() {
	case "f10", "ctrl+c", "ctrl+d":
		return m, tea.Quit
	case "esc":
		m.closeFilter()
		return m, nil
	case "tab", "shift+tab":
		if msg.Keystroke() == "tab" && m.filterFocus == 0 && m.filterInput.CurrentSuggestion() != "" && !strings.EqualFold(m.filterInput.CurrentSuggestion(), m.filterInput.Value()) {
			m.filterInput, _ = m.filterInput.Update(msg)
			m.refreshFilterSuggestions()
			return m, nil
		}
		step := 1
		if msg.Keystroke() == "shift+tab" {
			step = -1
		}
		m.filterFocus = (m.filterFocus + step + 4) % 4
		if m.filterFocus == 0 {
			return m, m.filterInput.Focus()
		}
		m.filterInput.Blur()
		return m, nil
	case "space":
		if m.filterFocus == 1 {
			m.filterEnabled = !m.filterEnabled
			return m, nil
		}
	case "enter":
		return m, m.applyFilter()
	case "ctrl+enter", "ctrl+j":
		if m.filterFocus == 2 {
			m.filterTickers = nil
			m.filterEnabled = false
			m.filterError = ""
			return m, nil
		}
		if m.filterFocus == 0 {
			m.addFilterTicker()
			return m, nil
		}
	case "pgup", "pgdown":
		if msg.Keystroke() == "pgup" {
			m.filterOffset = max(0, m.filterOffset-5)
		} else {
			m.filterOffset += 5
		}
		return m, nil
	}
	if m.filterFocus == 0 {
		m.filterInput, _ = m.filterInput.Update(msg)
		m.refreshFilterSuggestions()
	}
	return m, nil
}

func (m *Model) validateFilterTicker(raw string) textinput.Validation {
	return validatePopupChoice(raw, m.visibleSymbols())
}

func (m *Model) addFilterTicker() {
	input := strings.TrimSpace(m.filterInput.Value())
	index, ambiguous := popupChoiceIndex(input, m.visibleSymbols())
	if ambiguous {
		m.filterError = "Ambiguous ticker; enter exact spelling"
		return
	}
	if index < 0 {
		m.filterError = "Ticker not in watchlist"
		return
	}
	match := m.visibleSymbols()[index]
	for i, ticker := range m.filterTickers {
		if strings.EqualFold(ticker, match) {
			m.filterTickers = slices.Delete(m.filterTickers, i, i+1)
			m.filterInput.Reset()
			m.filterError = ""
			return
		}
	}
	m.filterTickers = append(m.filterTickers, match)
	m.filterInput.Reset()
	m.filterError = ""
}

func (m *Model) refreshFilterSuggestions() {
	refreshPopupSuggestions(&m.filterInput, m.visibleSymbols())
}

func (m *Model) applyFilter() tea.Cmd {
	name := m.app.Watchlists[m.selected].Name
	filters := maps.Clone(m.app.Settings.WatchlistFilters)
	if filters == nil {
		filters = make(map[string]c.WatchlistFilter)
	}
	valid := make(map[string]bool, len(m.visibleSymbols()))
	for _, ticker := range m.visibleSymbols() {
		valid[ticker] = true
	}
	tickers := make([]string, 0, len(m.filterTickers))
	for _, ticker := range m.filterTickers {
		if valid[ticker] {
			tickers = append(tickers, ticker)
		}
	}
	filters[name] = c.WatchlistFilter{Enabled: m.filterEnabled, Tickers: tickers}
	m.app.Settings.WatchlistFilters = filters
	m.closeFilter()
	m.updateSummary()
	return m.setWatchlist()
}

func (m *Model) changeWatchlist(step int) tea.Cmd {
	if len(m.app.Watchlists) == 0 || (step != 0 && len(m.app.Watchlists) < 2) {
		return nil
	}
	if step != 0 {
		m.selected = (m.selected + step + len(m.app.Watchlists)) % len(m.app.Watchlists)
	}
	m.app.Settings.SelectedWatchlist = m.app.Watchlists[m.selected].Name
	m.viewport.GotoTop()
	cmd := m.setWatchlistAssets()
	if m.app.Settings.FollowWatchlist {
		m.updateSummary()
	}
	m.resize()
	if err := m.portfolio.Select(m.app.Settings.SelectedWatchlist); err != nil {
		slog.Error("Update portfolio quote priority", "error", err)
	}
	return cmd
}

func (m *Model) setWatchlistAssets() tea.Cmd {
	var cmd tea.Cmd
	m.watchlist, cmd = m.watchlist.Update(watchlist.SetAssetsMsg(m.displayedAssets()))
	return cmd
}

// setWatchlist sends portfolio-owner assets to the visible watchlist renderer only.
func (m *Model) setWatchlist() tea.Cmd {
	cmd := m.setWatchlistAssets()
	m.refreshContent()
	return cmd
}

func (m *Model) displayedAssets() []c.Asset {
	assets := m.assets(m.visibleSymbols())
	filter := m.activeFilter()
	if !filter.Enabled {
		return assets
	}
	selected := make(map[string]bool, len(filter.Tickers))
	for _, ticker := range filter.Tickers {
		selected[strings.ToUpper(ticker)] = true
	}
	filtered := assets[:0]
	for _, asset := range assets {
		if selected[strings.ToUpper(asset.Symbol)] {
			filtered = append(filtered, asset)
		}
	}
	return filtered
}

func (m *Model) activeFilter() c.WatchlistFilter {
	if len(m.app.Watchlists) == 0 || m.app.Settings.WatchlistFilters == nil {
		return c.WatchlistFilter{}
	}
	return m.app.Settings.WatchlistFilters[m.app.Watchlists[m.selected].Name]
}

func (m *Model) refreshContent() {
	var content string
	switch {
	case len(m.visibleSymbols()) == 0:
		content = "No tickers"
	case m.activeFilter().Enabled && m.watchlist.Empty():
		content = "No matching tickers"
	default:
		content = m.watchlist.View()
	}
	m.viewport.SetContent(strings.TrimSuffix(content, "\n"))
}

func (m *Model) showCommandResult(header, content string) {
	m.result, _ = m.result.Update(cmdview.SetResultMsg{Header: sanitizeCommandDiagnostic(header), Content: content})
	m.resize()
}

func commandResultHeader(name string) string {
	help := commands.CmdHelp(name)
	if help == "" {
		help = name
	}
	verb, rest, ok := strings.Cut(help, " ")
	if ok {
		switch strings.ToLower(verb) {
		case "show", "do", "list", "add", "close", "transfer", "summarize", "record", "calculate", "compute", "run", "update/delete":
			help = rest
		}
	}
	return sanitizeCommandDiagnostic(cases.Title(language.English, cases.NoLower).String(help))
}

func (m *Model) commandRegionWidth() int {
	return min(48, m.width/2, max(0, m.width-ansi.StringWidth("F10 Exit")-1))
}

func (m *Model) resize() {
	header := 0
	if m.app.Settings.ShowSummary {
		header = m.summary.Height()
	}
	m.viewport.SetWidth(m.width)
	if m.commandVisible() {
		region := m.commandRegionWidth()
		m.commandInput.SetWidth(max(1, region-ansi.StringWidth(m.commandInput.Prompt)-1))
	}
	m.viewport.SetHeight(max(0, m.height-header-2-m.commandDiagnosticRows()))
	m.result, _ = m.result.Update(tea.WindowSizeMsg{Width: m.width, Height: max(0, m.height-header-1-m.commandDiagnosticRows())})
	m.refreshContent()
}

func (m *Model) listName() string {
	if len(m.app.Watchlists) == 0 {
		return "None"
	}
	name := strings.NewReplacer("\n", " ", "\r", " ", "\t", " ").Replace(m.app.Watchlists[m.selected].Name)
	return name
}

func (m *Model) filterView(view tea.View) tea.View {
	if m.width < 80 {
		view.SetContent(ansi.Truncate("Resize: need 80 cols · Esc close", m.width, ""))
		return view
	}
	controlsWidth := ansi.StringWidth("[ ] Filter active  [Clear all]  [Apply]")
	width := min(m.width/2, max(m.width/3, max(m.filterPopupWidth(), max(ansi.StringWidth(filterHelpText), controlsWidth)+6)))
	help := lipgloss.NewStyle().Width(width - 6).Render(m.app.Styles.TextLight(filterHelpText))
	helpHeight := lipgloss.Height(help)
	if m.height < helpHeight+10 {
		view.SetContent(ansi.Truncate(fmt.Sprintf("Resize: need %d rows · Esc close", helpHeight+10), m.width, ""))
		return view
	}
	rows := wrapTickers(m.filterTickers, width-10)
	tickerStyles := theme.BuildMarketStyles(m.app.Styles, m.marketResolver, m.terminalDark, true)
	for i, row := range rows {
		tickers := strings.Fields(row)
		for j := range tickers {
			tickers[j] = tickerStyles.TextBold(tickers[j])
		}
		rows[i] = strings.Join(tickers, "  ")
	}
	visibleRows := max(1, m.height-helpHeight-9)
	m.filterOffset = min(m.filterOffset, max(0, len(rows)-visibleRows))
	end := min(len(rows), m.filterOffset+visibleRows)
	tickerLabel := "Ticker:"
	if m.filterFocus == 0 {
		tickerLabel = m.app.Styles.Accent.Bold(true).Render(tickerLabel)
	}
	content := tickerLabel + " " + m.filterInput.View() + "\n\n" + strings.Join(rows[m.filterOffset:end], "\n") + "\n\n"
	if m.filterError != "" {
		content += "\n" + m.app.Styles.Error.Render(m.filterError)
	}
	check := "[ ] Filter active"
	if m.filterEnabled {
		check = "[x] Filter active"
	}
	if m.filterFocus == 1 {
		check = m.app.Styles.Accent.Bold(true).Render("> " + check)
	}
	clear := "[Clear all]"
	if m.filterFocus == 2 {
		clear = m.app.Styles.Accent.Bold(true).Reverse(true).Render(" Clear all ")
	}
	apply := "[Apply]"
	if m.filterFocus == 3 {
		apply = m.app.Styles.Accent.Bold(true).Reverse(true).Render(" Apply ")
	}
	content += "\n" + check + "  " + clear + "  " + apply
	content += "\n\n" + help
	box := m.app.Styles.Popup.Border(lipgloss.RoundedBorder()).Padding(1, 2).Width(width).Render(content)
	return popupView(view, box, m.width, m.height, &m.filterInput, m.filterFocus == 0, "Ticker: ")
}

func popupView(view tea.View, box string, width, height int, input *textinput.Model, focused bool, caption string) tea.View {
	baseContent := lipgloss.NewStyle().MaxWidth(width).Render(view.Content)
	base := lipgloss.NewLayer(lipgloss.Place(width, height, lipgloss.Left, lipgloss.Top, baseContent))
	x, y := max(0, (width-lipgloss.Width(box))/2), max(0, (height-lipgloss.Height(box))/2)
	overlay := lipgloss.NewLayer(box).X(x).Y(y).Z(1)
	view.SetContent(lipgloss.NewCompositor(base, overlay).Render())
	view.Cursor = nil
	if focused && !input.VirtualCursor() {
		view.Cursor = input.Cursor()
		if view.Cursor != nil {
			view.Cursor.Position.X += x + 3 + ansi.StringWidth(caption)
			view.Cursor.Position.Y += y + 2
		}
	}
	return view
}

const filterHelpText = "Enter apply · ^J/Enter add/clear · PgUp/PgDn scroll · Esc cancel"

func (m *Model) filterPopupWidth() int {
	width := 0
	for _, ticker := range m.filterTickers {
		width = max(width, ansi.StringWidth(ticker)+4)
	}
	return width
}

func wrapTickers(tickers []string, width int) []string {
	var rows []string
	line := ""
	for _, ticker := range tickers {
		if line != "" && ansi.StringWidth(line)+2+ansi.StringWidth(ticker) > width {
			rows = append(rows, line)
			line = ""
		}
		if line != "" {
			line += "  "
		}
		line += ticker
	}
	if line != "" {
		rows = append(rows, line)
	}
	return rows
}

func (m *Model) View() tea.View {
	view := tea.NewView("")
	view.AltScreen = true
	if !m.ready {
		view.SetContent(m.app.Styles.TextLight("Initializing..."))
		view.SetContent(m.renderAlert(view.Content))
		return view
	}
	if m.width == 0 || m.height == 0 {
		return view
	}
	header := 0
	if m.app.Settings.ShowSummary {
		header = m.summary.Height()
	}
	footer := m.footer()
	diagnostic := m.commandDiagnostic()
	diagnosticLine := m.commandDiagnosticLine(diagnostic)
	extra := m.commandDiagnosticRows()
	resultRows := 0
	if m.result.Active() {
		resultRows = 2
	}
	if m.width < 80 || m.height < header+4+resultRows+extra {
		lines := make([]string, m.height)
		if m.height > 1 {
			lines[0] = ansi.Truncate(m.app.Styles.TextLight(fmt.Sprintf("Resize: need 80 cols / %d rows", header+4+resultRows+extra)), m.width, "")
		}
		if extra > 0 && m.height > 1 {
			diagnosticLines := strings.Split(diagnosticLine, "\n")
			visible := min(len(diagnosticLines), m.height-1)
			copy(lines[len(lines)-1-visible:], diagnosticLines[:visible])
		}
		lines[len(lines)-1] = footer
		view.SetContent(strings.Join(lines, "\n"))
		view.SetContent(m.renderAlert(view.Content))
		if m.jumpOpen {
			return m.jumpView(view)
		}
		m.setCommandCursor(&view)
		return view
	}
	lines := make([]string, 0, 4)
	if m.app.Settings.ShowSummary {
		lines = append(lines, m.summary.View())
	}
	if m.result.Active() {
		lines = append(lines, m.result.View())
	} else {
		watchlistLabel := "WL: " + m.listName()
		marker := ""
		if m.activeFilter().Enabled {
			marker = " " + m.app.Styles.Warning.Bold(true).Render("[Filtered]")
			watchlistLabel = ansi.Truncate(watchlistLabel, max(0, m.width-ansi.StringWidth(" · Sort: "+m.app.Settings.Sort)-ansi.StringWidth(" [Filtered]")), "…")
		}
		heading := m.app.Styles.Accent.Render(watchlistLabel) + marker + m.app.Styles.TextLight(" · Sort: "+m.app.Settings.Sort)
		if err := errors.Join(m.snapshot.WatchlistError, m.snapshot.Status); err != nil {
			heading = m.app.Styles.Error.Render(cleanAlertText(err.Error())) + " · " + heading
		}
		lines = append(lines, ansi.Truncate(heading, m.width, ""))
		if m.marketLoading || m.marketError != nil {
			label := m.marketSpinner.View() + " Starting market data..."
			if m.marketError != nil {
				label = "Market data unavailable: " + m.marketError.Error()
			}
			lines = append(lines, centeredSpinner(label, m.viewport.Width(), m.viewport.Height()))
		} else {
			lines = append(lines, m.viewport.View())
		}
	}
	if extra > 0 {
		lines = append(lines, strings.Split(diagnosticLine, "\n")...)
	}
	lines = append(lines, footer)
	view.SetContent(strings.Join(lines, "\n"))
	view.SetContent(m.renderAlert(view.Content))
	if m.filterOpen {
		return m.filterView(view)
	}
	if m.jumpOpen {
		return m.jumpView(view)
	}
	m.setCommandCursor(&view)
	return view
}

func centeredSpinner(label string, width, height int) string {
	line := strings.Repeat(" ", max(0, (width-ansi.StringWidth(label))/2)) + label
	rows := make([]string, max(1, height))
	rows[len(rows)/2] = line
	return strings.Join(rows, "\n")
}

func (m *Model) setCommandCursor(view *tea.View) {
	if !m.commandVisible() || m.result.Interactive() || m.commandInput.VirtualCursor() {
		return
	}
	cursor := m.commandInput.Cursor()
	if cursor == nil {
		return
	}
	region := m.commandRegionWidth()
	cursor.Position.X += m.width - region
	cursor.Position.Y = m.height - 1
	view.Cursor = cursor
}

func (m *Model) footer() string {
	m.syncDashboardPrompt()
	summaryMode := "F3 Summary: Follow"
	if !m.app.Settings.FollowWatchlist {
		summaryMode = "F3 Summary: Portfolio"
	}
	parts := []string{
		"F10/^C/^D Exit", "Tab Jump", "^Tab Prv", "⇧Tab Nxt", "F2 Sort: " + m.app.Settings.Sort,
		summaryMode,
	}
	if !m.result.Active() && len(m.app.Watchlists) > 0 {
		parts = append(parts, "F4 Filter")
	}
	parts = append(parts, "↑↓/Pg Scr", "Ctrl+Home/End Top/Bot")
	if m.result.Interactive() {
		parts = []string{"F10/^C/^D Exit", "Home Watchlist", "Esc Back/Close"}
	} else if m.result.Active() {
		parts = []string{"F10/^C/^D Exit", "Home Watchlist", "↑↓/Pg Scr", "Ctrl+Home/End Top/Bot"}
	}
	budget := m.width
	if m.commandVisible() {
		region := m.commandRegionWidth()
		budget = max(0, m.width-region-1)
	}
	feedLabel := m.marketDataFeedName()
	dashboardIcon := "🔴"
	if m.app.Dashboard != nil && m.app.Dashboard.Running() {
		dashboardIcon = "🟢"
	}
	dashboardText := dashboardIcon + " Dashboard"
	dashboardSuffix := " · " + dashboardText
	showDashboard := budget >= ansi.StringWidth(feedLabel)+ansi.StringWidth(dashboardSuffix)
	feedBudget := budget
	if showDashboard {
		feedBudget -= ansi.StringWidth(dashboardSuffix)
	}
	feedName := ansi.Truncate(feedLabel, feedBudget, "")
	feedWidth := ansi.StringWidth(feedName)
	tailWidth := feedWidth
	if showDashboard {
		tailWidth += ansi.StringWidth(dashboardSuffix)
	}
	helpBudget := max(0, budget-tailWidth-3)
	text := ""
	for _, part := range parts {
		next := part
		if text != "" {
			next = text + " · " + part
		}
		if ansi.StringWidth(next) > helpBudget {
			break
		}
		text = next
	}
	if text == "" {
		if helpBudget >= ansi.StringWidth("F10 Exit") {
			text = "F10 Exit"
		}
	}
	feed := m.app.Styles.Accent.Render(feedName)
	if showDashboard {
		feed += " · " + dashboardIcon + " " + m.app.Styles.Accent.Render("Dashboard")
	}
	if text != "" {
		text += " · "
	}
	if m.commandVisible() {
		region := m.commandRegionWidth()
		right := m.commandInput.View()
		leftBudget := max(0, m.width-region-1)
		text = ansi.Truncate(text, leftBudget, "")
		left := text + feed
		return left + strings.Repeat(" ", max(1, m.width-ansi.StringWidth(left)-ansi.StringWidth(right))) + right
	}
	return m.app.Styles.TextLight(text) + feed
}

func (m *Model) syncDashboardPrompt() {
	prompt := "🧭 > "
	if m.commandInput.Prompt == prompt {
		return
	}
	m.commandInput.Prompt = prompt
	if m.commandVisible() {
		region := m.commandRegionWidth()
		m.commandInput.SetWidth(max(1, region-ansi.StringWidth(prompt)-1))
	}
}

func (m *Model) marketDataFeedName() string {
	if m.app.Cfg == nil || m.app.Cfg.App.RandomMktData || m.app.Cfg.App.MktDataFeed == "" {
		return "Yahoo"
	}
	return cases.Title(language.English).String("📈 " + string(m.app.Cfg.App.MktDataFeed))
}

func (m *Model) displayedCommandError() error {
	if m.commandErr != nil {
		return m.commandErr
	}
	return m.commandInput.Err
}

func (m *Model) hasCommandDiagnostic() bool {
	return m.displayedCommandError() != nil || m.commandHint != ""
}

func (m *Model) commandDiagnosticRows() int {
	if !m.hasCommandDiagnostic() {
		return 0
	}
	if m.displayedCommandError() == nil && m.commandHelp() != "" {
		return 2
	}
	return 1
}

func (m *Model) commandHelp() string {
	if m.commandHint == "" {
		return ""
	}
	fields := strings.Fields(m.commandInput.Value())
	if len(fields) == 0 {
		return ""
	}
	return commands.CmdHelp(fields[0])
}

func (m *Model) commandDiagnostic() string {
	if err := m.displayedCommandError(); err != nil {
		return m.app.Styles.Error.Render(sanitizeCommandDiagnostic(err.Error()))
	}
	if m.commandHint != "" {
		usage := m.app.Styles.Accent.Render(sanitizeCommandDiagnostic("Usage: " + m.commandHint))
		if help := m.commandHelp(); help != "" {
			return usage + "\n" + m.app.Styles.TextLight(sanitizeCommandDiagnostic("Help: "+help))
		}
		return usage
	}
	return ""
}

func (m *Model) commandDiagnosticLine(diagnostic string) string {
	lines := strings.Split(diagnostic, "\n")
	for i, line := range lines {
		line = ansi.Truncate(line, m.width, "…")
		if m.displayedCommandError() == nil && m.commandHint != "" {
			line = strings.Repeat(" ", max(0, m.width-ansi.StringWidth(line))) + line
		}
		lines[i] = line
	}
	return strings.Join(lines, "\n")
}

func sanitizeCommandDiagnostic(message string) string {
	runes := runeutil.NewSanitizer(runeutil.ReplaceNewlines(" "), runeutil.ReplaceTabs(" ")).Sanitize([]rune(ansi.Strip(message)))
	return string(runes)
}

func (m *Model) commandVisible() bool {
	return m.ready && m.width >= 80 && m.height > 0
}

func (m *Model) syncCommandPromptStyle() {
	styles := textinput.DefaultStyles(m.app.Styles)
	styles.Valid = m.app.Styles.Gain
	if m.displayedCommandError() != nil {
		styles.Focused.Prompt = styles.Focused.Prompt.Foreground(m.app.Styles.ErrorColor)
		styles.Blurred.Prompt = styles.Blurred.Prompt.Foreground(m.app.Styles.ErrorColor)
	}
	m.commandInput.SetStyles(styles)
}

func (m *Model) refreshCommandSuggestions() {
	value := m.commandInput.Value()
	if strings.TrimSpace(value) == "" {
		m.commandInput.SetSuggestions(nil)
		return
	}
	// Command names come second so an existing history line stays the best match.
	suggestions := commands.HelpCommands()
	if m.commandHistory != nil {
		if best := m.commandHistory.Best(value); best != "" && best != value {
			suggestions = append([]string{best}, suggestions...)
		}
	}
	m.commandInput.SetSuggestions(suggestions)
}
