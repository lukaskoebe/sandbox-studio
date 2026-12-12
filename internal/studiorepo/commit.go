package studiorepo

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strings"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
)

// Committers besides the teammate and Studio (docs/design/studio-repository.md#committers).
var (
	// Memory commits automatic memory: what extraction learned and what a dream tidied, one
	// commit per run.
	Memory = object.Signature{Name: "Studio Memory", Email: "memory@studio.internal"}
	// User stands for the user when the host has no git identity.
	User = object.Signature{Name: "Studio user", Email: "user@studio.internal"}
)

// CommitRequest is a commit Studio makes on main: for itself, for the user's edit in the UI,
// for a teammate's memory tool, or automatic memory.
type CommitRequest struct {
	// Files are the new contents by path; nil removes a file. Files that don't change are left
	// out of the commit.
	Files map[string][]byte
	// Author commits it.
	Author object.Signature
	// Message is the commit's message, Trailers its trailers ("Session", "abc") in order.
	Message  string
	Trailers [][2]string
	// Generated lets Studio's own files change: only Studio commits them.
	Generated bool
	// Memory checks memory files as memory: the teammate's memory lives in the repository.
	Memory bool
	// Settings checks the settings files as settings: the teammate's settings live in the
	// repository. Gated lets gated files change: the user's commit.
	Settings, Gated bool
	// Facts are what the checks compare with.
	Facts Facts
	// Environment commits to the environment's repository: its layout and checks.
	Environment bool
}

// Refused is a commit the checks refused, with what they found.
type Refused struct{ Diagnostics []Diagnostic }

func (r *Refused) Error() string {
	var lines []string
	for _, d := range r.Diagnostics {
		if d.Severity == Error {
			lines = append(lines, d.String())
		}
	}
	return "Studio repository: refused, " + strings.Join(lines, "; ")
}

// ErrMoved is main moving while a commit was made: the caller holds the repository's lock, so
// it is someone writing around it.
var ErrMoved = errors.New("main moved while Studio committed")

// CommitChecked commits req on top of main and moves main to it, after the checks a push gets
// (Check): every write Studio makes to a teammate's repository goes through here, so none
// bypasses them. Links to a file it removes are marked stale by a second commit, by Studio,
// that names the first (as a push with -o mark-stale gets), and marked links whose file is back
// lose their mark. It returns main's new tip, or zero when nothing changed; a refusal is a
// *Refused. setRef moves main from old to new (nil: go-git's check-and-set); the caller holds
// the repository's lock.
func CommitChecked(repo *git.Repository, req CommitRequest, setRef func(new, old plumbing.Hash) error) (plumbing.Hash, error) {
	name := plumbing.NewBranchReferenceName(Branch)
	ref, err := repo.Reference(name, false)
	if err != nil {
		return plumbing.ZeroHash, err
	}
	tip, err := repo.CommitObject(ref.Hash())
	if err != nil {
		return plumbing.ZeroHash, err
	}
	tree, err := tip.Tree()
	if err != nil {
		return plumbing.ZeroHash, err
	}
	var changes []Change
	files := map[string][]byte{}
	paths := make([]string, 0, len(req.Files))
	for p := range req.Files {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	for _, p := range paths {
		if !cleanPath(p) {
			return plumbing.ZeroHash, fmt.Errorf("studio repository: bad path %q", p)
		}
		content := req.Files[p]
		var old []byte
		if f, err := tree.File(p); err == nil {
			s, err := f.Contents()
			if err != nil {
				return plumbing.ZeroHash, err
			}
			old = []byte(s)
			if old == nil {
				old = []byte{}
			}
		}
		switch {
		case content == nil && old == nil:
			continue
		case content != nil && old != nil && bytes.Equal(content, old):
			continue
		}
		ch := Change{Path: p, Old: old, New: content, Deleted: content == nil, Size: int64(len(content))}
		changes = append(changes, ch)
		files[p] = content
	}
	if len(changes) == 0 {
		return plumbing.ZeroHash, nil
	}
	in := Input{Branch: Branch, Commits: []Commit{{Changes: changes}}, Final: changes, Tip: Overlay(TreeOf(tree), changes),
		MarkStale: true, Memory: req.Memory, Studio: true, Generated: req.Generated, Settings: req.Settings, Gated: req.Gated, Facts: req.Facts, Environment: req.Environment}
	if ds := Check(in); Errors(ds) > 0 {
		return plumbing.ZeroHash, &Refused{Diagnostics: ds}
	}
	msg := strings.TrimRight(req.Message, "\n")
	if len(req.Trailers) > 0 {
		msg += "\n"
		for _, t := range req.Trailers {
			msg += "\n" + t[0] + ": " + oneLineTrailer(t[1])
		}
	}
	h, err := CommitFiles(repo.Storer, tip.Hash, files, req.Author, msg)
	if err != nil {
		return plumbing.ZeroHash, err
	}
	// Links to what this commit removed, and marked links whose file is back.
	removed := map[string]string{}
	added := false
	for _, ch := range changes {
		if ch.Deleted {
			removed[ch.Path] = h.String()
		} else {
			added = true
		}
	}
	if len(removed) > 0 || added {
		c, err := repo.CommitObject(h)
		if err != nil {
			return plumbing.ZeroHash, err
		}
		t, err := c.Tree()
		if err != nil {
			return plumbing.ZeroHash, err
		}
		if marks := Relinks(TreeOf(t), removed); len(marks) > 0 {
			sig := Studio
			sig.When = req.Author.When
			m := "Take the stale marks off links whose files are back"
			if len(removed) > 0 {
				m = "Mark the links to removed files stale\n\nRemoved: " + strings.Join(sortedPaths(removed), ", ")
			}
			if h, err = CommitFiles(repo.Storer, h, marks, sig, m); err != nil {
				return plumbing.ZeroHash, err
			}
		}
	}
	if setRef == nil {
		setRef = func(new, _ plumbing.Hash) error {
			return repo.Storer.CheckAndSetReference(plumbing.NewHashReference(name, new), ref)
		}
	}
	if err := setRef(h, ref.Hash()); err != nil {
		return plumbing.ZeroHash, fmt.Errorf("%w: %w", ErrMoved, err)
	}
	return h, nil
}

// CommitFunc commits a CommitRequest on main of a repository the caller holds locked.
type CommitFunc func(CommitRequest) (plumbing.Hash, error)

func oneLineTrailer(s string) string { return strings.Join(strings.Fields(s), " ") }

func sortedPaths(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for p := range m {
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}
