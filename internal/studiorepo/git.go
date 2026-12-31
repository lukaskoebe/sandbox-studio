package studiorepo

import (
	"container/heap"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"sort"
	"strings"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
)

// MaxCommits is the most new commits one push may bring.
const MaxCommits = 500

// ErrNoStudioRepo is a teammate without a Studio repository (gitreview's, which keeps them;
// defined here so that the packages gitreview imports can tell it too).
var ErrNoStudioRepo = errors.New("the teammate has no Studio repository; turn it on in the teammate's settings")

// ErrTooManyCommits refuses a push with more than MaxCommits new commits.
var ErrTooManyCommits = fmt.Errorf("a push brings at most %d new commits", MaxCommits)

// MaxRead is the most file contents the checks of one push read. A pack of 100 MiB can hold
// far more once unpacked; past this the push is refused rather than read.
const MaxRead = 64 << 20

// ErrTooMuchToRead refuses a push whose changed files add up to more than MaxRead.
var ErrTooMuchToRead = fmt.Errorf("the push changes more than %d MiB of files", MaxRead>>20)

// budget is what's left of MaxRead.
type budget struct{ left int64 }

// PushInput reads what a push to branch brings, from old (zero for a new branch) to new, out of
// repo, which has the pushed objects: every new commit's changes against its first parent, the
// net change, which the class rules check too, and the tree it leaves. A commit is new when neither old
// nor any of known can reach it: for a new branch the tips of the other branches, for one that is
// there main's, whose commits it may take in at any time, by Studio and the user among them, and
// none for main itself, as whatever enters main is checked by its rules.
func PushInput(repo *git.Repository, branch string, old, new plumbing.Hash, known []plumbing.Hash) (Input, error) {
	in := Input{Branch: branch}
	boundary := known
	if !old.IsZero() {
		boundary = append([]plumbing.Hash{old}, known...)
	}
	commits, err := newCommits(repo, new, boundary)
	if err != nil {
		return in, err
	}
	b := &budget{left: MaxRead}
	if err := in.addCommits(commits, b); err != nil {
		return in, err
	}
	tip, err := repo.CommitObject(new)
	if err != nil {
		return in, err
	}
	tipTree, err := tip.Tree()
	if err != nil {
		return in, err
	}
	in.Tip = TreeOf(tipTree)
	// A new branch's net change starts where it forks: the first new commit's parent.
	from := old
	switch {
	case !old.IsZero():
	case len(commits) == 0:
		from = new
	case len(commits[0].ParentHashes) > 0:
		from = commits[0].ParentHashes[0]
	}
	var base *object.Tree
	if !from.IsZero() {
		c, err := repo.CommitObject(from)
		if err != nil {
			return in, err
		}
		if base, err = c.Tree(); err != nil {
			return in, err
		}
	}
	if in.Final, err = treeChanges(base, tipTree, b); err != nil || old.IsZero() {
		return in, err
	}
	for _, h := range known {
		if err := in.leaveOutKnown(repo, tip, tipTree, h); err != nil {
			return in, err
		}
	}
	return in, nil
}

// leaveOutKnown takes out of the net change what tree, the push's result, has just as the known
// commit h did where the push last took it in: those changes were checked on their way there.
func (in *Input) leaveOutKnown(repo *git.Repository, pushed *object.Commit, tree *object.Tree, h plumbing.Hash) error {
	c, err := repo.CommitObject(h)
	if err != nil {
		return err
	}
	bases, err := pushed.MergeBase(c)
	if err != nil {
		return err
	}
	for _, base := range bases {
		there, err := base.Tree()
		if err != nil {
			return err
		}
		in.Final = slices.DeleteFunc(in.Final, func(ch Change) bool {
			a, aerr := tree.FindEntry(ch.Path)
			b, berr := there.FindEntry(ch.Path)
			if aerr != nil || berr != nil {
				return ch.Deleted && missing(aerr) && missing(berr)
			}
			return a.Hash == b.Hash && a.Mode == b.Mode
		})
	}
	return nil
}

func missing(err error) bool {
	return errors.Is(err, object.ErrEntryNotFound) || errors.Is(err, object.ErrDirectoryNotFound)
}

// addCommits reads each commit's changes against its first parent into in.
func (in *Input) addCommits(commits []*object.Commit, b *budget) error {
	for _, c := range commits {
		changes, err := commitChanges(c, b)
		if err != nil {
			return err
		}
		in.Commits = append(in.Commits, Commit{ID: c.Hash.String()[:10], Changes: changes,
			AuthorName: c.Author.Name, AuthorEmail: c.Author.Email, CommitterEmail: c.Committer.Email})
	}
	return nil
}

