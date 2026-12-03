package gitreview

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/go-git/go-billy/v5/memfs"
	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/format/packfile"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp"
	"github.com/go-git/go-git/v5/plumbing/transport"
	"github.com/go-git/go-git/v5/storage/memory"
)

// cutForge is a forge whose fetch breaks off halfway through the pack.
type cutForge struct {
	adv  *packp.AdvRefs
	pack []byte
}

func (f *cutForge) NewUploadPackSession(*transport.Endpoint, transport.AuthMethod) (transport.UploadPackSession, error) {
	return f, nil
}

func (f *cutForge) NewReceivePackSession(*transport.Endpoint, transport.AuthMethod) (transport.ReceivePackSession, error) {
	return nil, errors.New("no pushes")
}

func (f *cutForge) AdvertisedReferences() (*packp.AdvRefs, error) { return f.adv, nil }

func (f *cutForge) AdvertisedReferencesContext(context.Context) (*packp.AdvRefs, error) {
	return f.adv, nil
}

func (f *cutForge) Close() error { return nil }

func (f *cutForge) UploadPack(_ context.Context, req *packp.UploadPackRequest) (*packp.UploadPackResponse, error) {
	cut := io.MultiReader(bytes.NewReader(f.pack[:len(f.pack)/2]), iotest.ErrReader(io.ErrUnexpectedEOF))
	return packp.NewUploadPackResponseWithPackfile(req, io.NopCloser(cut)), nil
}

// TestMirrorFetchCutShortLeavesNothingBehind: go-git's pack writer, fed a pack that breaks
// off, keeps a partial tmp_pack_* and its files open; the fetch goes through a scratch file.
func TestMirrorFetchCutShortLeavesNothingBehind(t *testing.T) {
	src, err := git.Init(memory.NewStorage(), memfs.New())
	if err != nil {
		t.Fatal(err)
	}
	wt, err := src.Worktree()
	if err != nil {
		t.Fatal(err)
	}
	for i := range 4 {
		name := fmt.Sprintf("file%d.bin", i)
		b := make([]byte, 64<<10)
		_, _ = rand.Read(b)
		f, err := wt.Filesystem.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.Write(b)
		_ = f.Close()
		if _, err := wt.Add(name); err != nil {
			t.Fatal(err)
		}
	}
	tip, err := wt.Commit("First", &git.CommitOptions{Author: &object.Signature{Name: "a", Email: "a@example.com", When: time.Now()}})
	if err != nil {
		t.Fatal(err)
	}
	iter, err := src.Storer.IterEncodedObjects(plumbing.AnyObject)
	if err != nil {
		t.Fatal(err)
	}
	var all []plumbing.Hash
	_ = iter.ForEach(func(o plumbing.EncodedObject) error { all = append(all, o.Hash()); return nil })
	var pack bytes.Buffer
	if _, err := packfile.NewEncoder(&pack, src.Storer, false).Encode(all, 10); err != nil {
		t.Fatal(err)
	}
	adv := packp.NewAdvRefs()
	adv.References["refs/heads/main"] = tip
	ep, err := transport.NewEndpoint("https://forge.example/owner/repo.git")
	if err != nil {
		t.Fatal(err)
	}
	rm := &remote{ep: ep, tr: &cutForge{adv: adv, pack: pack.Bytes()}, whole: true}

	s := &Service{Dir: t.TempDir()}
	path := filepath.Join(s.Dir, "staging")
	repo, err := openStaging(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.fetchMirror(context.Background(), rm, repo); err == nil {
		t.Fatal("a fetch cut short succeeded")
	}
	for _, dir := range []string{s.Dir, filepath.Join(path, "objects", "pack")} {
		entries, err := os.ReadDir(dir)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), "tmp_pack_") || strings.HasPrefix(e.Name(), "studio-receive-pack-") {
				t.Errorf("temporary file remains: %s", e.Name())
			}
		}
	}
	if _, err := repo.Reference("refs/heads/main", false); err == nil {
		t.Error("a fetch cut short moved the mirror's branch")
	}
}
