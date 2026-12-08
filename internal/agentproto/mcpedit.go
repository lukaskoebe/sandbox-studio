package agentproto

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

// ArgChange is a change the user made to an MCP call's arguments on its card before it ran
// (docs/mcp.md#editing-a-call): what the agent hears of an edited call, in approval_status
// and `studio mcp`'s answer, and what the card shows.
type ArgChange struct {
	Op     string          `json:"op" enum:"replace,add,remove"`
	Path   string          `json:"path" doc:"A JSON Pointer into the arguments, as /title or /labels/1"`
	Before json.RawMessage `json:"before,omitempty" doc:"The value the agent gave; absent for an add"`
	After  json.RawMessage `json:"after,omitempty" doc:"The value the call ran with; absent for a remove"`
}

// String says the change in one line, as /title: "Fix login" → "Fix the login", a long value
// cut.
func (c ArgChange) String() string {
	switch c.Op {
	case "add":
		return fmt.Sprintf("%s: added %s", c.Path, shortJSON(c.After))
	case "remove":
		return fmt.Sprintf("%s: removed (was %s)", c.Path, shortJSON(c.Before))
	}
	return fmt.Sprintf("%s: %s → %s", c.Path, shortJSON(c.Before), shortJSON(c.After))
}

// shortJSON is a value as JSON, cut to 200 characters.
func shortJSON(raw json.RawMessage) string {
	s := strings.TrimSpace(string(raw))
	if s == "" {
		return "nothing"
	}
	if utf8.RuneCountInString(s) <= 200 {
		return s
	}
	return string([]rune(s)[:200]) + "…"
}
