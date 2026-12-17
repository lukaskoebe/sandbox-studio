package harness

import (
	"slices"

	"github.com/lukaskoebe/sandbox-studio/internal/teammates"
)

// Efforts are the thinking levels a teammate or a chat can ask for, from the shortest
// (docs/teammates.md#thinking-level).
var Efforts = []string{"low", "medium", "high", "xhigh", "max"}

// EffortOption is the config option a chat's agent of h takes a thinking level with
// (session/set_config_option), and how it names the model's own default: "" when it has no name
// for that, as Codex, whose session goes back to it only by starting again.
func EffortOption(h Harness) (id, def string) {
	if h.Name() == teammates.HarnessCodex {
		return "reasoning_effort", ""
	}
	return "effort", "default"
}

// EffortsFrom are the levels to try for effort in order: itself and the lower ones, as a model
// may lack the highest.
func EffortsFrom(effort string) []string {
	i := slices.Index(Efforts, effort)
	out := slices.Clone(Efforts[:i+1])
	slices.Reverse(out)
	return out
}
