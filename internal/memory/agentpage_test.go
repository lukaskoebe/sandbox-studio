package memory

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// memory_get gives the newest timeline entries and the start of a long compiled truth, and says
// where the rest is.
func TestPageForAgent(t *testing.T) {
	p := Page{Slug: "project/webshop", Scope: SharedScope, Compiled: strings.Repeat("c", AgentCompiledBytes+10)}
	for i := range AgentTimelineEntries + 4 {
		p.Timeline = append(p.Timeline, TimelineEntry{ID: string(rune('a' + i)), At: time.Unix(int64(i), 0)})
	}
	got := p.ForAgent()
	if len(got.Timeline) != AgentTimelineEntries || got.Timeline[0].ID != p.Timeline[4].ID || got.OlderEntries != 4 ||
		!strings.Contains(got.Note, "4 older timeline entries not shown; ~/memory/shared/pages/project/webshop.md") {
		t.Fatalf("timeline: %d entries, first %s, older %d, note %q", len(got.Timeline), got.Timeline[0].ID, got.OlderEntries, got.Note)
	}
	if !strings.HasSuffix(got.Compiled, "…(truncated, 10 more characters; ~/memory/shared/pages/project/webshop.md has it whole)") {
		t.Fatalf("compiled: %q", got.Compiled[len(got.Compiled)-80:])
	}
	// A short page is as it was, without a note, and its fields stay at the top of the JSON.
	short := Page{Slug: "topic/deploys", Scope: "teammate:x", Compiled: "ok", Timeline: p.Timeline[:2]}
	b, _ := json.Marshal(short.ForAgent())
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	if m["slug"] != "topic/deploys" || m["compiled"] != "ok" || m["note"] != nil || len(m["timeline"].([]any)) != 2 {
		t.Fatalf("short: %s", b)
	}
}
