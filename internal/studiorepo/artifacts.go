package studiorepo

import (
	"bytes"
	"container/heap"
	"errors"
	"html"
	"io"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
)

// Artifacts (docs/design/studio-repository.md#artifacts): the files of one-time/, projects/ and
// tasks/<name>/notes/ Studio can show, rendered: pages, markdown, SVG, pictures, tables and
// JSON. Nothing about them is stored: a version is a commit that changed the file, its chat
// the commit's Chat: trailer, its title the page's <title> or first heading, and an unpushed
// one is a commit of a wip/ branch main doesn't have.

// Artifact kinds.
const (
	KindHTML     = "html"
	KindMarkdown = "markdown"
	KindSVG      = "svg"
	KindImage    = "image"
	KindTable    = "table"
	KindJSON     = "json"
)

var artifactKinds = map[string]string{
	".html": KindHTML, ".htm": KindHTML, ".md": KindMarkdown, ".markdown": KindMarkdown, ".svg": KindSVG,
	".png": KindImage, ".jpg": KindImage, ".jpeg": KindImage, ".gif": KindImage, ".webp": KindImage,
	".csv": KindTable, ".tsv": KindTable, ".json": KindJSON,
}

// FileKind is how Studio shows a file of any place: an artifact kind by its extension, or "".
func FileKind(p string) string { return artifactKinds[strings.ToLower(path.Ext(p))] }

// ArtifactKind is the kind of the artifact at p, or "" for a file that isn't one: not of a kind
// Studio shows, or not in the teammate's own one-time/, projects/ or tasks/<name>/notes/.
func ArtifactKind(p string) string {
	if !artifactPlace(p) {
		return ""
	}
	return FileKind(p)
}

func artifactPlace(p string) bool {
	if !cleanPath(p) {
		return false
	}
	t, ok := TypeOf(p)
	if !ok || t.Class != Free {
		return false
	}
	return strings.HasPrefix(p, "one-time/") || strings.HasPrefix(p, "projects/") ||
		Match("tasks/<name>/notes/<date>.md", p)
}

// artifactRoots are the top folders artifacts are in.
var artifactRoots = []string{"one-time", "projects", "tasks"}

// ArtifactVersion is a commit that changed an artifact.
type ArtifactVersion struct {
	CommitEntry
	// Branch is the wip/ branch an unpushed version is on; empty for main.
	Branch string `json:"branch,omitempty"`
	// Added and Deleted count the lines it added and removed, for text; Counted says they
	// were counted.
	Added   int  `json:"added"`
	Deleted int  `json:"deleted"`
	Counted bool `json:"counted"`
	// New is the file's first version.
	New bool `json:"new"`
	// N numbers the versions, oldest 1.
	N int `json:"n"`

	blob, old plumbing.Hash
}

// ArtifactEntry is an artifact with its versions, newest first.
type ArtifactEntry struct {
	Path     string            `json:"path"`
	Kind     string            `json:"kind" enum:"html,markdown,svg,image,table,json"`
	Title    string            `json:"title"`
	Versions []ArtifactVersion `json:"versions"`
	// Wip is an artifact only on a wip/ branch: not on main yet.
	Wip bool `json:"wip"`
	// When is its newest version's time.
	When time.Time `json:"when"`
}

const (
	// maxArtifactWalk bounds the commits of main Artifacts reads.
	maxArtifactWalk = 3000
	// maxCountBytes bounds what Artifacts reads to count lines.
	maxCountBytes = 32 << 20
	// maxCounted is the largest file whose lines are counted.
	maxCounted = 512 << 10
	// maxTitleRead is how much of a file its title is looked for in.
	maxTitleRead = 256 << 10
)

