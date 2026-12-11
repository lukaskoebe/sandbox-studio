// Package logring keeps the last lines of Studio's log in memory, for a diagnostics report
// (Settings → Diagnostics). Studio logs to stderr, which a service manager may keep in its
// journal, or to a file on Windows; the ring holds the same lines whichever it is.
package logring

import (
	"bytes"
	"sync"
)

// maxLine is the longest line kept; a longer one is cut there.
const maxLine = 4 << 10

// Ring is an io.Writer that keeps the last lines written to it. It is safe for concurrent use.
type Ring struct {
	mu    sync.Mutex
	lines []string
	next  int  // where the next line goes once full
	full  bool // every slot holds a line
	part  []byte
}

// New is a ring of the last n lines.
func New(n int) *Ring {
	if n < 1 {
		n = 1
	}
	return &Ring{lines: make([]string, n)}
}

// Write keeps the complete lines in p; a line without its newline waits for the rest.
func (r *Ring) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rest := p
	for len(rest) > 0 {
		i := bytes.IndexByte(rest, '\n')
		if i < 0 {
			r.part = append(r.part, rest...)
			if len(r.part) > maxLine {
				r.part = r.part[:maxLine]
			}
			break
		}
		line := append(r.part, rest[:i]...)
		r.part = nil
		if len(line) > maxLine {
			line = line[:maxLine]
		}
		r.add(string(line))
		rest = rest[i+1:]
	}
	return len(p), nil
}

func (r *Ring) add(line string) {
	r.lines[r.next] = line
	r.next++
	if r.next == len(r.lines) {
		r.next, r.full = 0, true
	}
}

// Lines are the last n lines kept, oldest first; n ≤ 0 is all of them.
func (r *Ring) Lines(n int) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	if r.full {
		out = append(out, r.lines[r.next:]...)
	}
	out = append(out, r.lines[:r.next]...)
	if n > 0 && len(out) > n {
		out = out[len(out)-n:]
	}
	return out
}
