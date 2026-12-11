package mcp

import (
	"context"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/untrusted"
)

// Notes on tools (docs/mcp.md#notes-on-tools): the user's note on a tool, such as "always
// create tickets in English", which Studio adds to the tool's description wherever an agent lists
// the server's tools: the harness's tools/list through Studio, and `studio mcp`. Every harness
// reads it, with no memory to look up. Only a person writes one: an agent may suggest one
// (`studio suggest tool-note`), which the user applies or declines, since a note an agent wrote
// itself would be an instruction a poisoned page could leave for every later session.

// MaxNote bounds a tool's note, in characters.
const MaxNote = 300

// notePrefix leads a note where Studio adds it to a tool's description.
const notePrefix = "Note from the user, through Studio: "

// CleanNote is a note as Studio keeps it: plain text on one line, without the characters a
// person can't see (internal/untrusted), at most MaxNote characters. An empty note clears it.
func CleanNote(note string) (string, error) {
	note, _ = untrusted.Text(note)
	note = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, note)
	note = strings.Join(strings.Fields(note), " ")
	if n := utf8.RuneCountInString(note); n > MaxNote {
		return "", invalid("a tool's note is at most %d characters; this one has %d", MaxNote, n)
	}
	return note, nil
}

// withNote is a tool's description as agents read it: the server's own, then the user's note.
func withNote(desc, note string) string {
	if note == "" {
		return desc
	}
	if strings.TrimSpace(desc) == "" {
		return notePrefix + note
	}
	return strings.TrimRight(desc, "\n ") + "\n\n" + notePrefix + note
}

// SetNote sets a tool's note as the user wrote it, from source (store.MCPNoteManual and the
// like), and tells open pages; an empty note clears it. The note is cleaned with CleanNote first.
func (s *Service) SetNote(ctx context.Context, m store.MCPServer, tool, note, source string) (string, error) {
	note, err := CleanNote(note)
	if err != nil {
		return "", err
	}
	if err := s.Store.SetMCPToolNote(ctx, m.ID, tool, note, source); err != nil {
		return "", err
	}
	s.publish(m.EnvironmentID, m.ID)
	return note, nil
}

// NoteChanged tells open pages that a tool's note of a server changed. Sessions stay: each
// tools/list reads the notes as they are.
func (s *Service) NoteChanged(envID, mcpID string) { s.publish(envID, mcpID) }

// noteForDenial checks a denied call's note the user keeps as the tool's note.
func noteForDenial(note string) (string, error) {
	clean, err := CleanNote(note)
	if err != nil {
		return "", fmt.Errorf("%w: keeping the note as the tool's: %v", ErrAction, err)
	}
	if clean == "" {
		return "", fmt.Errorf("%w: write a note to keep it as the tool's note", ErrAction)
	}
	return clean, nil
}
