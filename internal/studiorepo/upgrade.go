package studiorepo

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
)

// Upgrade brings the files Studio generates on main to what this Studio writes, in one commit
// as Studio (docs/design/studio-repository.md#versions-and-migration): a release that changes
// the layout or a README commits it, with what changed as the message, so that
// `git log -p -- '*README.md'` shows it. It returns the new commit, or zero when main has them.
func Upgrade(repo *git.Repository, teammate string, now time.Time) (plumbing.Hash, error) {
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
	want := Files(teammate)
	changes := map[string][]byte{}
	var paths []string
	for p, content := range want {
		if e, err := tree.FindEntry(p); err == nil && e.Hash == plumbing.ComputeHash(plumbing.BlobObject, content) {
			continue
		}
		changes[p] = content
		paths = append(paths, p)
	}
	if len(changes) == 0 {
		return plumbing.ZeroHash, nil
	}
	sort.Strings(paths)
	sig := Studio
	sig.When = now
	h, err := CommitFiles(repo.Storer, tip.Hash, changes, sig, upgradeMessage(LayoutOf(tree), paths))
	if err != nil {
		return plumbing.ZeroHash, err
	}
	if err := repo.Storer.CheckAndSetReference(plumbing.NewHashReference(name, h), ref); err != nil {
		return plumbing.ZeroHash, err
	}
	return h, nil
}

var layoutLine = regexp.MustCompile(`(?m)^(?:environment-)?layout:\s*(\d+)\s*$`)

// LayoutOf is the layout version a tree's .studio/schema.yaml names, an environment's or a teammate's; 0 without one.
func LayoutOf(t *object.Tree) int {
	f, err := t.File(".studio/schema.yaml")
	if err != nil {
		return 0
	}
	s, err := f.Contents()
	if err != nil {
		return 0
	}
	m := layoutLine.FindStringSubmatch(s)
	if m == nil {
		return 0
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

// upgradeMessage is the message of an upgrade from layout version from: what each version
// since changed, or the files it rewrote.
func upgradeMessage(from int, paths []string) string {
	if from >= SchemaVersion {
		return "Update the files Studio writes\n\n" + strings.Join(paths, ", ")
	}
	var versions []int
	for v := range schemaNotes {
		if v > from && v <= SchemaVersion {
			versions = append(versions, v)
		}
	}
	slices.Sort(versions)
	var b strings.Builder
	fmt.Fprintf(&b, "Studio repository layout %d\n", SchemaVersion)
	for _, v := range versions {
		fmt.Fprintf(&b, "\nLayout %d: %s\n", v, schemaNotes[v])
	}
	return strings.TrimSuffix(b.String(), "\n")
}
