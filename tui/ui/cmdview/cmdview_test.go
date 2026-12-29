package cmdview

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/evertras/bubble-table/table"
	"github.com/murphytalk/urphin/internal/theme"
	"github.com/murphytalk/urphin/tui/commands/registry"
)

func TestResultViewOwnsLayoutAndScrolling(t *testing.T) {
	m := NewModel(theme.Styles{TextBold: func(s string) string { return s }})
	m.Update(tea.WindowSizeMsg{Width: 20, Height: 8})
	content := strings.Repeat("word1 word2 word3 word4\n", 8)
	m.Update(SetResultMsg{Header: "RESULT", Content: content})
	lines := strings.Split(m.View(), "\n")
	if len(lines) != 8 || lines[0] != "" || ansi.Strip(lines[1]) != "       RESULT       " || lines[2] != "" || m.viewport.Height() != 5 {
		t.Fatalf("result layout = %q", lines)
	}
	if got := strings.Join(strings.Fields(ansi.Strip(m.viewport.GetContent())), ""); got != strings.Join(strings.Fields(content), "") {
		t.Fatalf("result content changed: %q", got)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyPgDown})
	if m.viewport.YOffset() == 0 {
		t.Fatal("result did not scroll")
	}
	m.Update(tea.WindowSizeMsg{Width: 10, Height: 6})
	if m.viewport.YOffset() == 0 {
		t.Fatal("resize lost result scroll position")
	}
	for _, line := range strings.Split(m.View(), "\n") {
		if ansi.StringWidth(line) > 10 {
			t.Fatalf("result line exceeds width: %q", line)
		}
	}
	m.Clear()
	if m.Active() || m.View() != "" || m.viewport.GetContent() != "" {
		t.Fatal("result did not clear")
	}
}

func TestResultHeaderUsesThemeColorsAcrossWidth(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	styles := theme.BuildStyles(theme.Default(), "")
	m := NewModel(styles)
	m.Update(tea.WindowSizeMsg{Width: 20, Height: 6})
	m.Update(SetResultMsg{Header: "RESULT", Content: "Done"})
	header := strings.Split(m.View(), "\n")[1]
	want := lipgloss.NewStyle().Bold(true).
		Foreground(styles.Popup.GetBackground()).Background(styles.TextColor).
		Width(20).Align(lipgloss.Center).Render("RESULT")
	if header != want || !strings.Contains(header, "\x1b[") {
		t.Fatalf("header does not use themed light background and dark text: %q", header)
	}
}

func TestResultWrappingPreservesOSC8DashboardLink(t *testing.T) {
	url := "http://127.0.0.1:12345"
	content := "Portfolio dashboard started\n" + ansi.SetHyperlink(url) + url + ansi.ResetHyperlink()
	m := NewModel(theme.Styles{TextBold: func(s string) string { return s }})
	m.Update(tea.WindowSizeMsg{Width: 12, Height: 8})
	m.Update(SetResultMsg{Header: "G", Content: content})
	wrapped := m.viewport.GetContent()
	plainURL := strings.ReplaceAll(ansi.Strip(wrapped), "\n", "")
	if !strings.Contains(wrapped, ansi.SetHyperlink(url)) || !strings.Contains(wrapped, url) || !strings.Contains(wrapped, ansi.ResetHyperlink()) || !strings.Contains(plainURL, url) {
		t.Fatalf("wrapped hyperlink = %q", wrapped)
	}
}

func TestRunningResultStartsSpinnerAndStopsOnCompletion(t *testing.T) {
	m := NewModel(theme.Styles{TextBold: func(s string) string { return s }})
	m.Update(tea.WindowSizeMsg{Width: 30, Height: 8})
	var cmd tea.Cmd
	m, cmd = m.Update(StartResultMsg{Header: "TX"})
	if cmd == nil || !m.running || !strings.Contains(ansi.Strip(m.viewport.GetContent()), "Loading ...") {
		t.Fatal("running result did not start spinner")
	}
	before := m.viewport.GetContent()
	m, cmd = m.Update(m.spinner.Tick())
	if cmd == nil || m.viewport.GetContent() == before {
		t.Fatal("spinner tick did not animate running result")
	}
	m.Update(SetResultMsg{Header: "TX", Content: "Done"})
	if m.running || !strings.Contains(m.viewport.GetContent(), "Done") {
		t.Fatal("completed result did not stop spinner")
	}
	if _, cmd := m.Update(m.spinner.Tick()); cmd != nil {
		t.Fatal("stopped spinner scheduled another tick")
	}
}

func TestTableResultPaginatesUsingAvailableHeight(t *testing.T) {
	rows := make([]table.Row, 20)
	for i := range rows {
		rows[i] = table.NewRow(table.RowData{"value": i})
	}
	tableModel := table.New([]table.Column{table.NewFlexColumn("value", "Value", 1)}).
		WithRows(rows).
		WithMultiline(true).
		Focused(true)

	m := NewModel(theme.Styles{TextBold: func(s string) string { return s }})
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 10})
	m.Update(SetResultMsg{Header: "TX", Table: &tableModel})
	smallPages := m.table.MaxPages()
	if smallPages <= 1 || len(strings.Split(m.View(), "\n")) != 10 {
		t.Fatalf("small result pages=%d view=%q", smallPages, m.View())
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyPgDown})
	if m.table.CurrentPage() != 2 {
		t.Fatalf("page down selected page %d, want 2", m.table.CurrentPage())
	}

	m.Update(tea.WindowSizeMsg{Width: 40, Height: 20})
	if largePages := m.table.MaxPages(); largePages >= smallPages {
		t.Fatalf("larger result has %d pages, want fewer than %d", largePages, smallPages)
	}
	for _, line := range strings.Split(m.View(), "\n") {
		if ansi.StringWidth(line) > 40 {
			t.Fatalf("table line exceeds result width: %q", line)
		}
	}
	if got := ansi.StringWidth(strings.Split(m.table.View(), "\n")[0]); got >= 40 {
		t.Fatalf("table expanded to terminal width: %d", got)
	}
}

