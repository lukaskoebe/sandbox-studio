package studiorepo

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/storage"
)

// Studio is the committer of what Studio writes: the generated files, and later the copies
// from the environment and the migrations.
var Studio = object.Signature{Name: "Studio", Email: "studio@studio.internal"}

// Branch is the repository's main branch.
const Branch = "main"

// readmeDirs are the folders whose README.md Studio writes: those a teammate writes in.
var readmeDirs = []string{"memory", "tasks", "projects", "one-time"}

// Files are the files Studio generates for a teammate's repository, by path.
func Files(teammate string) map[string][]byte {
	files := map[string][]byte{
		"README.md":           []byte(rootReadme(teammate)),
		".gitignore":          []byte("# Written by Studio: live/ is in your checkout, never in history.\n/live/\n"),
		".studio/schema.yaml": []byte(fmt.Sprintf("# Written by Studio: the version of this repository's layout and formats.\nlayout: %d\n", SchemaVersion)),
	}
	for _, dir := range readmeDirs {
		files[dir+"/README.md"] = []byte(dirReadme(dir))
	}
	return files
}

func rootReadme(teammate string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s's Studio repository\n\n", teammate)
	b.WriteString(`This repository is yours: notes, reports, projects and, in later versions of Studio, your
memory, tasks and schedules. Studio keeps it and checks every push before your branch moves.
Commit and push to keep something; a push Studio refuses says why, line by line, as
` + "`remote:`" + ` lines. ` + "`studio lint`" + ` runs the same checks before you commit, and the clone's
pre-push hook runs it for you.

Studio writes this file. Every branch takes only fast-forward pushes, and none is deleted.

## Where things go

| Path | Who changes it | What |
|---|---|---|
`)
	for _, t := range Layout {
		fmt.Fprintf(&b, "| `%s` | %s | %s |\n", t.Match, who(t.Class), t.About)
	}
	b.WriteString(`
A path that isn't in the table has no place here: put work of your own in ` + "`projects/<name>/`" + `,
a one-off result in ` + "`one-time/<yyyy-mm-dd>/`" + `.

## The checks

- **layout**: a file goes where the table says.
- **generated**: files Studio writes, such as every README.md, stay as Studio wrote them.
- **gated**: a file that needs the user's approval changes on main only that way.
- **comments**: in ` + "`tools/mcp/*.yaml`" + ` you add comments only, each signed
  ` + "`# note (<your name>, <yyyy-mm-dd>): …`" + `.
- **section**: text between ` + "`studio:begin generated`" + ` and ` + "`studio:end`" + ` is Studio's.
- **size**: a file is at most 5 MiB.
- **secret**: no keys or tokens; Studio keeps secrets, which the user adds.
- **link**: every relative markdown link resolves, and a file still linked to isn't removed.
`)
	return b.String()
}

func who(c Class) string {
	switch c {
	case Free:
		return "you"
	case Gated:
		return "the user approves"
	case Comments:
		return "Studio; you add comments"
	case Ignored:
		return "Studio, never committed"
	}
	return "Studio"
}

func dirReadme(dir string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s/\n\nStudio writes this file.\n\n", dir)
	for _, t := range Layout {
		if strings.HasPrefix(t.Match, dir+"/") && t.Match != "*/README.md" {
			fmt.Fprintf(&b, "- `%s` (%s): %s.\n", t.Match, who(t.Class), t.About)
		}
	}
	switch dir {
	case "memory":
		b.WriteString("\nStudio doesn't read these files yet: your memory is still the memory tools and ~/memory.\n")
	case "tasks":
		b.WriteString("\nStudio doesn't read these files yet: tasks and schedules are still `studio task …`.\n")
	}
	return b.String()
}

// Init creates the bare repository at dir with Studio's first commit on main: the README.md
// files, .gitignore and .studio/schema.yaml. An existing repository at dir is left as it is.
func Init(dir, teammate string, now time.Time) (*git.Repository, error) {
	if r, err := git.PlainOpen(dir); err == nil {
		return r, nil
	} else if !errors.Is(err, git.ErrRepositoryNotExists) {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return nil, err
	}
	// Made beside its place and moved there whole, so a reader never finds half a repository.
	tmp, err := os.MkdirTemp(filepath.Dir(dir), ".init-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	r, err := git.PlainInit(tmp, true)
	if err != nil {
		return nil, err
	}
	if err := r.Storer.SetReference(plumbing.NewSymbolicReference(plumbing.HEAD, plumbing.NewBranchReferenceName(Branch))); err != nil {
		return nil, err
	}
	sig := Studio
	sig.When = now
	h, err := CommitFiles(r.Storer, plumbing.ZeroHash, Files(teammate), sig, "Start the Studio repository")
	if err != nil {
		return nil, err
	}
	if err := r.Storer.SetReference(plumbing.NewHashReference(plumbing.NewBranchReferenceName(Branch), h)); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp, dir); err != nil {
		return nil, err
	}
	return git.PlainOpen(dir)
}

