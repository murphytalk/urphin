package ui

import (
	"strings"

	"github.com/murphytalk/urphin/internal/theme"
	"github.com/murphytalk/urphin/tui/ui/textinput"
)

func newPopupInput(styles theme.Styles, width int, validator textinput.Validator) textinput.Model {
	input := textinput.New()
	input.SetStyles(textinput.DefaultStyles(styles))
	input.SetWidth(width)
	input.ShowSuggestions = true
	input.AutoCase = true
	input.SetValidator(validator)
	return input
}

func validatePopupChoice(raw string, choices []string) textinput.Validation {
	input := strings.TrimSpace(raw)
	if input == "" {
		return textinput.Validation{Status: textinput.StatusNone}
	}
	for _, choice := range choices {
		if strings.EqualFold(input, choice) || strings.HasPrefix(strings.ToUpper(choice), strings.ToUpper(input)) {
			return textinput.Validation{Status: textinput.StatusValid, Valid: input}
		}
	}
	return textinput.Validation{Status: textinput.StatusInvalid}
}

func refreshPopupSuggestions(input *textinput.Model, choices []string) {
	if input.FuzzyMatching {
		input.SetSuggestions(choices)
		return
	}
	query := strings.ToUpper(strings.TrimSpace(input.Value()))
	var suggestions []string
	for _, choice := range choices {
		if query != "" && strings.HasPrefix(strings.ToUpper(choice), query) {
			suggestions = append(suggestions, choice)
		}
	}
	input.SetSuggestions(suggestions)
}

func popupChoiceIndex(input string, choices []string) (index int, ambiguous bool) {
	index = -1
	if input == "" {
		return index, false
	}
	for i, choice := range choices {
		if input == choice {
			return i, false
		}
		if strings.EqualFold(input, choice) {
			ambiguous = index >= 0
			index = i
		}
	}
	return index, ambiguous
}
