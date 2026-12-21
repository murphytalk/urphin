package ui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	databackend "github.com/murphytalk/urphin/data/backend"
	c "github.com/murphytalk/urphin/internal"
	"github.com/murphytalk/urphin/internal/theme"
	"github.com/murphytalk/urphin/tui/ui/cmdview"
	"github.com/murphytalk/urphin/tui/ui/textinput"
)

func TestQuickJumpCompletesAndSelectsWithoutChangingFooterOrFeed(t *testing.T) {
	m := uiTestModel(t, []databackend.Watchlist{
		{Name: "Main", Tickers: []string{"A"}},
		{Name: "Long Term", Tickers: []string{"B"}},
		{Name: "日本株", Tickers: []string{"C"}},
	}, nil)
	feed := newSessionTestFeed(t)
	m.app.MktData = feed
	m.startPortfolio()
	uiTestUpdate(t, m, tea.WindowSizeMsg{Width: 120, Height: 24})
	m.app.Settings.WatchlistFilters = map[string]c.WatchlistFilter{"Long Term": {Enabled: true, Tickers: []string{"B"}}}
	uiTestUpdate(t, m, uiTestKey(tea.KeyTab))
	if !m.jumpOpen || m.selected != 0 || !m.jumpInput.Focused() || m.commandInput.Focused() {
		t.Fatal("Tab must open the popup with input focus without switching")
	}
	m.commandInput.SetValue("partial command")
	uiTestUpdate(t, m, tea.PasteMsg{Content: "lo"})
	if m.jumpInput.ValidationStatus() != textinput.StatusValid || m.jumpInput.CurrentSuggestion() != "Long Term" {
		t.Fatal("case-insensitive prefix did not validate or suggest a name with spaces")
	}
	view := ansi.Strip(m.View().Content)
	for _, name := range []string{"[Main]", "[Long Term]", "[日本株]"} {
		if !strings.Contains(view, name) {
			t.Fatalf("typing hid watchlist button %q", name)
		}
	}
	if !(strings.Index(view, "[Main]") < strings.Index(view, "[Long Term]") && strings.Index(view, "[Long Term]") < strings.Index(view, "[日本株]")) {
		t.Fatal("buttons lost backend order")
	}
	uiTestUpdate(t, m, QuoteBatchMsg{uiTestQuote("A", "USD", 10, 9)})
	if !m.jumpOpen || m.snapshot.Quotes["A"].QuotePrice.Price != 10 {
		t.Fatal("popup blocked quotes or closed during quote refresh")
	}
	uiTestUpdate(t, m, uiTestKey(tea.KeyTab))
	if m.jumpFocus != 0 || m.jumpInput.Value() != "Long Term" {
		t.Fatal("first Tab must complete input without moving focus")
	}
	uiTestUpdate(t, m, uiTestKey(tea.KeyEnter))
	if m.jumpOpen || m.selected != 1 || m.app.Settings.SelectedWatchlist != "Long Term" {
		t.Fatal("Enter did not switch to completed name and close popup")
	}
	if m.commandInput.Value() != "partial command" || !m.commandInput.Focused() {
		t.Fatal("selection lost footer command or focus")
	}
	if m.displayedAssets()[0].Symbol != "B" || !strings.Contains(ansi.Strip(m.summary.View()), "Watchlist: Long Term [Filtered]") {
		t.Fatal("quick jump bypassed normal watchlist/filter/summary updates")
	}
	if calls := feed.snapshot(); len(calls.subscriptions) != 1 || len(calls.unsubscriptions) != 0 {
		t.Fatal("quick jump changed all-symbol subscriptions")
	}
	uiTestUpdate(t, m, uiTestKey(tea.KeyTab, tea.ModCtrl))
	if m.selected != 0 {
		t.Fatal("Ctrl+Tab no longer selects previous watchlist")
	}
}

