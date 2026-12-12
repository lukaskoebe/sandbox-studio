package memrepo

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"sync"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/lukaskoebe/sandbox-studio/internal/memfile"
	"github.com/lukaskoebe/sandbox-studio/internal/memory"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
)

// The shared copy: memory/shared/ of a repository teammate holds the shared memory as files,
// which Studio writes and nobody else may (a generated folder). A change to shared memory is
// still a proposal (`studio memory share`, the memory tools), as before.

// sharedInbox is the shared facts no shared page holds.
const sharedInbox = memfile.SharedDir + "inbox.md"

type sharedCache struct {
	mu      sync.Mutex
	written map[string]string // teammate -> digest of the copy last committed
}

// sharedFiles renders the shared memory of an environment as the files of memory/shared/.
func (s *Service) sharedFiles(ctx context.Context, envID string) (map[string][]byte, error) {
	w, err := s.wants(ctx, envID, memory.SharedScope, true)
	if err != nil {
		return nil, err
	}
	out := map[string][]byte{}
	toShared := func(p string) string { return memfile.SharedDir + strings.TrimPrefix(p, memfile.Dir) }
	for p, want := range w.files {
		if p == memfile.Inbox && len(want.Facts) == 0 {
			continue
		}
		at := toShared(p)
		b, _ := memfile.Reconcile(nil, *want, func(text string) string {
			return memfile.ToFile(at, text, func(slug string) (string, bool) {
				if w.pages[slug] {
					return toShared(memfile.PagePath(slug)), true
				}
				return "", false
			})
		})
		out[at] = b
	}
	return out, nil
}

func digestFiles(files map[string][]byte) string {
	keys := make([]string, 0, len(files))
	for k := range files {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	h := sha256.New()
	for _, k := range keys {
		fmt.Fprintf(h, "%s\x00%d\x00%s", k, len(files[k]), files[k])
	}
	return hex.EncodeToString(h.Sum(nil))
}

// RefreshShared brings memory/shared/ of tm's repository up to the shared memory, in a commit
// by Studio when it changed. Cheap when it didn't: the copy last written is remembered.
func (s *Service) RefreshShared(ctx context.Context, tm store.Teammate) error {
	if !InRepository(tm) {
		return nil
	}
	files, err := s.sharedFiles(ctx, tm.EnvironmentID)
	if err != nil {
		return err
	}
	sum := digestFiles(files)
	s.shared.mu.Lock()
	same := s.shared.written[tm.ID] == sum
	s.shared.mu.Unlock()
	if same {
		return nil
	}
	err = s.Repos.WriteStudioRepo(tm, func(repo *git.Repository, commit studiorepo.CommitFunc) error {
		tip, err := mainTip(repo)
		if err != nil {
			return err
		}
		change, err := sharedChange(tip, files)
		if err != nil || len(change) == 0 {
			return err
		}
		sig := studiorepo.Studio
		sig.When = s.clock()
		_, err = commit(studiorepo.CommitRequest{Files: change, Author: sig, Message: "Copy the shared memory", Generated: true})
		return err
	})
	if err != nil {
		return err
	}
	s.shared.mu.Lock()
	if s.shared.written == nil {
		s.shared.written = map[string]string{}
	}
	s.shared.written[tm.ID] = sum
	s.shared.mu.Unlock()
	return nil
}

// sharedChange is what turns memory/shared/ of tip into files.
func sharedChange(tip *object.Commit, files map[string][]byte) (map[string][]byte, error) {
	t, err := tip.Tree()
	if err != nil {
		return nil, err
	}
	change := map[string][]byte{}
	err = t.Files().ForEach(func(f *object.File) error {
		if !strings.HasPrefix(f.Name, memfile.SharedDir) {
			return nil
		}
		if _, ok := files[f.Name]; !ok {
			change[f.Name] = nil
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for p, b := range files {
		if f, err := t.File(p); err == nil {
			if old, err := f.Contents(); err == nil && old == string(b) {
				continue
			}
		}
		change[p] = b
	}
	return change, nil
}
