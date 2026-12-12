package studiorepo

import (
	"container/heap"
	"errors"
	"io"
	"regexp"
	"sort"
	"strings"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/storer"
	"github.com/go-git/go-git/v5/storage"
)

// What Studio's Files view of the repository reads: the tree and a file at a branch or commit,
// a file's or the repository's history, and the branches, wip/ ones included.

// ErrNotFound is a ref, commit or file the repository doesn't have.
var ErrNotFound = errors.New("not in the Studio repository")

// MaxListed is the most files List lists.
const MaxListed = 10000

// NotesRef keeps Studio's notes on commits: what a push was let past (-o skip=).
const NotesRef = plumbing.ReferenceName("refs/notes/studio")

var fullHash = regexp.MustCompile(`^[0-9a-f]{40}$`)

// Resolve finds the commit ref names: a branch ("" for main) or a full commit hash.
func Resolve(repo *git.Repository, ref string) (*object.Commit, error) {
	if ref == "" {
		ref = Branch
	}
	var h plumbing.Hash
	if fullHash.MatchString(ref) {
		h = plumbing.NewHash(ref)
	} else {
		name := plumbing.NewBranchReferenceName(ref)
		if name.Validate() != nil {
			return nil, ErrNotFound
		}
		r, err := repo.Reference(name, true)
		if err != nil {
			return nil, ErrNotFound
		}
		h = r.Hash()
	}
	c, err := repo.CommitObject(h)
	if err != nil {
		return nil, ErrNotFound
	}
	return c, nil
}

// RepoFileEntry is a file of the tree.
type RepoFileEntry struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
	// Kind is file, executable, link or submodule.
	Kind string `json:"kind" enum:"file,executable,link,submodule"`
}

// List lists the files of c's tree, out of s, at most MaxListed; truncated says there were more.
func List(s storer.EncodedObjectStorer, c *object.Commit) (files []RepoFileEntry, truncated bool, err error) {
	t, err := c.Tree()
	if err != nil {
		return nil, false, err
	}
	w := object.NewTreeWalker(t, true, nil)
	defer w.Close()
	files = []RepoFileEntry{}
	for {
		name, e, err := w.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, false, err
		}
		if e.Mode == filemode.Dir {
			continue
		}
		if len(files) == MaxListed {
			return files, true, nil
		}
		f := RepoFileEntry{Path: name, Kind: "file"}
		switch e.Mode {
		case filemode.Executable:
			f.Kind = "executable"
		case filemode.Symlink:
			f.Kind = "link"
		case filemode.Submodule:
			f.Kind = "submodule"
		}
		if f.Kind != "submodule" {
			f.Size, _ = ObjectSize(s, e.Hash)
		}
		files = append(files, f)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return files, false, nil
}

// ReadFile reads the file at p in c's tree: its contents when it is at most limit bytes, and
// its size either way.
func ReadFile(c *object.Commit, p string, limit int64) (content []byte, size int64, err error) {
	if !cleanPath(p) {
		return nil, 0, ErrNotFound
	}
	t, err := c.Tree()
	if err != nil {
		return nil, 0, err
	}
	e, err := t.FindEntry(p)
	if err != nil || e.Mode == filemode.Dir || e.Mode == filemode.Submodule {
		return nil, 0, ErrNotFound
	}
	f, err := t.TreeEntryFile(e)
	if err != nil {
		return nil, 0, err
	}
	if f.Size > limit {
		return nil, f.Size, nil
	}
	r, err := f.Reader()
	if err != nil {
		return nil, 0, err
	}
	defer r.Close()
	b, err := io.ReadAll(r)
	if b == nil {
		b = []byte{}
	}
	return b, f.Size, err
}

// CommitEntry is one commit of a history.
type CommitEntry struct {
	Hash        string    `json:"hash"`
	Subject     string    `json:"subject"`
	Body        string    `json:"body,omitempty"`
	AuthorName  string    `json:"authorName"`
	AuthorEmail string    `json:"authorEmail"`
	When        time.Time `json:"when"`
	Parents     int       `json:"parents"`
	// Chat is the chat its Chat: trailer names.
	Chat string `json:"chat,omitempty"`
	// Note is Studio's note on it: the checks a push was let past.
	Note string `json:"note,omitempty"`
}

// maxWalk bounds the commits a history walks to find a file's changes.
const maxWalk = 5000

// Log is the history from c, newest first: every commit, or with p the commits that change the
// file or folder p, at most limit of them after skipping skip.
func Log(repo *git.Repository, c *object.Commit, p string, skip, limit int) (out []CommitEntry, more bool, err error) {
	out = []CommitEntry{}
	notes := readNotes(repo.Storer)
	seen := map[plumbing.Hash]bool{c.Hash: true}
	q := &commitQueue{c}
	walked := 0
	for q.Len() > 0 && walked < maxWalk {
		c := heap.Pop(q).(*object.Commit)
		walked++
		for _, h := range c.ParentHashes {
			if seen[h] {
				continue
			}
			seen[h] = true
			if pc, err := repo.CommitObject(h); err == nil {
				heap.Push(q, pc)
			}
		}
		if p != "" {
			ok, err := changes(repo, c, p)
			if err != nil {
				return nil, false, err
			}
			if !ok {
				continue
			}
		}
		if skip > 0 {
			skip--
			continue
		}
		if len(out) == limit {
			return out, true, nil
		}
		out = append(out, logEntry(c, notes))
	}
	return out, false, nil
}

func logEntry(c *object.Commit, notes map[string]string) CommitEntry {
	subject, body, _ := strings.Cut(strings.TrimSpace(c.Message), "\n")
	return CommitEntry{Hash: c.Hash.String(), Subject: subject, Body: strings.TrimSpace(body),
		AuthorName: c.Author.Name, AuthorEmail: c.Author.Email, When: c.Author.When,
		Parents: len(c.ParentHashes), Chat: Trailer(c.Message, "Chat"), Note: notes[c.Hash.String()]}
}

