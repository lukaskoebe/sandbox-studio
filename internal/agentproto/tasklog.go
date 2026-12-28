package agentproto

// KindTaskLog (host → guest) reads the output of a background task of a chat's harness, such as
// a command Claude Code runs in the background: the host writes a TaskLogRequest line, and the
// guest replies with one TaskLog line. The guest finds the file by the IDs alone, in the folders
// the harness keeps such files in, and takes no path from the host or the agent.
const KindTaskLog = "task-log"

// TaskLogRequest names a background task by the harness's IDs.
type TaskLogRequest struct {
	Harness string `json:"harness"`
	Session string `json:"session"`
	Task    string `json:"task"`
}

// TaskLog is the end of a background task's output, at most MaxJobLog bytes, as plain text.
type TaskLog struct {
	Output string `json:"output"`
	// Subagent says the task is a subagent: Output is its messages and the tools it ran.
	Subagent bool `json:"subagent,omitempty"`
	// Cut says Output leaves out what came before.
	Cut bool `json:"cut,omitempty"`
	// Missing says the harness keeps no output of the task that the guest knows of.
	Missing bool `json:"missing,omitempty"`
}
