package registry

import "github.com/evertras/bubble-table/table"

// TUIResult contains static content, an interactive table, or both.
type TUIResult struct {
	Content      string
	Table        *table.Model
	FollowupName string
	FollowupArgs map[string]string
}