func TestTableResultShowsContentTitleAndReservesHeight(t *testing.T) {
	rows := []table.Row{table.NewRow(table.RowData{"value": "row"})}
	model := table.New([]table.Column{table.NewColumn("value", "Value", 10)}).WithRows(rows).Focused(true)
	m := NewModel(theme.Styles{TextBold: func(s string) string { return s }})
	m.Update(tea.WindowSizeMsg{Width: 30, Height: 10})
	m.Update(SetResultMsg{Header: "MTX", Content: "2026-08-01 - 2026-11-23", Table: &model})
	content := ansi.Strip(m.viewport.GetContent())
	if !strings.Contains(content, "2026-08-01 - 2026-11-23") || !strings.Contains(content, "Value") || !strings.Contains(content, "row") {
		t.Fatalf("combined result content = %q", content)
	}
	if len(strings.Split(m.View(), "\n")) != 10 {
		t.Fatalf("combined result changed layout height: %q", m.View())
	}
}

func TestTableResultAlignment(t *testing.T) {
	tableModel := table.New([]table.Column{table.NewColumn("col", "Col", 10)}).
		WithRows([]table.Row{table.NewRow(table.RowData{"col": "123"})})
	rawTableWidth := ansi.StringWidth(strings.Split(tableModel.View(), "\n")[0])
	width := rawTableWidth + 20

	tests := []struct {
		name        string
		alignment   string
		wantPadding int
	}{
		{name: "default is left", alignment: "", wantPadding: 0},
		{name: "explicit left", alignment: "left", wantPadding: 0},
		{name: "center alignment", alignment: "center", wantPadding: (width - rawTableWidth) / 2},
		{name: "right alignment", alignment: "right", wantPadding: width - rawTableWidth},
		{name: "unknown defaults to left", alignment: "invalid", wantPadding: 0},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := NewModel(theme.Styles{TextBold: func(s string) string { return s }})
			m.Update(tea.WindowSizeMsg{Width: width, Height: 10})
			m.Update(SetResultMsg{Header: "TX", Table: &tableModel, TableAlignment: tc.alignment})

			content := m.viewport.GetContent()
			firstLine := ansi.Strip(strings.Split(content, "\n")[0])
			leadingSpaces := len(firstLine) - len(strings.TrimLeft(firstLine, " "))
			if leadingSpaces != tc.wantPadding {
				t.Fatalf("table leading spaces = %d, want %d (alignment: %q, line: %q)",
					leadingSpaces, tc.wantPadding, tc.alignment, firstLine)
			}
		})
	}
}

type fakeInteractiveModel struct {
	initCalls, sizeCalls, updateCalls int
	lastMsg                           tea.Msg
	view                              string
}

func (f *fakeInteractiveModel) Init() tea.Cmd { f.initCalls++; return nil }

func (f *fakeInteractiveModel) Update(msg tea.Msg) (registry.InteractiveModel, tea.Cmd) {
	f.updateCalls++
	f.lastMsg = msg
	return f, nil
}

func (f *fakeInteractiveModel) View() string { return f.view }

func (f *fakeInteractiveModel) SetSize(width, height int) { f.sizeCalls++ }

func TestInteractiveModelMountingAndRouting(t *testing.T) {
	m := NewModel(theme.Styles{TextBold: func(s string) string { return s }})
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 10})
	fake := &fakeInteractiveModel{view: "interactive body"}
	m.Update(SetResultMsg{Header: "MKTX", Interactive: fake})

	if !m.Interactive() || !m.Active() {
		t.Fatalf("interactive = %v active = %v, want mounted and active", m.Interactive(), m.Active())
	}
	if fake.initCalls != 1 || fake.sizeCalls != 1 {
		t.Fatalf("init=%d size=%d, want 1/1", fake.initCalls, fake.sizeCalls)
	}

	// key and non-key messages both delegate to the interactive model.
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if fake.updateCalls != 1 {
		t.Fatalf("key not forwarded, updates=%d", fake.updateCalls)
	}
	m.Update(mktxTestTickMsg{})
	if fake.updateCalls != 2 {
		t.Fatalf("non-key msg not forwarded, updates=%d", fake.updateCalls)
	}

	// window resize reaches SetSize again.
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 12})
	if fake.sizeCalls != 2 {
		t.Fatalf("resize not forwarded, size=%d", fake.sizeCalls)
	}

	// view renders header plus interactive body.
	view := ansi.Strip(m.View())
	if !strings.Contains(view, "MKTX") || !strings.Contains(view, "interactive body") {
		t.Fatalf("view = %q", view)
	}

	// Clear unmounts.
	m.Clear()
	if m.Interactive() || m.View() != "" {
		t.Fatalf("clear left interactive mounted: %v %q", m.Interactive(), m.View())
	}
}

type mktxTestTickMsg struct{}
