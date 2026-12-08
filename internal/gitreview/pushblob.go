package gitreview

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// ErrNotShown is a version of a file that is too large or not text to show.
var ErrNotShown = errors.New("the file can't be shown")

// notShown says why a version isn't shown, as ErrNotShown.
type notShown string

func (e notShown) Error() string        { return string(e) }
func (e notShown) Is(target error) bool { return target == ErrNotShown }

// PushBlob reads one version of a file that a push review's diffs show, by the object ID
// their index lines name, from the push's staging repository: for a diff to show the lines
// between its hunks. Only the versions the review's diff names, or one of the commits it
// lists changes, are read, and only text of at most Limits.MaxBlob bytes.
func (s *Service) PushBlob(ctx context.Context, envID, approvalID, id string) ([]byte, error) {
	s.httpClient() // the limits
	if len(id) != 40 || !agentproto.IsObjectID(id) {
		return nil, fmt.Errorf("the push has no file %s: %w", id, store.ErrNotFound)
	}
	rv, err := s.reviewOf(ctx, envID, approvalID)
	if err != nil {
		return nil, err
	}
	r, _, unlock, err := s.openPush(ctx, envID, approvalID)
	if err != nil {
		return nil, err
	}
	defer unlock()
	h := plumbing.NewHash(id)
	if !diffNames(rv.Diff, id) && !commitsChange(ctx, r, rv.Commits, h) {
		return nil, fmt.Errorf("the push has no file %s: %w", id, store.ErrNotFound)
	}
	b, err := r.BlobObject(h)
	if errors.Is(err, plumbing.ErrObjectNotFound) {
		return nil, fmt.Errorf("the file is no longer kept: %w", store.ErrNotFound)
	}
	if err != nil {
		return nil, err
	}
	if b.Size > s.Limits.MaxBlob {
		return nil, notShown(fmt.Sprintf("the file is larger than %d KiB", s.Limits.MaxBlob>>10))
	}
	rd, err := b.Reader()
	if err != nil {
		return nil, err
	}
	defer rd.Close()
	data, err := io.ReadAll(io.LimitReader(rd, s.Limits.MaxBlob+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > s.Limits.MaxBlob {
		return nil, notShown(fmt.Sprintf("the file is larger than %d KiB", s.Limits.MaxBlob>>10))
	}
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		return nil, notShown("the file isn't text")
	}
	return data, nil
}

// diffNames reports whether a diff's index lines name object id on either side.
func diffNames(diff, id string) bool {
	sc := bufio.NewScanner(strings.NewReader(diff))
	sc.Buffer(make([]byte, 0, 64<<10), len(diff)+1)
	for sc.Scan() {
		line, ok := strings.CutPrefix(sc.Text(), "index ")
		if !ok {
			continue
		}
		ids, _, _ := strings.Cut(line, " ")
		from, to, _ := strings.Cut(ids, "..")
		if from == id || to == id {
			return true
		}
	}
	return false
}

// commitsChange reports whether one of commits changes a file to or from blob h, against
// its first parent as CommitDiff shows it. It reads folders only.
func commitsChange(ctx context.Context, r *git.Repository, commits []Commit, h plumbing.Hash) bool {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for _, cm := range commits {
		c, err := r.CommitObject(plumbing.NewHash(cm.SHA))
		if err != nil {
			continue
		}
		to, err := c.Tree()
		if err != nil {
			continue
		}
		from := &object.Tree{}
		if c.NumParents() > 0 {
			parent, err := c.Parent(0)
			if err != nil {
				continue
			}
			if from, err = parent.Tree(); err != nil {
				continue
			}
		}
		blobs, err := changedBlobs(ctx, from, to)
		if err == nil && slices.Contains(blobs, h) {
			return true
		}
	}
	return false
}