// Artifacts lists the artifacts of main, and of the wip/ branches those main doesn't have yet,
// newest first. truncated says main's history was longer than Artifacts reads, so the oldest
// versions may be missing.
func Artifacts(repo *git.Repository) (out []ArtifactEntry, truncated bool, err error) {
	notes := readNotes(repo.Storer)
	byPath := map[string]*ArtifactEntry{}
	var mainTip *object.Commit
	if r, err := repo.Reference(plumbing.NewBranchReferenceName(Branch), true); err == nil {
		mainTip, _ = repo.CommitObject(r.Hash())
	}
	add := func(c *object.Commit, branch string) error {
		changed, err := artifactChanges(repo, c)
		if err != nil {
			return err
		}
		for p, ch := range changed {
			e := byPath[p]
			if e == nil {
				e = &ArtifactEntry{Path: p, Kind: ArtifactKind(p)}
				byPath[p] = e
			}
			v := ArtifactVersion{CommitEntry: logEntry(c, notes), Branch: branch, blob: ch[0], old: ch[1]}
			e.Versions = append(e.Versions, v)
		}
		return nil
	}
	if mainTip != nil {
		seen := map[plumbing.Hash]bool{mainTip.Hash: true}
		q := &commitQueue{mainTip}
		walked := 0
		for q.Len() > 0 {
			if walked == maxArtifactWalk {
				truncated = true
				break
			}
			c := heap.Pop(q).(*object.Commit)
			walked++
			for _, h := range c.ParentHashes {
				if !seen[h] {
					seen[h] = true
					if pc, err := repo.CommitObject(h); err == nil {
						heap.Push(q, pc)
					}
				}
			}
			if err := add(c, ""); err != nil {
				return nil, false, err
			}
		}
	}
	// What main's tip has: an artifact removed from main is gone, unless a wip/ branch has it.
	onMain := map[string]bool{}
	if mainTip != nil {
		if t, err := mainTip.Tree(); err == nil {
			for p := range byPath {
				if _, err := t.FindEntry(p); err == nil {
					onMain[p] = true
				}
			}
		}
	}
	wipHas := map[string]bool{}
	branches, err := Branches(repo)
	if err != nil {
		return nil, false, err
	}
	for _, b := range branches {
		if !strings.HasPrefix(b.Name, WipPrefix) || mainTip == nil {
			continue
		}
		tip := plumbing.NewHash(b.Tip.Hash)
		commits, err := newCommits(repo, tip, []plumbing.Hash{mainTip.Hash})
		if err != nil {
			continue // a branch too far from main isn't listed
		}
		for _, c := range commits {
			if err := add(c, b.Name); err != nil {
				return nil, false, err
			}
		}
		if tc, err := repo.CommitObject(tip); err == nil {
			if t, err := tc.Tree(); err == nil {
				for p := range byPath {
					if _, err := t.FindEntry(p); err == nil {
						wipHas[p] = true
					}
				}
			}
		}
	}
	countLeft := int64(maxCountBytes)
	for p, e := range byPath {
		if !onMain[p] && !wipHas[p] {
			continue
		}
		// Oldest first. Git's times are whole seconds: versions of one second stay as the walk
		// had them, which went from each commit to its parents.
		slices.Reverse(e.Versions)
		sort.SliceStable(e.Versions, func(i, j int) bool {
			a, b := e.Versions[i], e.Versions[j]
			if a.When.Equal(b.When) {
				return a.Branch == "" && b.Branch != "" // wip/ goes on from main
			}
			return a.When.Before(b.When)
		})
		for i := range e.Versions {
			v := &e.Versions[i]
			v.N = i + 1
			v.New = v.old.IsZero()
			v.Counted = e.Kind != KindImage && countLines(repo, v, &countLeft)
		}
		e.Wip = !onMain[p]
		// Newest first.
		slices.Reverse(e.Versions)
		latest := e.Versions[0]
		e.When = latest.When
		e.Title = artifactTitle(repo, p, e.Kind, latest.blob)
		out = append(out, *e)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].When.Equal(out[j].When) {
			return out[i].When.After(out[j].When)
		}
		return out[i].Path < out[j].Path
	})
	if out == nil {
		out = []ArtifactEntry{}
	}
	return out, truncated, nil
}

// artifactChanges are the artifacts c changes, as git log's history simplification has it: a
// path whose file differs from every parent's, and that c has. Each has the new blob and the
// first parent's (zero for none).
func artifactChanges(repo *git.Repository, c *object.Commit) (map[string][2]plumbing.Hash, error) {
	tree, err := c.Tree()
	if err != nil {
		return nil, err
	}
	var parents []*object.Tree
	for _, h := range c.ParentHashes {
		pc, err := repo.CommitObject(h)
		if err != nil {
			return nil, err
		}
		pt, err := pc.Tree()
		if err != nil {
			return nil, err
		}
		parents = append(parents, pt)
	}
	if len(parents) == 0 {
		parents = []*object.Tree{nil}
	}
	var out map[string][2]plumbing.Hash
	for i, pt := range parents {
		changed, err := artifactDiff(pt, tree)
		if err != nil {
			return nil, err
		}
		if i == 0 {
			out = changed
			continue
		}
		for p := range out {
			if _, ok := changed[p]; !ok {
				delete(out, p)
			}
		}
	}
	return out, nil
}

