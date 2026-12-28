package claudeacp

import (
	"bytes"
	"encoding/json"
	"strings"
)

// SubagentProgress is what a subagent wrote and did so far, from its transcript, which Claude
// Code keeps as one JSON message per line: its messages, a line per tool call named as a chat
// names it, and the first line of a call's error.
func SubagentProgress(transcript []byte) string {
	var out strings.Builder
	for line := range bytes.Lines(transcript) {
		var m struct {
			Type    string `json:"type"`
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &m) != nil || m.Type != "assistant" && m.Type != "user" {
			continue
		}
		var blocks []contentBlock
		if json.Unmarshal(m.Message.Content, &blocks) != nil {
			continue // the prompt, or a note of Claude Code's own, as one text
		}
		for _, b := range blocks {
			switch {
			case m.Type == "assistant" && b.Type == "text" && strings.TrimSpace(b.Text) != "":
				out.WriteString("\n" + strings.TrimSpace(b.Text) + "\n\n")
			case m.Type == "assistant" && b.Type == "tool_use":
				title, _, _ := toolCall(b.Name, b.Input)
				out.WriteString("› " + title + "\n")
			case b.Type == "tool_result" && b.IsError:
				out.WriteString("  " + titled("failed:", resultText(b.Content), "failed") + "\n")
			}
		}
	}
	return strings.TrimLeft(strings.ReplaceAll(out.String(), "\n\n\n", "\n\n"), "\n")
}
