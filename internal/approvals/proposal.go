package approvals

import (
	"strings"
	"time"
)

// ProposedChange is what the proposals have in common: an agent asks for a change to configuration,
// and the user applies or declines it (docs/design/gates-and-grants.md). A proposal is a patch
// to one declared object of the environment, named by its path in the environment file, and it
// is refused once that object changed after it was proposed. Each kind keeps its own card body,
// payload and way to apply; this is the frame around them.
type ProposedChange struct {
	// What names the object in a word or two: Network rule, Instructions, Schedule.
	What string `json:"what" doc:"What is changed, in a word or two: Network rule, Instructions, Schedule, MCP server, Tool policy, Shared memory"`
	// Verb says what the proposal does to Path.
	Verb string `json:"verb" enum:"adds,changes,removes" doc:"What it does to the object at path"`
	// Path is the object in the environment file, such as network.rules or
	// teammates.ada.instructions. Empty for what the file doesn't carry, such as memory.
	Path string `json:"path,omitempty" doc:"The object in the environment file that it changes, such as network.rules or teammates.ada.instructions. Absent for what the file doesn't carry"`
	// By and On say who proposed it: the teammate, and the sandbox it worked in.
	By string `json:"by,omitempty" doc:"The teammate that proposed it"`
	On string `json:"on,omitempty" doc:"The sandbox it was proposed from"`
	// Patch is the change as lines of the environment file, with the path's keys above it.
	Patch []PatchLine `json:"patch,omitempty" doc:"The change as lines of the environment file in YAML, under the keys of its path. Absent without a path"`
	// Stale says why the proposal can't be applied as it is: what it was proposed against
	// changed since. Empty while it can.
	Stale string `json:"stale,omitempty" doc:"Why it can't be applied as it is: what it was proposed against changed since. Absent while it can"`
	// ChangedAt is when the object last changed, where its kind knows: with Stale, after the
	// proposal.
	ChangedAt *time.Time `json:"changedAt,omitempty" doc:"When the object last changed, where Studio recorded it"`
	// Editable says the user may change what is proposed before applying it.
	Editable bool `json:"editable,omitempty" doc:"Whether the user can change what is proposed before applying it"`
	// Again says the user can ask the agent to propose it once more, against what is there now:
	// it came from a chat a note can go to.
	Again bool `json:"again,omitempty" doc:"Whether the agent can be asked to propose it again, against what is there now"`
}

// What a proposal does to the object at its path.
const (
	Adds    = "adds"
	Changes = "changes"
	Removes = "removes"
)

// PatchLine is one line of a proposal's patch.
type PatchLine struct {
	Op   string `json:"op" enum:"key,same,add,del,skip" doc:"key: a key of the path, above the change. same: an unchanged line. add, del: a line the change adds or removes. skip: unchanged lines left out"`
	Text string `json:"text"`
}

// Patch line kinds.
const (
	PatchKey  = "key"
	PatchSame = "same"
	PatchAdd  = "add"
	PatchDel  = "del"
	PatchSkip = "skip"
)

// patchContext is how many unchanged lines stay around a change, in an object too long to show
// whole (patchWhole lines).
const (
	patchContext = 3
	patchWhole   = 24
)

// maxPatchLines bounds a patch a card shows; a longer one ends with a skip.
const maxPatchLines = 80

// Patch writes the change from before to after, two YAML texts of the object at path, as lines
// of the environment file: the path's keys, each indented under the one before, then the
// object's lines with those that differ marked. An object of more than a screenful keeps only
// the lines around its changes.
// A path's last element that isn't a key of the file, such as a teammate's name, is written as
// a key all the same: the file is keyed by it.
func Patch(path, before, after string) []PatchLine { return patch(path, "", before, after) }

// PatchText is Patch for an object that is a text, such as a teammate's instructions: its
// lines stand under the path's last key as a block.
func PatchText(path, before, after string) []PatchLine { return patch(path, " |", before, after) }

func patch(path, block, before, after string) []PatchLine {
	var out []PatchLine
	indent := ""
	if path != "" {
		keys := strings.Split(path, ".")
		for i, key := range keys {
			text := indent + key + ":"
			if i == len(keys)-1 {
				text += block
			}
			out = append(out, PatchLine{Op: PatchKey, Text: text})
			indent += "  "
		}
	}
	a, b := lines(before), lines(after)
	body := diffLines(a, b)
	if len(body) > patchWhole {
		body = elide(body)
	}
	if len(body) > maxPatchLines {
		body = append(body[:maxPatchLines], PatchLine{Op: PatchSkip})
	}
	for _, l := range body {
		if l.Op != PatchSkip && l.Text != "" {
			l.Text = indent + l.Text
		}
		out = append(out, l)
	}
	return out
}

// lines splits a YAML text into its lines, without the newline at its end.
func lines(s string) []string {
	s = strings.TrimRight(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// diffLines is the shortest edit from a to b, line by line: removed lines before added ones.
func diffLines(a, b []string) []PatchLine {
	// The longest common subsequence, by the usual table. Objects are a few dozen lines.
	lcs := make([][]int, len(a)+1)
	for i := range lcs {
		lcs[i] = make([]int, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else {
				lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
			}
		}
	}
	var out []PatchLine
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		switch {
		case a[i] == b[j]:
			out = append(out, PatchLine{Op: PatchSame, Text: a[i]})
			i, j = i+1, j+1
		case lcs[i+1][j] >= lcs[i][j+1]:
			out = append(out, PatchLine{Op: PatchDel, Text: a[i]})
			i++
		default:
			out = append(out, PatchLine{Op: PatchAdd, Text: b[j]})
			j++
		}
	}
	for ; i < len(a); i++ {
		out = append(out, PatchLine{Op: PatchDel, Text: a[i]})
	}
	for ; j < len(b); j++ {
		out = append(out, PatchLine{Op: PatchAdd, Text: b[j]})
	}
	return out
}

// elide leaves out the unchanged lines more than patchContext away from a change, one skip
// line in their place. A text without a change keeps its first lines.
func elide(in []PatchLine) []PatchLine {
	keep := make([]bool, len(in))
	changed := false
	for i, l := range in {
		if l.Op == PatchSame {
			continue
		}
		changed = true
		for k := max(0, i-patchContext); k <= min(len(in)-1, i+patchContext); k++ {
			keep[k] = true
		}
	}
	if !changed {
		for i := range min(len(in), 2*patchContext) {
			keep[i] = true
		}
	}
	var out []PatchLine
	for i, l := range in {
		if keep[i] {
			out = append(out, l)
		} else if len(out) == 0 || out[len(out)-1].Op != PatchSkip {
			out = append(out, PatchLine{Op: PatchSkip})
		}
	}
	return out
}