func TestQuickJumpFuzzyCompletion(t *testing.T) {
	m := uiTestModel(t, []databackend.Watchlist{{Name: "Main"}, {Name: "Long Term"}, {Name: "Last"}}, nil)
	uiTestUpdate(t, m, tea.WindowSizeMsg{Width: 120, Height: 24})
	uiTestUpdate(t, m, uiTestKey(tea.KeyTab))
	uiTestUpdate(t, m, tea.PasteMsg{Content: "lt"})
	if m.jumpInput.CurrentSuggestion() != "Last" || m.jumpInput.Value() == "Last" {
		t.Fatalf("fuzzy query did not recommend the best candidate: %q, %q", m.jumpInput.Value(), m.jumpInput.CurrentSuggestion())
	}
	uiTestUpdate(t, m, uiTestKey(tea.KeyEnter))
	if !m.jumpOpen || m.selected != 0 {
		t.Fatal("a fuzzy query must be completed before selecting a watchlist")
	}
	uiTestUpdate(t, m, uiTestKey(tea.KeyDown))
	if m.jumpInput.CurrentSuggestion() != "Long Term" {
		t.Fatalf("could not cycle fuzzy candidates: %q", m.jumpInput.CurrentSuggestion())
	}
	if view := ansi.Strip(m.View().Content); !strings.Contains(view, "→ Long Term") {
		t.Fatalf("popup does not show the fuzzy candidate: %q", view)
	}
	uiTestUpdate(t, m, uiTestKey(tea.KeyTab))
	if m.jumpFocus != 0 || m.jumpInput.Value() != "Long Term" || m.jumpInput.ValidationStatus() != textinput.StatusValid {
		t.Fatalf("Tab did not complete the fuzzy query: %q", m.jumpInput.Value())
	}
	uiTestUpdate(t, m, uiTestKey(tea.KeyEnter))
	if m.jumpOpen || m.selected != 1 {
		t.Fatal("Enter did not select the completed fuzzy candidate")
	}
}

func TestQuickJumpFocusButtonsCancelAndActivationKeys(t *testing.T) {
	for _, key := range []tea.KeyPressMsg{uiTestKey(tea.KeyEnter), uiTestKey('j', tea.ModCtrl), uiTestKey(tea.KeyEnter, tea.ModCtrl)} {
		t.Run(key.Keystroke(), func(t *testing.T) {
			m := uiTestModel(t, []databackend.Watchlist{{Name: "Main"}, {Name: "Long Term"}, {Name: "日本株"}}, nil)
			uiTestUpdate(t, m, tea.WindowSizeMsg{Width: 120, Height: 24})
			uiTestUpdate(t, m, uiTestKey(tea.KeyTab))
			m.commandInput.SetValue("pending")
			uiTestUpdate(t, m, tea.PasteMsg{Content: "lo"})
			uiTestUpdate(t, m, uiTestKey(tea.KeyTab))
			uiTestUpdate(t, m, uiTestKey(tea.KeyTab))
			if m.jumpFocus != 1 || m.jumpInput.Focused() || !strings.Contains(ansi.Strip(m.View().Content), "> [Main]") {
				t.Fatal("second Tab must focus first button with visible focus marker")
			}
			uiTestUpdate(t, m, tea.PasteMsg{Content: "must not leak"})
			uiTestUpdate(t, m, uiTestKey(tea.KeyTab, tea.ModShift))
			if m.jumpFocus != 0 || !m.jumpInput.Focused() {
				t.Fatal("Shift+Tab did not return focus to input")
			}
			uiTestUpdate(t, m, uiTestKey(tea.KeyTab, tea.ModShift))
			if m.jumpFocus != 3 {
				t.Fatal("backward focus did not wrap to final button")
			}
			uiTestUpdate(t, m, key)
			if m.jumpOpen || m.selected != 2 || m.commandInput.Value() != "pending" {
				t.Fatal("activation must select focused button regardless of input and preserve footer")
			}
			uiTestUpdate(t, m, uiTestKey(tea.KeyEscape))
			uiTestUpdate(t, m, uiTestKey(tea.KeyTab))
			uiTestUpdate(t, m, uiTestKey(tea.KeyEscape))
			if m.jumpOpen || m.selected != 2 || !m.commandInput.Focused() {
				t.Fatal("Escape must cancel without changing selection or footer")
			}
		})
	}
}

