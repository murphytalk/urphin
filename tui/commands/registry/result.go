package registry

import (
	tea "charm.land/bubbletea/v2"
	"github.com/evertras/bubble-table/table"
)

// TUIResult contains static content, an interactive table, or both.
type TUIResult struct {
	Content      string
	Table        *table.Model
	Interactive  InteractiveModel
	FollowupName string
	FollowupArgs map[string]string
}

// InteractiveModel is a model that can be interactively updated and viewed.
type InteractiveModel interface {
	Init() tea.Cmd
	Update(tea.Msg) (InteractiveModel, tea.Cmd)
	View() string
	SetSize(width, height int)
}

// InteractiveCloseMsg is sent when the user closes the interactive model (e.g. Esc).
type InteractiveCloseMsg struct{}

// InteractiveAlertMsg is sent to display a transient alert (info or error).
type InteractiveAlertMsg struct {
	IsError bool
	Text    string
}
