package ui

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	mktdata "github.com/murphytalk/urphin/internal/marketdata"
	"github.com/murphytalk/urphin/tui/setup"
	"github.com/murphytalk/urphin/tui/ui/textinput"
)

type startupResult struct {
	model *Model
	start func() error
	err   error
}

type marketDataResult struct {
	err error
}

type startupModel struct {
	ctx        context.Context
	init       func(context.Context) (setup.AppCtx, mktdata.MktData, func() error, func() error, error)
	spin       spinner.Model
	app        *Model
	initMu     sync.Mutex
	close      func() error
	err        error
	size       tea.WindowSizeMsg
	background *tea.BackgroundColorMsg
}

// runStartupProgram is the tea program entry point for RunWithStartup,
// separable for tests that drive the startup lifecycle without a terminal.
var runStartupProgram = func(m *startupModel, ctx context.Context) error {
	_, err := tea.NewProgram(m, tea.WithContext(ctx)).Run()
	return err
}

func RunWithStartup(ctx context.Context, initialize func(context.Context) (setup.AppCtx, mktdata.MktData, func() error, func() error, error)) error {
	initCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	m := startupModel{ctx: initCtx, init: initialize, spin: spinner.New()}
	err := runStartupProgram(&m, ctx)
	if m.app == nil {
		cancel()
	}
	m.initMu.Lock()
	defer m.initMu.Unlock()
	if m.close != nil {
		err = errors.Join(err, m.close())
	}
	return errors.Join(err, m.err)
}

func (m *startupModel) Init() tea.Cmd {
	return tea.Batch(m.spin.Tick, func() tea.Msg {
		m.initMu.Lock()
		defer m.initMu.Unlock()
		if m.ctx.Err() != nil {
			return nil
		}
		app, data, start, closeFn, err := m.init(m.ctx)
		m.close = closeFn
		if err != nil {
			slog.Error("UI startup failed during backend or feed initialization", "error", err)
			return startupResult{err: err}
		}
		app.MktData = data
		slog.Info("UI startup loading watchlists and positions")
		model, err := NewModel(m.ctx, app)
		if model != nil {
			m.close = closeSession(model, closeFn)
		}
		if err == nil && data == nil {
			err = errors.New("UI requires market data")
		}
		if err != nil {
			slog.Error("UI startup failed while loading watchlists and positions", "error", err)
			return startupResult{err: err}
		}
		slog.Info("UI startup complete")
		attachCommandHistory(model)
		return startupResult{model: model, start: start}
	})
}

// attachCommandHistory wires file-backed command history for a UI session;
// both entry points (Run and RunWithStartup) share it.
func attachCommandHistory(model *Model) {
	if home, e := os.UserHomeDir(); e == nil {
		model.commandHistory = textinput.NewFileHistory(filepath.Join(home, ".urphin", "history.log"), slog.Default())
	} else {
		slog.Warn("command history disabled", "error", e)
	}
}

func closeSession(model *Model, closeFn func() error) func() error {
	return func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		dashboardErr := model.app.Dashboard.Close(ctx)
		cancel()
		model.portfolio.Close()
		var historyErr error
		if model.commandHistory != nil {
			historyErr = model.commandHistory.Persist()
		}
		if closeFn != nil {
			return errors.Join(dashboardErr, historyErr, closeFn())
		}
		return errors.Join(dashboardErr, historyErr)
	}
}

func (m *startupModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if result, ok := msg.(startupResult); ok {
		m.err = result.err
		if result.err != nil {
			return m, nil
		}
		m.app = result.model
		// Replay terminal state that arrived while the spinner was showing:
		// the app model never saw those messages.
		var replay tea.Cmd
		if m.size.Width > 0 && m.size.Height > 0 {
			updated, cmd := m.app.Update(m.size)
			m.app = updated.(*Model)
			replay = cmd
		}
		if m.background != nil {
			updated, cmd := m.app.Update(*m.background)
			m.app = updated.(*Model)
			replay = tea.Batch(replay, cmd)
			m.background = nil
		}
		m.app.marketLoading = true
		m.app.marketSpinner = spinner.New()
		return m, tea.Batch(replay, m.app.Init(), m.app.marketSpinner.Tick, func() tea.Msg {
			return marketDataResult{err: result.start()}
		})
	}
	if result, ok := msg.(marketDataResult); ok {
		m.app.marketLoading = false
		if result.err != nil {
			m.err = result.err
			m.app.marketError = result.err
			return m, nil
		}
		m.app.startPortfolio()
		return m, m.app.Init()
	}
	if m.app != nil {
		if m.app.marketLoading {
			switch msg.(type) {
			case tea.WindowSizeMsg, tea.BackgroundColorMsg:
				updated, cmd := m.app.Update(msg)
				m.app = updated.(*Model)
				return m, cmd
			}
			if key, ok := msg.(tea.KeyPressMsg); ok {
				switch key.Keystroke() {
				case "ctrl+c", "ctrl+d", "f10":
					return m, tea.Quit
				}
			}
			var cmd tea.Cmd
			m.app.marketSpinner, cmd = m.app.marketSpinner.Update(msg)
			return m, cmd
		}
		var cmd tea.Cmd
		updated, next := m.app.Update(msg)
		m.app, cmd = updated.(*Model), next
		return m, cmd
	}
	if size, ok := msg.(tea.WindowSizeMsg); ok {
		m.size = size
	}
	if bg, ok := msg.(tea.BackgroundColorMsg); ok {
		m.background = &bg
	}
	if _, ok := msg.(tea.KeyPressMsg); ok && msg.(tea.KeyPressMsg).Keystroke() == "ctrl+c" {
		return m, tea.Quit
	}
	var cmd tea.Cmd
	m.spin, cmd = m.spin.Update(msg)
	return m, cmd
}

func (m *startupModel) View() tea.View {
	if m.app != nil {
		return m.app.View()
	}
	height, width := m.size.Height, m.size.Width
	if height < 1 || width < 1 {
		height, width = 3, 40
	}
	rows := make([]string, height)
	label := fmt.Sprintf("%s Initializing...", m.spin.View())
	footer := "F10/^C/^D Exit · ⇧Tab Nxt · ^Tab Prv"
	rows[height-1] = ansi.Truncate(footer, width, "")
	center := max(2, (height-1)/2)
	rows[center] = strings.Repeat(" ", max(0, (width-ansi.StringWidth(label))/2)) + label
	content := strings.Join(rows, "\n")
	if m.err != nil {
		content = fmt.Sprintf("Initialization failed: %v\nPress Ctrl+C to exit.", m.err)
	}
	v := tea.NewView(content)
	v.AltScreen = true
	return v
}
