package memory

import (
	"fmt"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// What memory_get gives an agent of a page. Its answer stays in the agent's context for the rest
// of the session, and a page collects timeline entries for as long as its project lasts.
const (
	// AgentTimelineEntries is the most timeline entries memory_get gives, the newest. The
	// compiled truth on top says what holds now; the timeline is how it got there.
	AgentTimelineEntries = 30
	// AgentCompiledBytes is the most of a page's compiled truth memory_get gives. memory_page
	// writes at most 8000 characters of it; a page the user wrote may hold more.
	AgentCompiledBytes = 12 << 10
)

// AgentPage is a page as memory_get gives it to an agent (ForAgent): the newest timeline
// entries, the compiled truth clipped, and where the whole page is.
type AgentPage struct {
	Page
	OlderEntries int    `json:"olderEntries,omitempty"`
	Note         string `json:"note,omitempty"`
}

// ForAgent is p as memory_get gives it: at most AgentTimelineEntries of its timeline, the
// newest, and AgentCompiledBytes of its compiled truth. The note says what was left out and
// that the page's file in ~/memory has it all.
func (p Page) ForAgent() AgentPage {
	file := "~/memory/pages/" + p.Slug + ".md"
	if p.Scope == SharedScope {
		file = "~/memory/shared/pages/" + p.Slug + ".md"
	}
	return p.forAgent(file)
}

// ForAgentInRepo is ForAgent for a teammate whose memory lives in its Studio repository, where
// the page's file is ~/studio/memory/<slug>.md.
func (p Page) ForAgentInRepo() AgentPage {
	file := "~/" + agentproto.StudioDir + "/memory/" + p.Slug + ".md"
	if p.Scope == SharedScope {
		file = "~/" + agentproto.StudioDir + "/memory/shared/" + p.Slug + ".md"
	}
	return p.forAgent(file)
}

func (p Page) forAgent(file string) AgentPage {
	out := AgentPage{Page: p}
	out.Compiled = agentproto.ClipText(p.Compiled, AgentCompiledBytes, file+" has it whole")
	if n := len(p.Timeline) - AgentTimelineEntries; n > 0 {
		out.Timeline = p.Timeline[n:]
		out.OlderEntries = n
		out.Note = fmt.Sprintf("%d older timeline entries not shown; %s has them all.", n, file)
	}
	return out
}