// changes reports whether c changes p against each of its parents, as git log's history
// simplification has it: a merge that takes p from one parent as it was doesn't.
func changes(repo *git.Repository, c *object.Commit, p string) (bool, error) {
	at := func(c *object.Commit) (plumbing.Hash, error) {
		t, err := c.Tree()
		if err != nil {
			return plumbing.ZeroHash, err
		}
		e, err := t.FindEntry(p)
		if err != nil {
			return plumbing.ZeroHash, nil
		}
		return e.Hash, nil
	}
	mine, err := at(c)
	if err != nil {
		return false, err
	}
	if len(c.ParentHashes) == 0 {
		return !mine.IsZero(), nil
	}
	for _, h := range c.ParentHashes {
		pc, err := repo.CommitObject(h)
		if err != nil {
			return false, err
		}
		theirs, err := at(pc)
		if err != nil {
			return false, err
		}
		if theirs == mine {
			return false, nil
		}
	}
	return true, nil
}

var trailerLine = regexp.MustCompile(`(?m)^([A-Za-z][A-Za-z0-9-]*):[ \t]*(\S.*?)[ \t]*$`)

// Trailer is the last value of the trailer key in a commit message's last paragraph.
func Trailer(message, key string) string {
	msg := strings.TrimSpace(message)
	i := strings.LastIndex(msg, "\n\n")
	if i < 0 {
		return ""
	}
	v := ""
	for _, m := range trailerLine.FindAllStringSubmatch(msg[i+2:], -1) {
		if strings.EqualFold(m[1], key) {
			v = m[2]
		}
	}
	return v
}

// BranchEntry is a branch and its last commit.
type BranchEntry struct {
	Name string      `json:"name"`
	Tip  CommitEntry `json:"tip"`
	// Chat is the chat a wip/<chat> branch keeps the unpushed work of; none for
	// wip/session-<id>, a session started by hand.
	Chat string `json:"chat,omitempty"`
	// Ahead counts its commits main doesn't have, at most 100.
	Ahead int `json:"ahead"`
}

// WipPrefix starts the branches the guest saves a turn's unpushed work to.
const WipPrefix = "wip/"

// WipSessionPrefix starts the wip/ branch of a session started by hand, wip/session-<id>.
const WipSessionPrefix = "session-"

// Branches lists the repository's branches, main first, then by their last commit, newest first.
func Branches(repo *git.Repository) ([]BranchEntry, error) {
	refs, err := repo.References()
	if err != nil {
		return nil, err
	}
	defer refs.Close()
	notes := readNotes(repo.Storer)
	var main plumbing.Hash
	if r, err := repo.Reference(plumbing.NewBranchReferenceName(Branch), true); err == nil {
		main = r.Hash()
	}
	out := []BranchEntry{}
	err = refs.ForEach(func(r *plumbing.Reference) error {
		if !r.Name().IsBranch() || r.Type() != plumbing.HashReference {
			return nil
		}
		c, err := repo.CommitObject(r.Hash())
		if err != nil {
			return nil
		}
		b := BranchEntry{Name: r.Name().Short(), Tip: logEntry(c, notes)}
		// wip/session-<id> is a session started by hand, which no chat holds.
		if chat, ok := strings.CutPrefix(b.Name, WipPrefix); ok && !strings.HasPrefix(chat, WipSessionPrefix) {
			b.Chat = chat
		}
		if b.Name != Branch && !main.IsZero() {
			if ahead, err := newCommits(repo, r.Hash(), []plumbing.Hash{main}); err == nil {
				b.Ahead = min(len(ahead), 100)
			} else {
				b.Ahead = 100
			}
		}
		out = append(out, b)
		return nil
	})
	sort.SliceStable(out, func(i, j int) bool {
		if (out[i].Name == Branch) != (out[j].Name == Branch) {
			return out[i].Name == Branch
		}
		return out[i].Tip.When.After(out[j].Tip.When)
	})
	return out, err
}

// readNotes reads Studio's notes, by the hash of the commit each is on.
func readNotes(s storage.Storer) map[string]string {
	out := map[string]string{}
	r, err := s.Reference(NotesRef)
	if err != nil {
		return out
	}
	c, err := object.GetCommit(s, r.Hash())
	if err != nil {
		return out
	}
	t, err := c.Tree()
	if err != nil {
		return out
	}
	_ = t.Files().ForEach(func(f *object.File) error {
		name := strings.ReplaceAll(f.Name, "/", "")
		if fullHash.MatchString(name) && f.Size <= 64<<10 {
			if s, err := f.Contents(); err == nil {
				out[name] = strings.TrimSpace(s)
			}
		}
		return nil
	})
	return out
}

// Notes writes notes on commits (commit → text) as sig, in NotesRef as git notes keeps them,
// and returns the notes ref's new commit and its old value, for the caller to set once the
// objects are in place.
func Notes(s storage.Storer, notes map[plumbing.Hash]string, sig object.Signature) (plumbing.Hash, *plumbing.Reference, error) {
	var parent plumbing.Hash
	old, err := s.Reference(NotesRef)
	if err == nil {
		parent = old.Hash()
	} else {
		old = nil
	}
	files := map[string][]byte{}
	var short []string
	for c, text := range notes {
		files[c.String()] = []byte(strings.TrimSpace(text) + "\n")
		short = append(short, c.String()[:7])
	}
	sort.Strings(short)
	h, err := CommitFiles(s, parent, files, sig, "Notes added by Studio on "+strings.Join(short, ", "))
	return h, old, err
}