// newCommits are the commits new reaches and none of boundary does, oldest first. Like git's
// merge-base walk it goes back newest first from both sides, painting what the boundary
// reaches, and stops when everything left to walk is the boundary's: it reads only the commits
// near the tips, not the whole history.
func newCommits(repo *git.Repository, new plumbing.Hash, boundary []plumbing.Hash) ([]*object.Commit, error) {
	const (
		isNew = 1
		isOld = 2
	)
	flags := map[plumbing.Hash]uint8{}
	q := &commitQueue{}
	push := func(c *object.Commit, f uint8) {
		if flags[c.Hash]|f == flags[c.Hash] {
			return
		}
		flags[c.Hash] |= f
		heap.Push(q, c)
	}
	tip, err := repo.CommitObject(new)
	if err != nil {
		return nil, err
	}
	push(tip, isNew)
	for _, h := range boundary {
		if c, err := repo.CommitObject(h); err == nil {
			push(c, isOld)
		}
	}
	interesting := func() bool {
		for _, c := range *q {
			if flags[c.Hash] == isNew {
				return true
			}
		}
		return false
	}
	var out []*object.Commit
	for q.Len() > 0 && interesting() {
		c := heap.Pop(q).(*object.Commit)
		f := flags[c.Hash]
		if f == isNew {
			out = append(out, c)
			if len(out) > MaxCommits {
				return nil, ErrTooManyCommits
			}
		}
		for _, h := range c.ParentHashes {
			p, err := repo.CommitObject(h)
			if err != nil {
				return nil, fmt.Errorf("commit %s: parent %s: %w", c.Hash, h, err)
			}
			push(p, f)
		}
	}
	// What the boundary reaches is painted on a little further: a commit taken as new because
	// it was walked before the boundary's paint got to it, as among commits of one second, or
	// behind a skewed clock, is old after all. The walk goes on through the commits up to an
	// hour older than the oldest one taken as new, not the whole history.
	if len(out) > 0 {
		oldest := out[0].Committer.When
		for _, c := range out {
			if c.Committer.When.Before(oldest) {
				oldest = c.Committer.When
			}
		}
		for walked := 0; q.Len() > 0 && walked < 10*MaxCommits; walked++ {
			if (*q)[0].Committer.When.Before(oldest.Add(-time.Hour)) {
				break
			}
			c := heap.Pop(q).(*object.Commit)
			for _, h := range c.ParentHashes {
				p, err := repo.CommitObject(h)
				if err != nil {
					return nil, fmt.Errorf("commit %s: parent %s: %w", c.Hash, h, err)
				}
				push(p, flags[c.Hash])
			}
		}
	}
	out = slices.DeleteFunc(out, func(c *object.Commit) bool { return flags[c.Hash]&isOld != 0 })
	slices.Reverse(out)
	return out, nil
}

// commitQueue is a max-heap of commits by committer time.
type commitQueue []*object.Commit

func (q commitQueue) Len() int           { return len(q) }
func (q commitQueue) Less(i, j int) bool { return q[i].Committer.When.After(q[j].Committer.When) }
func (q commitQueue) Swap(i, j int)      { q[i], q[j] = q[j], q[i] }
func (q *commitQueue) Push(x any)        { *q = append(*q, x.(*object.Commit)) }
func (q *commitQueue) Pop() any {
	old := *q
	c := old[len(old)-1]
	*q = old[:len(old)-1]
	return c
}

// commitChanges are what c changes against its first parent. A merge commit's are only what
// differs from every parent. That a change matches another parent proves nothing by itself, as
// that parent may be any old commit: the net change of the push (Input.Final), which the same
// rules check, is what holds a merge to them.
func commitChanges(c *object.Commit, b *budget) ([]Change, error) {
	tree, err := c.Tree()
	if err != nil {
		return nil, err
	}
	var parents []*object.Tree
	iter := c.Parents()
	defer iter.Close()
	for {
		p, err := iter.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		t, err := p.Tree()
		if err != nil {
			return nil, err
		}
		parents = append(parents, t)
	}
	var first *object.Tree
	if len(parents) > 0 {
		first = parents[0]
	}
	changes, err := treeChanges(first, tree, b)
	if err != nil || len(parents) < 2 {
		return changes, err
	}
	return slices.DeleteFunc(changes, func(ch Change) bool {
		e, err := tree.FindEntry(ch.Path)
		for _, p := range parents[1:] {
			pe, perr := p.FindEntry(ch.Path)
			switch {
			case err != nil && perr != nil:
				return true // removed here and absent there
			case err == nil && perr == nil && e.Hash == pe.Hash && e.Mode == pe.Mode:
				return true
			}
		}
		return false
	}), nil
}

// treeChanges are the files that differ from a (nil for none) to b, with their contents. A file
// too large to read, or a link, can be opened (Change.Open) for the secret scan.
func treeChanges(a, b *object.Tree, left *budget) ([]Change, error) {
	if a == nil {
		a = &object.Tree{}
	}
	diff, err := object.DiffTree(a, b)
	if err != nil {
		return nil, err
	}
	var out []Change
	for _, d := range diff {
		ch := Change{Path: d.To.Name}
		if ch.Path == "" {
			ch.Path, ch.Deleted = d.From.Name, true
		}
		if d.From.Name != "" {
			if ch.Old, _, err = readEntry(a, d.From, left, true); err != nil {
				return nil, err
			}
		}
		if !ch.Deleted {
			var size int64
			if ch.New, size, err = readEntry(b, d.To, left, true); err != nil {
				return nil, err
			}
			ch.Size, ch.Unread = size, ch.New == nil
			if e := d.To.TreeEntry; ch.Unread && e.Mode != filemode.Submodule {
				ch.Blob = e.Hash.String()
				ch.Open = func() (io.ReadCloser, error) {
					f, err := b.TreeEntryFile(&e)
					if err != nil {
						return nil, err
					}
					return f.Reader()
				}
			}
		}
		out = append(out, ch)
	}
	return out, nil
}

