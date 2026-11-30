package ui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/murphytalk/urphin/tui/ui/runeutil"
	"github.com/murphytalk/urphin/tui/ui/textinput"
)

func (m *Model) watchlistNames() []string {
	names := make([]string, len(m.app.Watchlists))
	for i, list := range m.app.Watchlists {
		names[i] = list.Name
	}
	return names
}

func (m *Model) openJump() tea.Cmd {
	m.jumpInput = newPopupInput(m.app.Styles, max(8, m.jumpWidth()-17), func(raw string) textinput.Validation {
		return validatePopupChoice(raw, m.watchlistNames())
	})
	m.jumpInput.FuzzyMatching = true
	refreshPopupSuggestions(&m.jumpInput, m.watchlistNames())
	m.jumpOpen, m.jumpFocus, m.jumpOffset, m.jumpError = true, 0, 0, ""
	m.commandInput.Blur()
	return m.jumpInput.Focus()
}

func (m *Model) closeJump() {
	m.jumpOpen = false
	m.jumpInput.Blur()
	if m.commandVisible() {
		m.commandInput.Focus()
	}
}

func (m *Model) updateJump(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.Keystroke() {
	case "f10", "ctrl+c", "ctrl+d":
		return m, tea.Quit
	case "esc":
		m.closeJump()
		return m, nil
	case "tab", "shift+tab":
		if msg.Keystroke() == "tab" && m.jumpFocus == 0 && m.jumpInput.CurrentSuggestion() != "" && !strings.EqualFold(m.jumpInput.CurrentSuggestion(), m.jumpInput.Value()) {
			m.jumpInput, _ = m.jumpInput.Update(msg)
			refreshPopupSuggestions(&m.jumpInput, m.watchlistNames())
			return m, nil
		}
		step := 1
		if msg.Keystroke() == "shift+tab" {
			step = -1
		}
		m.jumpFocus = (m.jumpFocus + step + len(m.app.Watchlists) + 1) % (len(m.app.Watchlists) + 1)
		if m.jumpFocus == 0 {
			return m, m.jumpInput.Focus()
		}
		m.jumpInput.Blur()
		m.scrollJumpToFocus()
		return m, nil
	case "enter", "ctrl+j", "ctrl+enter":
		selected := m.jumpFocus - 1
		if m.jumpFocus == 0 {
			var ambiguous bool
			selected, ambiguous = popupChoiceIndex(strings.TrimSpace(m.jumpInput.Value()), m.watchlistNames())
			if ambiguous {
				m.jumpError = "Ambiguous name; enter exact spelling"
				return m, nil
			}
			if selected < 0 {
				m.jumpError = "Enter an exact watchlist name"
				return m, nil
			}
		}
		m.selected = selected
		m.closeJump()
		return m, m.changeWatchlist(0)
	case "pgup", "pgdown":
		_, _, rows := m.jumpLayout()
		if msg.Keystroke() == "pgup" {
			m.jumpOffset = max(0, m.jumpOffset-rows)
			if m.jumpFocus > 0 {
				m.jumpFocus = max(1, m.jumpFocus-rows)
			}
		} else {
			m.jumpOffset = min(max(0, len(m.app.Watchlists)-rows), m.jumpOffset+rows)
			if m.jumpFocus > 0 {
				m.jumpFocus = min(len(m.app.Watchlists), m.jumpFocus+rows)
			}
		}
		return m, nil
	}
	if m.jumpFocus == 0 {
		var cmd tea.Cmd
		m.jumpInput, cmd = m.jumpInput.Update(msg)
		refreshPopupSuggestions(&m.jumpInput, m.watchlistNames())
		m.jumpError = ""
		return m, cmd
	}
	return m, nil
}

func (m *Model) scrollJumpToFocus() {
	if m.jumpFocus > 0 {
		_, _, rows := m.jumpLayout()
		m.jumpOffset = min(m.jumpOffset, m.jumpFocus-1)
		m.jumpOffset = max(m.jumpOffset, m.jumpFocus-rows)
	}
}

func (m *Model) jumpWidth() int {
	width := m.width / 3
	for _, list := range m.app.Watchlists {
		width = max(width, ansi.StringWidth(list.Name)+8)
	}
	return min(m.width/2, width)
}

func (m *Model) jumpLayout() (width int, help string, rows int) {
	width = m.jumpWidth()
	help = lipgloss.NewStyle().Width(max(1, width-6)).Render(m.app.Styles.TextLight("Tab complete/next · ⇧Tab previous · Enter/^J select · PgUp/PgDn scroll · Esc cancel"))
	rows = max(1, m.height-lipgloss.Height(help)-9)
	return
}

func (m *Model) jumpView(view tea.View) tea.View {
	width, help, rows := m.jumpLayout()
	minimumHeight := lipgloss.Height(help) + 10
	if m.width < 80 || m.height < minimumHeight {
		view.Cursor = nil
		view.SetContent(ansi.Truncate(fmt.Sprintf("Resize: need 80 cols / %d rows · Esc close", minimumHeight), m.width, ""))
		return view
	}
	m.jumpOffset = min(m.jumpOffset, max(0, len(m.app.Watchlists)-rows))
	buttons := make([]string, 0, min(rows, len(m.app.Watchlists)))
	sanitizer := runeutil.NewSanitizer(runeutil.ReplaceTabs(" "), runeutil.ReplaceNewlines(" "))
	for i := m.jumpOffset; i < min(len(m.app.Watchlists), m.jumpOffset+rows); i++ {
		name := string(sanitizer.Sanitize([]rune(ansi.Strip(m.app.Watchlists[i].Name))))
		name = ansi.Truncate(name, width-10, "…")
		button := "[" + name + "]"
		if m.jumpFocus == i+1 {
			button = m.app.Styles.Accent.Bold(true).Reverse(true).Render("> " + button)
		}
		buttons = append(buttons, button)
	}
	caption := "Watchlist:"
	if m.jumpFocus == 0 {
		caption = m.app.Styles.Accent.Bold(true).Render(caption)
	}
	errorLine := " "
	if m.jumpError != "" {
		errorLine = m.app.Styles.Error.Render(ansi.Truncate(m.jumpError, width-6, "…"))
	}
	content := caption + " " + m.jumpInput.View() + "\n\n" + strings.Join(buttons, "\n") + "\n\n" + errorLine + "\n\n" + help
	box := m.app.Styles.Popup.Border(lipgloss.RoundedBorder()).Padding(1, 2).Width(width).Render(content)
	return popupView(view, box, m.width, m.height, &m.jumpInput, m.jumpFocus == 0, "Watchlist: ")
}
