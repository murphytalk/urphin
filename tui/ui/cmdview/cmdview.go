package cmdview

import (
	"math/rand/v2"
	"strings"

	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/evertras/bubble-table/table"
	"github.com/murphytalk/urphin/internal/theme"
	"github.com/murphytalk/urphin/tui/commands/registry"
)

type SetResultMsg struct {
	Header         string
	Content        string
	Table          *table.Model
	TableHeader    string
	TableAlignment string
	Interactive    registry.InteractiveModel
}

type StartResultMsg struct {
	Header string
}

type Model struct {
	header         string
	content        string
	width          int
	styles         theme.Styles
	viewport       viewport.Model
	spinner        spinner.Model
	spinnerIndex   int
	table          *table.Model
	tableHeader    string
	running        bool
	tableAlignment string
	interactive    registry.InteractiveModel
}

var spinners = [...]spinner.Spinner{
	spinner.Line, spinner.Dot, spinner.MiniDot, spinner.Jump, spinner.Pulse, spinner.Points,
	spinner.Globe, spinner.Moon, spinner.Monkey, spinner.Meter, spinner.Hamburger, spinner.Ellipsis,
}

func NewModel(styles theme.Styles) *Model {
	v := viewport.New()
	v.FillHeight = true
	return &Model{styles: styles, viewport: v, spinnerIndex: -1, tableAlignment: "left"}
}

func (m *Model) SetTableAlignment(align string) {
	m.tableAlignment = align
	m.refreshContent()
}

func (m *Model) Active() bool { return m.header != "" }

// Interactive reports whether an interactive command model is mounted.
func (m *Model) Interactive() bool { return m.interactive != nil }

func (m *Model) Clear() {
	m.header, m.content, m.tableHeader = "", "", ""
	m.table = nil
	m.interactive = nil
	m.running = false
	m.viewport.SetContent("")
	m.viewport.GotoTop()
}

func (m *Model) Update(msg tea.Msg) (*Model, tea.Cmd) {
	// Delegate all messages to the interactive model when active; resizes are
	// also translated into explicit SetSize calls on the mounted model.
	if m.interactive != nil {
		if size, ok := msg.(tea.WindowSizeMsg); ok {
			m.width = max(0, size.Width)
			m.viewport.SetWidth(m.width)
			m.viewport.SetHeight(max(0, size.Height-3))
			m.interactive.SetSize(m.width, max(1, m.viewport.Height()))
			return m, nil
		}
		updated, cmd := m.interactive.Update(msg)
		m.interactive = updated
		return m, cmd
	}
	switch msg := msg.(type) {
	case StartResultMsg:
		m.header, m.content, m.running = msg.Header, "Loading ...", true
		index := rand.IntN(len(spinners))
		if index == m.spinnerIndex {
			index = (index + 1 + rand.IntN(len(spinners)-1)) % len(spinners)
		}
		m.spinnerIndex = index
		m.spinner = spinner.New(spinner.WithSpinner(spinners[index]), spinner.WithStyle(m.styles.Accent))
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(m.spinner.Tick())
		m.refreshContent()
		m.viewport.GotoTop()
		return m, cmd
	case SetResultMsg:
		m.header, m.content = msg.Header, msg.Content
		m.tableHeader = msg.TableHeader
		if msg.TableAlignment != "" {
			m.tableAlignment = msg.TableAlignment
		}
		m.running = false
		if msg.Interactive != nil {
			// Mounting interactive model: clear table and set up interactive
			m.table = nil
			m.interactive = msg.Interactive
			m.interactive.SetSize(m.width, max(1, m.viewport.Height()))
			initCmd := m.interactive.Init()
			return m, initCmd
		}
		m.interactive = nil
		// Regular table result: keep existing table or set new one
		if msg.Table != nil {
			m.table = msg.Table
		}
		m.resizeTable()
		m.refreshContent()
		m.viewport.GotoTop()
	case spinner.TickMsg:
		if !m.running {
			return m, nil
		}
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		m.refreshContent()
		return m, cmd
	case tea.WindowSizeMsg:
		m.width = max(0, msg.Width)
		m.viewport.SetWidth(m.width)
		m.viewport.SetHeight(max(0, msg.Height-3))
		if m.interactive != nil {
			m.interactive.SetSize(m.width, max(1, m.viewport.Height()))
		}
		m.resizeTable()
		m.refreshContent()
	case tea.KeyPressMsg:
		switch msg.Keystroke() {
		case "pgup", "pgdown":
			if m.table != nil {
				var cmd tea.Cmd
				*m.table, cmd = m.table.Update(msg)
				m.refreshContent()
				return m, cmd
			}
			var cmd tea.Cmd
			m.viewport, cmd = m.viewport.Update(msg)
			return m, cmd
		case "ctrl+home":
			m.viewport.GotoTop()
		case "ctrl+end":
			m.viewport.GotoBottom()
		default:
			var cmd tea.Cmd
			m.viewport, cmd = m.viewport.Update(msg)
			return m, cmd
		}
	}
	return m, nil
}

func (m *Model) View() string {
	if !m.Active() {
		return ""
	}
	if m.interactive != nil {
		header := lipgloss.NewStyle().Bold(true).
			Foreground(m.styles.Popup.GetBackground()).Background(m.styles.TextColor).
			Width(m.width).Align(lipgloss.Center).
			Render(ansi.Truncate(m.header, m.width, ""))
		interactiveView := lipgloss.PlaceHorizontal(m.width, lipgloss.Top, m.interactive.View())
		return strings.Join([]string{"", header, "", interactiveView}, "\n")
	}
	header := lipgloss.NewStyle().Bold(true).
		Foreground(m.styles.Popup.GetBackground()).Background(m.styles.TextColor).
		Width(m.width).Align(lipgloss.Center).
		Render(ansi.Truncate(m.header, m.width, ""))
	return strings.Join([]string{"", header, "", m.viewport.View()}, "\n")
}

func (m *Model) refreshContent() {
	if m.table != nil {
		pos := tablePosition(m.tableAlignment)
		content := m.table.View()
		if m.tableHeader != "" {
			content = m.tableHeader + "\n" + content
		}
		if m.content != "" {
			content = m.content + "\n\n" + content
		}
		m.viewport.SetContent(lipgloss.PlaceHorizontal(m.width, pos, content))
		return
	}
	content := m.content
	if m.running {
		content = m.spinner.View() + " " + m.styles.Accent.Render(content)
	}
	m.viewport.SetContent(ansi.Hardwrap(content, max(1, m.width), false))
}

func tablePosition(alignment string) lipgloss.Position {
	switch strings.ToLower(strings.TrimSpace(alignment)) {
	case "center":
		return lipgloss.Center
	case "right":
		return lipgloss.Right
	default:
		return lipgloss.Left
	}
}

func (m *Model) resizeTable() {
	if m.table == nil {
		return
	}
	height := m.viewport.Height()
	if m.content != "" {
		height -= strings.Count(m.content, "\n") + 2
	}
	*m.table = m.table.WithTargetHeight(max(1, height))
}
