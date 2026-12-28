package agentproto

import (
	"strings"
	"unicode"
)

// PortNamesFile is where `studio preview name` keeps what the agent calls its ports, under the
// home, a PortNames as JSON. The guest agent puts the names in its answer to KindPorts.
const PortNamesFile = ".local/state/studio-agent/ports.json"

// MaxPortNamesFile bounds the file, and MaxPortName a name's characters.
const (
	MaxPortNamesFile = 64 << 10
	MaxPortName      = 40
)

// PortNames are names of ports, by the port.
type PortNames struct {
	Names map[int]string `json:"names,omitempty"`
	// Jobs are the names of jobs started with --port, for a port without a name of its own.
	Jobs map[int]string `json:"jobs,omitempty"`
}

// Of is the name of a port, or "".
func (n PortNames) Of(port int) string {
	if name := CleanPortName(n.Names[port]); name != "" {
		return name
	}
	return CleanPortName(n.Jobs[port])
}

// CleanPortName is a name in one line of visible characters, cut to MaxPortName.
func CleanPortName(name string) string {
	name = strings.Join(strings.FieldsFunc(name, func(r rune) bool { return unicode.IsSpace(r) || !unicode.IsPrint(r) }), " ")
	if r := []rune(name); len(r) > MaxPortName {
		name = strings.TrimSpace(string(r[:MaxPortName-1])) + "…"
	}
	return name
}
