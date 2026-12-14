package gitreview

import (
	"bytes"
	"errors"
	"io"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/storer"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// signInChunk is how much of a file the scan for Claude Code's sign-in reads at a time; chunks
// overlap by signInOverlap, more than a token's length, so one across two chunks is found.
const (
	signInChunk   = 1 << 20
	signInOverlap = 512
)

// carriesClaudeSignIn reports whether a push's new objects hold something shaped like Claude
// Code's sign-in (agentproto.HasClaudeToken), in a file or a commit's or tag's message. A
// terminal-only teammate's sign-in stays in its computer, and a push is a way out of it: such a
// push is refused before it is staged for review.
func carriesClaudeSignIn(s storer.EncodedObjectStorer, objs []plumbing.Hash) (bool, error) {
	for _, h := range objs {
		o, err := s.EncodedObject(plumbing.AnyObject, h)
		if err != nil {
			return false, err
		}
		switch o.Type() {
		case plumbing.BlobObject:
			if found, err := readerCarries(o); found || err != nil {
				return found, err
			}
		case plumbing.CommitObject:
			c, err := object.DecodeCommit(s, o)
			if err != nil {
				return false, err
			}
			if agentproto.HasClaudeToken(c.Message) {
				return true, nil
			}
		case plumbing.TagObject:
			t, err := object.DecodeTag(s, o)
			if err != nil {
				return false, err
			}
			if agentproto.HasClaudeToken(t.Message) {
				return true, nil
			}
		}
	}
	return false, nil
}

// readerCarries scans a blob's content a chunk at a time.
func readerCarries(o plumbing.EncodedObject) (bool, error) {
	r, err := o.Reader()
	if err != nil {
		return false, err
	}
	defer r.Close()
	buf := make([]byte, 0, signInChunk+signInOverlap)
	chunk := make([]byte, signInChunk)
	for {
		n, err := io.ReadFull(r, chunk)
		buf = append(buf, chunk[:n]...)
		if bytes.Contains(buf, []byte("sk-ant-o")) && agentproto.HasClaudeToken(string(buf)) {
			return true, nil
		}
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if len(buf) > signInOverlap {
			buf = append(buf[:0], buf[len(buf)-signInOverlap:]...)
		}
	}
}