func TestQuickJumpRejectsInvalidAndAmbiguousNames(t *testing.T) {
	m := uiTestModel(t, []databackend.Watchlist{{Name: "Start"}, {Name: "Main"}, {Name: "main"}, {Name: "日本株"}}, nil)
	uiTestUpdate(t, m, tea.WindowSizeMsg{Width: 120, Height: 24})
	for _, tc := range []struct {
		input  string
		status textinput.Status
		error  string
	}{
		{"", textinput.StatusNone, "exact watchlist name"},
		{"missing", textinput.StatusInvalid, "exact watchlist name"},
		{"Ma", textinput.StatusValid, "exact watchlist name"},
		{"MAIN", textinput.StatusValid, "Ambiguous"},
	} {
		uiTestUpdate(t, m, uiTestKey(tea.KeyTab))
		m.jumpInput.SetValue(tc.input)
		if m.jumpInput.ValidationStatus() != tc.status {
			t.Fatalf("validation for %q = %v, want %v", tc.input, m.jumpInput.ValidationStatus(), tc.status)
		}
		uiTestUpdate(t, m, uiTestKey(tea.KeyEnter))
		if !m.jumpOpen || m.selected != 0 || !strings.Contains(m.jumpError, tc.error) {
			t.Fatalf("input %q selected a list or missed error: %q", tc.input, m.jumpError)
		}
		uiTestUpdate(t, m, uiTestKey(tea.KeyEscape))
	}
	for _, tc := range []struct {
		input    string
		selected int
	}{{"main", 2}, {" 日本株 ", 3}} {
		uiTestUpdate(t, m, uiTestKey(tea.KeyTab))
		m.jumpInput.SetValue(tc.input)
		uiTestUpdate(t, m, uiTestKey('j', tea.ModCtrl))
		if m.jumpOpen || m.selected != tc.selected {
			t.Fatalf("exact input %q selected %d, want %d", tc.input, m.selected, tc.selected)
		}
	}
}

func TestQuickJumpScopeRefreshAndQuit(t *testing.T) {
	for _, tc := range []struct {
		name   string
		lists  []databackend.Watchlist
		width  int
		result bool
		ready  bool
	}{
		{"empty", nil, 100, false, true},
		{"initializing", []databackend.Watchlist{{Name: "Only"}}, 100, false, false},
		{"narrow", []databackend.Watchlist{{Name: "Only"}}, 79, false, true},
		{"results", []databackend.Watchlist{{Name: "Only"}}, 100, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := uiTestModel(t, tc.lists, nil)
			if tc.ready {
				uiTestUpdate(t, m, tea.WindowSizeMsg{Width: tc.width, Height: 24})
			}
			if tc.result {
				m.result.Update(cmdview.SetResultMsg{Header: "Result", Content: "result"})
			}
			uiTestUpdate(t, m, uiTestKey(tea.KeyTab))
			if m.jumpOpen {
				t.Fatal("quick jump opened outside visible watchlist")
			}
		})
	}
	m := uiTestModel(t, []databackend.Watchlist{{Name: "Only"}}, nil)
	uiTestUpdate(t, m, tea.WindowSizeMsg{Width: 120, Height: 24})
	uiTestUpdate(t, m, uiTestKey(tea.KeyTab))
	if !m.jumpOpen {
		t.Fatal("single watchlist must still open quick jump")
	}
	next := m.snapshot
	next.Lists = []databackend.Watchlist{{Name: "Replacement"}}
	next.ListsRevision++
	m.applySnapshot(next)
	if m.jumpOpen || m.app.Settings.SelectedWatchlist != "Replacement" {
		t.Fatal("membership refresh retained stale popup")
	}
	for _, key := range []tea.KeyPressMsg{uiTestKey(tea.KeyF10), uiTestKey('c', tea.ModCtrl), uiTestKey('d', tea.ModCtrl)} {
		uiTestUpdate(t, m, uiTestKey(tea.KeyTab))
		cmd := uiTestUpdate(t, m, key)
		if cmd == nil {
			t.Fatal("popup swallowed quit key")
		}
		if _, ok := cmd().(tea.QuitMsg); !ok {
			t.Fatal("popup did not quit")
		}
	}
}