// CommitFiles writes a commit of files (path → contents) on top of parent's tree (none when
// zero) as sig, and returns it. A nil content removes the file.
func CommitFiles(s storage.Storer, parent plumbing.Hash, files map[string][]byte, sig object.Signature, message string) (plumbing.Hash, error) {
	all := map[string]plumbing.Hash{}
	modes := map[string]filemode.FileMode{}
	var parents []plumbing.Hash
	if !parent.IsZero() {
		c, err := object.GetCommit(s, parent)
		if err != nil {
			return plumbing.ZeroHash, err
		}
		t, err := c.Tree()
		if err != nil {
			return plumbing.ZeroHash, err
		}
		err = t.Files().ForEach(func(f *object.File) error {
			all[f.Name], modes[f.Name] = f.Hash, f.Mode
			return nil
		})
		if err != nil {
			return plumbing.ZeroHash, err
		}
		parents = []plumbing.Hash{parent}
	}
	for p, content := range files {
		if content == nil {
			delete(all, p)
			continue
		}
		obj := s.NewEncodedObject()
		obj.SetType(plumbing.BlobObject)
		w, err := obj.Writer()
		if err != nil {
			return plumbing.ZeroHash, err
		}
		if _, err := w.Write(content); err != nil {
			return plumbing.ZeroHash, err
		}
		if err := w.Close(); err != nil {
			return plumbing.ZeroHash, err
		}
		h, err := s.SetEncodedObject(obj)
		if err != nil {
			return plumbing.ZeroHash, err
		}
		all[p], modes[p] = h, filemode.Regular
	}
	root, err := writeTree(s, "", all, modes)
	if err != nil {
		return plumbing.ZeroHash, err
	}
	c := &object.Commit{Author: sig, Committer: sig, Message: message + "\n", TreeHash: root, ParentHashes: parents}
	obj := s.NewEncodedObject()
	if err := c.Encode(obj); err != nil {
		return plumbing.ZeroHash, err
	}
	return s.SetEncodedObject(obj)
}

// writeTree writes the tree of folder dir ("" for the top) out of files under it.
func writeTree(s storage.Storer, dir string, files map[string]plumbing.Hash, modes map[string]filemode.FileMode) (plumbing.Hash, error) {
	prefix := ""
	if dir != "" {
		prefix = dir + "/"
	}
	blobs := map[string]plumbing.Hash{}
	subdirs := map[string]bool{}
	for p, h := range files {
		rest, ok := strings.CutPrefix(p, prefix)
		if !ok {
			continue
		}
		if name, _, nested := strings.Cut(rest, "/"); nested {
			subdirs[name] = true
		} else {
			blobs[rest] = h
		}
	}
	var entries []object.TreeEntry
	for name, h := range blobs {
		entries = append(entries, object.TreeEntry{Name: name, Mode: modes[prefix+name], Hash: h})
	}
	for name := range subdirs {
		h, err := writeTree(s, prefix+name, files, modes)
		if err != nil {
			return plumbing.ZeroHash, err
		}
		entries = append(entries, object.TreeEntry{Name: name, Mode: filemode.Dir, Hash: h})
	}
	// git's order: by name, a folder as if its name ended in a slash.
	key := func(e object.TreeEntry) string {
		if e.Mode == filemode.Dir {
			return e.Name + "/"
		}
		return e.Name
	}
	sort.Slice(entries, func(i, j int) bool { return key(entries[i]) < key(entries[j]) })
	entries = slices.Clip(entries)
	t := &object.Tree{Entries: entries}
	obj := s.NewEncodedObject()
	if err := t.Encode(obj); err != nil {
		return plumbing.ZeroHash, err
	}
	return s.SetEncodedObject(obj)
}
