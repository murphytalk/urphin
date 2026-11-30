package textinput

import (
	"errors"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestFuzzyMatchingSuggestions(t *testing.T) {
	for _, tc := range []struct {
		name       string
		fuzzy      bool
		query      string
		candidates []string
		want       []string
	}{
		{"default prefix only", false, "lt", []string{"Long Term", "lt portfolio"}, []string{"lt portfolio"}},
		{"ranked subsequences", true, "lt", []string{"Long Term", "Last", "lt portfolio", "Main", "lt second"}, []string{"lt portfolio", "lt second", "Last", "Long Term"}},
		{"case insensitive", true, "LT", []string{"Long Term", "lt portfolio"}, []string{"lt portfolio", "Long Term"}},
		{"unicode", true, "日株", []string{"日本株", "米国株", "日株"}, []string{"日株", "日本株"}},
		{"ordered characters", true, "tl", []string{"Long Term"}, []string{}},
		{"repeated characters", true, "ll", []string{"Long Term", "All"}, []string{"All"}},
		{"empty", true, "", []string{"Long Term"}, []string{}},
		{"no candidates", true, "lt", nil, []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := New()
			if m.FuzzyMatching {
				t.Fatal("fuzzy matching must default to off")
			}
			m.ShowSuggestions = true
			m.AutoCase = false
			m.FuzzyMatching = tc.fuzzy
			m.SetValue(tc.query)
			m.SetSuggestions(tc.candidates)
			if got := m.MatchedSuggestions(); !slices.Equal(got, tc.want) {
				t.Fatalf("matches = %q, want %q", got, tc.want)
			}
			if got := m.AvailableSuggestions(); !slices.Equal(got, tc.candidates) {
				t.Fatalf("matching changed the candidates: %q", got)
			}
		})
	}
}

func TestFuzzyMatchingPreviewAndAcceptance(t *testing.T) {
	for _, tc := range []struct{ query, candidate string }{
		{"lt", "Long Term"},
		{"term", "Long Term"},
		{"日株", "日本株"},
	} {
		t.Run(tc.query, func(t *testing.T) {
			m := New()
			m.Focus()
			m.ShowSuggestions = true
			m.FuzzyMatching = true
			m.AutoCase = false
			m.SetSuggestions([]string{tc.candidate})
			m = sendString(m, tc.query)
			if got := m.Value(); got != tc.query {
				t.Fatalf("recommending a match changed the input to %q", got)
			}
			if view := ansi.Strip(m.View()); !strings.Contains(view, tc.query+" → "+tc.candidate) {
				t.Fatalf("preview does not show the whole candidate: %q", view)
			}
			m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
			if m.Value() != tc.candidate || m.Position() != len([]rune(tc.candidate)) {
				t.Fatalf("Tab did not replace the query: %q at %d", m.Value(), m.Position())
			}
			m = sendString(m, "x")
			if m.CurrentSuggestion() != "" {
				t.Fatalf("unmatched input retained suggestion %q", m.CurrentSuggestion())
			}
		})
	}
}

func TestFuzzyMatchingCyclesAndRevalidates(t *testing.T) {
	m := New()
	m.Focus()
	m.ShowSuggestions = true
	m.FuzzyMatching = true
	m.SetSuggestions([]string{"Long Term", "Last"})
	m = sendString(m, "lt")
	if m.CurrentSuggestion() != "Last" {
		t.Fatalf("first suggestion = %q", m.CurrentSuggestion())
	}
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	if m.CurrentSuggestion() != "Long Term" {
		t.Fatalf("next suggestion = %q", m.CurrentSuggestion())
	}
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	if m.CurrentSuggestion() != "Last" {
		t.Fatalf("previous suggestion = %q", m.CurrentSuggestion())
	}
	wantErr := errors.New("accepted candidate")
	m.Validate = func(value string) error {
		if value == "Last" {
			return wantErr
		}
		return nil
	}
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	if m.Value() != "Last" || !errors.Is(m.Err, wantErr) {
		t.Fatalf("accepted candidate was not validated: %q, %v", m.Value(), m.Err)
	}
	m = sendString(m, "x")
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	if m.CurrentSuggestion() != "" {
		t.Fatal("cycling with no matches must leave the suggestion empty")
	}
}

func TestFuzzyMatchingPreviewFitsWidth(t *testing.T) {
	for _, width := range []int{3, 8, 20} {
		for _, candidate := range []string{"Long Term Portfolio", "lt portfolio", "日本株投資"} {
			m := New()
			m.Focus()
			m.ShowSuggestions = true
			m.FuzzyMatching = true
			m.SetWidth(width)
			query := "lt"
			if strings.HasPrefix(candidate, "日") {
				query = "日株"
			}
			m.SetValue(query)
			m.SetSuggestions([]string{candidate})
			for _, pos := range []int{0, len([]rune(query))} {
				m.SetCursor(pos)
				if view := m.View(); ansi.StringWidth(view) > ansi.StringWidth(m.Prompt)+width+1 {
					t.Fatalf("preview overflow at width %d, cursor %d: %q", width, pos, view)
				}
			}
		}
	}
}
