package agentcall

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agenthook"
)

func TestPictureFiles(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "work")
	now := time.Now()
	write := func(name string, age time.Duration) string {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, now.Add(-age), now.Add(-age)); err != nil {
			t.Fatal(err)
		}
		return p
	}
	made, old := write("shots/new.png", time.Second), write("old.png", time.Hour)
	if err := os.Mkdir(filepath.Join(dir, "folder.png"), 0o755); err != nil {
		t.Fatal(err)
	}
	ev := agenthook.Event{Cwd: dir, DurationMs: 3000, Pictures: []agenthook.Picture{
		{Path: "shots/new.png", How: agenthook.PictureMade},
		{Path: "~/work/shots/new.png", How: agenthook.PictureMade}, // the same
		{Path: "old.png", How: agenthook.PictureMade},              // only listed
		{Path: old, How: agenthook.PictureRead},
		{Path: "folder.png", How: agenthook.PictureMade},
		{Path: "gone.png", How: agenthook.PictureRead},
		{Path: "gone.png", How: agenthook.PicturePasted, N: 2},
		{How: agenthook.PicturePasted, N: 3},
	}}
	want := []agenthook.Picture{{Path: made, How: agenthook.PictureMade}, {Path: old, How: agenthook.PictureRead},
		{How: agenthook.PicturePasted, N: 2}, {How: agenthook.PicturePasted, N: 3}}
	if got := pictureFiles(ev, HookOptions{Home: home, Now: func() time.Time { return now }}); !reflect.DeepEqual(got, want) {
		t.Errorf("%+v\nwant %+v", got, want)
	}
}