// readEntry reads a changed file's contents, unless read is false: nil for one larger than
// MaxFileSize, which isn't read, or for a submodule or a link, which has none to check.
func readEntry(t *object.Tree, e object.ChangeEntry, left *budget, read bool) ([]byte, int64, error) {
	if e.TreeEntry.Mode == filemode.Submodule {
		return nil, 0, nil
	}
	if e.TreeEntry.Mode == filemode.Symlink {
		return nil, 0, nil
	}
	f, err := t.TreeEntryFile(&e.TreeEntry)
	if err != nil {
		return nil, 0, err
	}
	blob := &f.Blob
	if blob.Size > MaxFileSize || !read {
		return nil, blob.Size, nil
	}
	if left.left -= blob.Size; left.left < 0 {
		return nil, 0, ErrTooMuchToRead
	}
	r, err := blob.Reader()
	if err != nil {
		return nil, 0, err
	}
	defer r.Close()
	b, err := io.ReadAll(r)
	if b == nil {
		b = []byte{}
	}
	return b, blob.Size, err
}

// gitTree is a Tree of a commit.
type gitTree struct {
	t     *object.Tree
	files []string
}

// TreeOf is the Tree of a git tree; nil is the empty tree.
func TreeOf(t *object.Tree) Tree { return &gitTree{t: t} }

func (g *gitTree) Stat(p string) (bool, bool) {
	if g.t == nil {
		return false, p == ""
	}
	e, err := g.t.FindEntry(p)
	if err != nil {
		return false, false
	}
	return e.Mode != filemode.Dir, e.Mode == filemode.Dir
}

func (g *gitTree) List(dir string) []string {
	if g.t == nil {
		return nil
	}
	t := g.t
	if dir != "" && dir != "." {
		var err error
		if t, err = g.t.Tree(dir); err != nil {
			return nil
		}
	}
	var out []string
	for _, e := range t.Entries {
		out = append(out, e.Name)
	}
	return out
}

func (g *gitTree) Files() []string {
	if g.t == nil {
		return nil
	}
	if g.files == nil {
		g.files = []string{}
		_ = g.t.Files().ForEach(func(f *object.File) error {
			g.files = append(g.files, f.Name)
			return nil
		})
	}
	return g.files
}

func (g *gitTree) Read(p string) ([]byte, bool) {
	if g.t == nil {
		return nil, false
	}
	f, err := g.t.File(p)
	if err != nil || f.Size > MaxFileSize {
		return nil, false
	}
	s, err := f.Contents()
	return []byte(s), err == nil
}

// Overlay is base with changes on top: the working tree `studio lint` sends.
func Overlay(base Tree, changes []Change) Tree {
	o := &overlay{base: base, changes: map[string]Change{}}
	for _, ch := range changes {
		o.changes[ch.Path] = ch
	}
	return o
}

type overlay struct {
	base    Tree
	changes map[string]Change
}

func (o *overlay) Stat(p string) (bool, bool) {
	if ch, ok := o.changes[p]; ok {
		return !ch.Deleted, false
	}
	for q, ch := range o.changes {
		if !ch.Deleted && strings.HasPrefix(q, p+"/") {
			return false, true
		}
	}
	return o.base.Stat(p)
}

func (o *overlay) List(dir string) []string {
	names := map[string]bool{}
	for _, n := range o.base.List(dir) {
		names[n] = true
	}
	prefix := dir + "/"
	if dir == "" || dir == "." {
		prefix = ""
	}
	for q, ch := range o.changes {
		rest, ok := strings.CutPrefix(q, prefix)
		if !ok {
			continue
		}
		name, _, _ := strings.Cut(rest, "/")
		if ch.Deleted && !strings.Contains(rest, "/") {
			delete(names, name)
		} else if !ch.Deleted {
			names[name] = true
		}
	}
	out := make([]string, 0, len(names))
	for n := range names {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

func (o *overlay) Files() []string {
	var out []string
	for _, f := range o.base.Files() {
		if _, ok := o.changes[f]; !ok {
			out = append(out, f)
		}
	}
	for q, ch := range o.changes {
		if !ch.Deleted {
			out = append(out, q)
		}
	}
	sort.Strings(out)
	return out
}

func (o *overlay) Read(p string) ([]byte, bool) {
	if ch, ok := o.changes[p]; ok {
		return ch.New, !ch.Deleted && !ch.Unread
	}
	return o.base.Read(p)
}

// cleanPath checks a path a client sent: relative, slash-separated, without . or .. segments.
func cleanPath(p string) bool {
	return p != "" && !strings.HasPrefix(p, "/") && path.Clean(p) == p && p != "." &&
		!strings.HasPrefix(p, "../") && !strings.Contains(p, "\x00")
}