// artifactDiff are the artifacts b has that differ from a's (nil for none), with b's blob and
// a's.
func artifactDiff(a, b *object.Tree) (map[string][2]plumbing.Hash, error) {
	out := map[string][2]plumbing.Hash{}
	for _, root := range artifactRoots {
		be, err := b.FindEntry(root)
		if err != nil || be.Mode != filemode.Dir {
			continue
		}
		var at *object.Tree
		if a != nil {
			if ae, err := a.FindEntry(root); err == nil && ae.Mode == filemode.Dir {
				if ae.Hash == be.Hash {
					continue
				}
				if at, err = a.Tree(root); err != nil {
					return nil, err
				}
			}
		}
		bt, err := b.Tree(root)
		if err != nil {
			return nil, err
		}
		if at == nil {
			at = &object.Tree{}
		}
		changes, err := object.DiffTree(at, bt)
		if err != nil {
			return nil, err
		}
		for _, ch := range changes {
			if ch.To.Name == "" {
				continue
			}
			p := root + "/" + ch.To.Name
			if ArtifactKind(p) == "" || ch.To.TreeEntry.Mode == filemode.Symlink || ch.To.TreeEntry.Mode == filemode.Submodule {
				continue
			}
			var old plumbing.Hash
			if ch.From.Name != "" {
				old = ch.From.TreeEntry.Hash
			}
			out[p] = [2]plumbing.Hash{ch.To.TreeEntry.Hash, old}
		}
	}
	return out, nil
}

func readBlob(repo *git.Repository, h plumbing.Hash, limit int64) ([]byte, bool) {
	if h.IsZero() {
		return []byte{}, true
	}
	b, err := repo.BlobObject(h)
	if err != nil || b.Size > limit {
		return nil, false
	}
	r, err := b.Reader()
	if err != nil {
		return nil, false
	}
	defer r.Close()
	out, err := io.ReadAll(r)
	return out, err == nil
}

// countLines counts the lines v adds and removes, for text within the budget.
func countLines(repo *git.Repository, v *ArtifactVersion, left *int64) bool {
	newB, ok := readBlob(repo, v.blob, maxCounted)
	if !ok || !text(newB) {
		return false
	}
	oldB, ok := readBlob(repo, v.old, maxCounted)
	if !ok || !text(oldB) {
		return false
	}
	if *left -= int64(len(newB) + len(oldB)); *left < 0 {
		return false
	}
	v.Added = len(addedLines(oldB, newB))
	v.Deleted = len(addedLines(newB, oldB))
	return true
}

var (
	titleTag    = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	h1Tag       = regexp.MustCompile(`(?is)<h1[^>]*>(.*?)</h1>`)
	anyTag      = regexp.MustCompile(`(?s)<[^>]*>`)
	atxHeading  = regexp.MustCompile(`^ {0,3}#{1,6}[ \t]+(.+?)[ \t#]*$`)
	frontTitle  = regexp.MustCompile(`(?m)^title:[ \t]*["']?(.+?)["']?[ \t]*$`)
	spaceRun    = regexp.MustCompile(`\s+`)
	maxTitleLen = 200
)

// artifactTitle is an artifact's title: an HTML page's or SVG's <title>, else its first <h1>; a
// markdown file's front matter title or first heading; else its file name.
func artifactTitle(repo *git.Repository, p, kind string, blob plumbing.Hash) string {
	name := path.Base(p)
	if kind == KindImage || kind == KindTable || kind == KindJSON {
		return name
	}
	b, err := repo.BlobObject(blob)
	if err != nil {
		return name
	}
	r, err := b.Reader()
	if err != nil {
		return name
	}
	defer r.Close()
	head, _ := io.ReadAll(io.LimitReader(r, maxTitleRead))
	if t := Title(kind, head); t != "" {
		return t
	}
	return name
}

// Title finds the title in the start of an artifact of kind: "" when it has none.
func Title(kind string, head []byte) string {
	clean := func(s string) string {
		s = strings.TrimSpace(spaceRun.ReplaceAllString(html.UnescapeString(anyTag.ReplaceAllString(s, "")), " "))
		if len(s) > maxTitleLen {
			s = strings.TrimSpace(s[:maxTitleLen]) + "…"
		}
		return s
	}
	switch kind {
	case KindHTML, KindSVG:
		if m := titleTag.FindSubmatch(head); m != nil {
			if t := clean(string(m[1])); t != "" {
				return t
			}
		}
		if m := h1Tag.FindSubmatch(head); m != nil {
			return clean(string(m[1]))
		}
	case KindMarkdown:
		if bytes.HasPrefix(head, []byte("---\n")) {
			if end := bytes.Index(head[4:], []byte("\n---")); end >= 0 {
				if m := frontTitle.FindSubmatch(head[4 : 4+end]); m != nil {
					return clean(string(m[1]))
				}
			}
		}
		title := ""
		mdLines(head, func(_ int, line, _ string) {
			if title != "" {
				return
			}
			if m := atxHeading.FindStringSubmatch(line); m != nil {
				title = strings.TrimSpace(m[1])
			}
		})
		return clean(title)
	}
	return ""
}

// ErrNotArtifact is a path that isn't an artifact.
var ErrNotArtifact = errors.New("not an artifact: a page, markdown, SVG, picture, table or JSON file in one-time/, projects/ or tasks/<name>/notes/")