func TestQuickJumpLayoutScrollingResizeAndCursor(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	lists := make([]databackend.Watchlist, 40)
	for i := range lists {
		lists[i].Name = fmt.Sprintf("List %02d 日本", i)
	}
	lists[1].Name = strings.Repeat("長", 80) + "\n\t\x1b[31m"
	m := uiTestModel(t, lists, nil)
	m.app.Styles = theme.BuildStyles(theme.Default(), "")
	uiTestUpdate(t, m, tea.WindowSizeMsg{Width: 120, Height: 24})
	uiTestUpdate(t, m, uiTestKey(tea.KeyTab))
	m.jumpInput.SetVirtualCursor(false)
	view := m.View()
	if view.Cursor == nil {
		t.Fatal("popup input missing terminal cursor")
	}
	lines := strings.Split(ansi.Strip(view.Content), "\n")
	captionRow, captionColumn := -1, -1
	for i, line := range lines {
		if col := strings.Index(line, "Watchlist:"); col >= 20 {
			captionRow, captionColumn = i, ansi.StringWidth(line[:col])
			break
		}
	}
	if captionColumn < 20 || view.Cursor.Position.Y != captionRow || view.Cursor.Position.X < captionColumn+len("Watchlist: ") {
		t.Fatalf("popup or cursor not centered/aligned: %v, caption %d,%d", view.Cursor.Position, captionColumn, captionRow)
	}
	// Composition can rewrite ANSI sequences while preserving cell styles.
	caption := m.app.Styles.Accent.Bold(true).Background(m.app.Styles.Popup.GetBackground()).Render("Watchlist:")
	wantCells := uv.NewStyledString(caption).Lines(ansi.GraphemeWidth)[0]
	captionLine := strings.Split(view.Content, "\n")[captionRow]
	gotCells := uv.NewStyledString(ansi.Cut(captionLine, captionColumn, captionColumn+len(wantCells))).Lines(ansi.GraphemeWidth)[0]
	for i, cell := range wantCells {
		if !cell.Equal(&gotCells[i]) {
			t.Fatalf("caption lost filter popup styling at character %d: got %#v, want %#v", i, gotCells[i], cell)
		}
	}
	for _, line := range lines {
		start, end := strings.Index(line, "╭"), strings.Index(line, "╮")
		if start >= 0 && end >= start && ansi.StringWidth(line[start:end+len("╮")]) > m.width/2 {
			t.Fatalf("popup exceeded half terminal width: %q", line)
		}
	}
	uiTestUpdate(t, m, uiTestKey(tea.KeyPgDown))
	if m.jumpOffset == 0 {
		t.Fatal("Page Down did not scroll")
	}
	uiTestUpdate(t, m, uiTestKey(tea.KeyPgUp))
	if m.jumpOffset != 0 {
		t.Fatal("Page Up did not return to first button")
	}
	uiTestUpdate(t, m, uiTestKey(tea.KeyTab, tea.ModShift))
	if !strings.Contains(ansi.Strip(m.View().Content), "> [List 39 日本]") || m.View().Cursor != nil {
		t.Fatal("focus did not scroll final button into view or hide input cursor")
	}
	uiTestUpdate(t, m, tea.WindowSizeMsg{Width: 80, Height: 16})
	if !strings.Contains(ansi.Strip(m.View().Content), "> [List 39 日本]") || m.commandInput.Focused() {
		t.Fatal("resize hid focused button or focused footer")
	}
	for _, size := range []tea.WindowSizeMsg{{Width: 80, Height: 16}, {Width: 100, Height: 20}, {Width: 160, Height: 30}} {
		uiTestUpdate(t, m, size)
		view := m.View()
		if lipgloss.Height(view.Content) > size.Height {
			t.Fatalf("popup exceeds height at %v", size)
		}
		for _, line := range strings.Split(view.Content, "\n") {
			if ansi.StringWidth(line) > size.Width {
				t.Fatalf("popup exceeds width at %v: width %d, %q", size, ansi.StringWidth(line), line)
			}
		}
	}
	uiTestUpdate(t, m, tea.WindowSizeMsg{Width: 40, Height: 5})
	if view := m.View(); !strings.Contains(view.Content, "Resize:") || view.Cursor != nil {
		t.Fatal("small terminal lost resize notice or kept cursor")
	}
	uiTestUpdate(t, m, uiTestKey(tea.KeyEscape))
	if m.jumpOpen {
		t.Fatal("Escape must close popup after shrinking terminal")
	}
}

func TestTabWhileTypingCommandDoesNotOpenQuickJump(t *testing.T) {
	m := uiTestModel(t, []databackend.Watchlist{{Name: "Main"}, {Name: "Other"}}, nil)
	uiTestUpdate(t, m, tea.WindowSizeMsg{Width: 100, Height: 12})
	for _, r := range "NOPE" {
		uiTestUpdate(t, m, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	uiTestUpdate(t, m, uiTestKey(tea.KeyTab))
	if m.jumpOpen || m.commandInput.Value() != "NOPE" {
		t.Fatalf("Tab during command typing opened jump or changed input: open=%v value=%q", m.jumpOpen, m.commandInput.Value())
	}
}
