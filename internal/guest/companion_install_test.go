//go:build linux

package guest

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

func sha(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func TestChecksumFor(t *testing.T) {
	h1, h2 := strings.Repeat("a", 64), strings.Repeat("b", 64)
	ok := map[string]string{
		h1 + "\n":                   h1,
		h1 + "  tool-linux-amd64\n": h1,
		h2 + "  tool-linux-arm64\n" + h1 + " *tool-linux-amd64\n":                 h1,
		"SHA256 (tool-linux-amd64) = " + strings.ToUpper(h1):                      h1,
		"# sums\n" + h2 + "  ./dist/other\n" + h1 + "  ./dist/tool-linux-amd64\n": h1,
	}
	for text, want := range ok {
		if got, err := checksumFor(text, "tool-linux-amd64"); err != nil || got != want {
			t.Errorf("%q: %q, %v", text, got, err)
		}
	}
	for _, text := range []string{"", "not a hash\n", h2 + "  tool-linux-arm64\n", h1 + "  a\n" + h2 + "  b\n"} {
		if got, err := checksumFor(text, "tool-linux-amd64"); err == nil {
			t.Errorf("%q gave %q", text, got)
		}
	}
}

type tarEntry struct {
	name, link string
	typ        byte
	mode       int64
	body       string
}

func tarGz(t *testing.T, entries []tarEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		h := &tar.Header{Name: e.name, Linkname: e.link, Typeflag: e.typ, Mode: e.mode, Size: int64(len(e.body))}
		if e.typ != tar.TypeReg {
			h.Size = 0
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if e.typ == tar.TypeReg {
			if _, err := io.WriteString(tw, e.body); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func writeTemp(t *testing.T, b []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "archive")
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestUntarGz(t *testing.T) {
	archive := writeTemp(t, tarGz(t, []tarEntry{
		{name: "tool-1.0/", typ: tar.TypeDir, mode: 0o755},
		{name: "tool-1.0/bin/tool", typ: tar.TypeReg, mode: 0o4755, body: "#!/bin/sh\necho tool\n"},
		{name: "tool-1.0/README", typ: tar.TypeReg, mode: 0o666, body: "read me"},
		{name: "tool-1.0/lib/libx.so", typ: tar.TypeReg, mode: 0o644, body: "lib"},
		{name: "tool-1.0/bin/libx.so", typ: tar.TypeSymlink, link: "../lib/libx.so"},
		{name: "tool-1.0/bin/tool2", typ: tar.TypeLink, link: "tool-1.0/bin/tool"},
		{name: "tool-1.0/dev", typ: tar.TypeChar},
	}))
	root := t.TempDir()
	if err := untarGz(archive, root); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(root, "tool-1.0", "bin", "tool"))
	if err != nil || fi.Mode().Perm() != 0o755 || fi.Mode()&os.ModeSetuid != 0 {
		t.Errorf("the program: %v, %v", fi.Mode(), err)
	}
	if fi, err := os.Stat(filepath.Join(root, "tool-1.0", "README")); err != nil || fi.Mode().Perm() != 0o644 {
		t.Errorf("a plain file is writable by others: %v, %v", fi.Mode(), err)
	}
	if b, err := os.ReadFile(filepath.Join(root, "tool-1.0", "bin", "libx.so")); err != nil || string(b) != "lib" {
		t.Errorf("the link inside: %q, %v", b, err)
	}
	if b, err := os.ReadFile(filepath.Join(root, "tool-1.0", "bin", "tool2")); err != nil || !strings.Contains(string(b), "echo tool") {
		t.Errorf("the hard link: %q, %v", b, err)
	}
	if _, err := os.Lstat(filepath.Join(root, "tool-1.0", "dev")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a device was made: %v", err)
	}
}

// An archive can't write or point outside the companion's directory, however it tries.
func TestUntarGzRefusesTraversal(t *testing.T) {
	outside := t.TempDir()
	cases := map[string][]tarEntry{
		"dot-dot":       {{name: "../escape", typ: tar.TypeReg, mode: 0o644, body: "x"}},
		"deep dot-dot":  {{name: "a/../../escape", typ: tar.TypeReg, mode: 0o644, body: "x"}},
		"absolute":      {{name: "/tmp/escape", typ: tar.TypeReg, mode: 0o644, body: "x"}},
		"link out":      {{name: "out", typ: tar.TypeSymlink, link: "../../../../etc"}},
		"absolute link": {{name: "out", typ: tar.TypeSymlink, link: "/etc/passwd"}},
		"through a link": {
			{name: "sub", typ: tar.TypeSymlink, link: outside},
			{name: "sub/file", typ: tar.TypeReg, mode: 0o644, body: "x"},
		},
		"through an inner link": {
			{name: "d/", typ: tar.TypeDir, mode: 0o755},
			{name: "l", typ: tar.TypeSymlink, link: "d"},
			{name: "l/file", typ: tar.TypeReg, mode: 0o644, body: "x"},
		},
		// Each link stays inside on paper, but the kernel takes .. after the links.
		"chained links": {
			{name: "a", typ: tar.TypeSymlink, link: "."},
			{name: "b", typ: tar.TypeSymlink, link: "a/a/a/../.."},
		},
		"hard link out": {{name: "h", typ: tar.TypeLink, link: "../../etc/passwd"}},
		"hard link to a link": {
			{name: "s", typ: tar.TypeSymlink, link: "."},
			{name: "h", typ: tar.TypeLink, link: "s"},
		},
		"dangling link": {{name: "d", typ: tar.TypeSymlink, link: "nothing/here"}},
	}
	for name, entries := range cases {
		root := filepath.Join(t.TempDir(), "x", "y", "root")
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatal(err)
		}
		err := untarGz(writeTemp(t, tarGz(t, entries)), root)
		if err == nil {
			t.Errorf("%s: unpacked", name)
		}
		if _, err := os.Stat(filepath.Join(outside, "file")); err == nil {
			t.Fatalf("%s wrote outside", name)
		}
	}
}

func TestUnzip(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	h := &zip.FileHeader{Name: "bin/tool"}
	h.SetMode(0o755)
	w, _ := zw.CreateHeader(h)
	_, _ = io.WriteString(w, "tool")
	l := &zip.FileHeader{Name: "tool"}
	l.SetMode(os.ModeSymlink | 0o777)
	w, _ = zw.CreateHeader(l)
	_, _ = io.WriteString(w, "bin/tool")
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := unzip(writeTemp(t, buf.Bytes()), root); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(root, "tool")); err != nil || string(b) != "tool" {
		t.Errorf("unzipped %q, %v", b, err)
	}

	buf.Reset()
	zw = zip.NewWriter(&buf)
	w, _ = zw.Create("../../escape")
	_, _ = io.WriteString(w, "x")
	_ = zw.Close()
	if err := unzip(writeTemp(t, buf.Bytes()), t.TempDir()); err == nil {
		t.Error("a zip entry left the directory")
	}
}

// downloadDir writes a download the install's curl left for companion name.
func downloadDir(t *testing.T, dir, name, file string, body []byte, checksum string) {
	t.Helper()
	at := filepath.Join(dir, agentproto.CompanionDownloads, name)
	writeMCPFile(t, filepath.Join(at, file), string(body), 0o644)
	if checksum != "" {
		writeMCPFile(t, filepath.Join(at, agentproto.CompanionChecksumFile), checksum, 0o644)
	}
}

func TestDownloadCompanion(t *testing.T) {
	bin := []byte("#!/bin/sh\necho bridge\n")
	url := "https://example.com/releases/v1/bridge-linux-amd64"
	var log bytes.Buffer

	// No hash: the download's is the pin.
	dir := t.TempDir()
	downloadDir(t, dir, "bridge", "bridge-linux-amd64", bin, "")
	got, err := downloadCompanion(dir, agentproto.MCPCompanionInstall{Name: "bridge", URL: url}, &log)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(dir, "companions", "bridge", "bridge-linux-amd64")
	if got.Program != want || got.SHA256 != sha(bin) {
		t.Fatalf("installed %+v", got)
	}
	if fi, err := os.Stat(want); err != nil || fi.Mode().Perm() != 0o755 {
		t.Errorf("the program: %v", err)
	}
	if !strings.Contains(log.String(), "which Studio pins") {
		t.Errorf("log %q", log.String())
	}

	// A checksum file names it.
	dir = t.TempDir()
	downloadDir(t, dir, "bridge", "bridge-linux-amd64", bin, sha(bin)+"  bridge-linux-amd64\n")
	if _, err := downloadCompanion(dir, agentproto.MCPCompanionInstall{Name: "bridge", URL: url, ChecksumURL: url + ".sha256"}, &log); err != nil {
		t.Fatal(err)
	}
	dir = t.TempDir()
	downloadDir(t, dir, "bridge", "bridge-linux-amd64", bin, strings.Repeat("0", 64)+"  bridge-linux-amd64\n")
	if _, err := downloadCompanion(dir, agentproto.MCPCompanionInstall{Name: "bridge", URL: url, ChecksumURL: url + ".sha256"}, &log); err == nil ||
		!strings.Contains(err.Error(), "checksum file lists") {
		t.Fatalf("a wrong checksum: %v", err)
	}

	// A pin that doesn't match says so.
	dir = t.TempDir()
	downloadDir(t, dir, "bridge", "bridge-linux-amd64", bin, "")
	log.Reset()
	_, err = downloadCompanion(dir, agentproto.MCPCompanionInstall{Name: "bridge", URL: url, SHA256: strings.Repeat("1", 64), Pinned: true}, &log)
	if err == nil || !strings.Contains(err.Error(), "pinned at the first install") || !strings.Contains(log.String(), sha(bin)) {
		t.Fatalf("a changed download: %v; log %q", err, log.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "companions", "bridge")); !errors.Is(err, os.ErrNotExist) {
		t.Error("a refused download was put in place")
	}

	// A program in an archive.
	archive := tarGz(t, []tarEntry{{name: "db/bin/db", typ: tar.TypeReg, mode: 0o644, body: "db"}})
	dir = t.TempDir()
	downloadDir(t, dir, "db", "db.tar.gz", archive, "")
	got, err = downloadCompanion(dir, agentproto.MCPCompanionInstall{Name: "db", URL: "https://example.com/db.tar.gz", Path: "db/bin/db", SHA256: sha(archive)}, &log)
	if err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(got.Program); err != nil || fi.Mode().Perm()&0o111 == 0 {
		t.Errorf("the archive's program isn't executable: %v", err)
	}
	dir = t.TempDir()
	downloadDir(t, dir, "db", "db.tar.gz", archive, "")
	if _, err := downloadCompanion(dir, agentproto.MCPCompanionInstall{Name: "db", URL: "https://example.com/db.tar.gz", Path: "db/bin/nope"}, &log); err == nil {
		t.Error("a missing program in the archive passed")
	}
}

// An install makes the companions after the package, and records them for the starts.
func TestInstallCompanions(t *testing.T) {
	bin := []byte("#!/bin/sh\nexit 0\n")
	m, ran := fakeInstaller(t, npmTree(t))
	inner := m.run
	m.run = func(ctx context.Context, step agentproto.MCPStep, env []string, dir string, out io.Writer) error {
		if step.Args[0] == "curl" {
			// curl --output FILE URL
			file := filepath.Join(dir, strings.TrimPrefix(step.Args[len(step.Args)-2], agentproto.MCPDir("gh")))
			writeMCPFile(t, file, string(bin), 0o644)
			return nil
		}
		return inner(ctx, step, env, dir, out)
	}
	in := agentproto.MCPInstall{Server: "gh", Registry: agentproto.RegistryNPM, Package: "@acme/gh-mcp", Version: "1.2.3",
		Companions: []agentproto.MCPCompanionInstall{
			{Name: "bridge", URL: "https://example.com/bridge-linux-amd64", SHA256: sha(bin)},
			{Name: "again", Program: "gh-mcp"},
		}}
	got := m.install(context.Background(), in)
	if got.Failure != "" {
		t.Fatalf("failure %q, log %q", got.Failure, got.Log)
	}
	_ = ran
	dir := filepath.Join(m.prefix, "gh")
	if len(got.Companions) != 2 || got.Companions[0].SHA256 != sha(bin) || got.Companions[1].Program != filepath.Join(dir, "node_modules", ".bin", "gh-mcp") {
		t.Fatalf("companions %+v", got.Companions)
	}
	if _, err := os.Stat(filepath.Join(dir, agentproto.CompanionDownloads)); !errors.Is(err, os.ErrNotExist) {
		t.Error("the downloads are left")
	}
	start := agentproto.StartCompanion{Name: "bridge", Command: []string{got.Companions[0].Program, "-port", "8080"}}
	if err := checkCompanionProgram(m.prefix, "gh", start); err != nil {
		t.Fatalf("the recorded companion: %v", err)
	}
	for name, s := range map[string]agentproto.StartCompanion{
		"a shell":           {Name: "bridge", Command: []string{"/bin/sh"}},
		"another's program": {Name: "bridge", Command: []string{got.Companions[1].Program}},
		"an unknown one":    {Name: "other", Command: []string{got.Companions[0].Program}},
	} {
		if err := checkCompanionProgram(m.prefix, "gh", s); err == nil {
			t.Errorf("%s was started", name)
		}
	}
	if err := checkCompanionProgram(m.prefix, "jira", start); err == nil {
		t.Error("another server's companion was started")
	}

	// A program the package doesn't have fails the install, naming those it has.
	m2, _ := fakeInstaller(t, npmTree(t))
	in.Companions = []agentproto.MCPCompanionInstall{{Name: "d", Program: "gh-daemon"}}
	if got := m2.install(context.Background(), in); !strings.Contains(got.Failure, "has no program gh-daemon: it has gh-mcp") {
		t.Fatalf("failure %q", got.Failure)
	}
}
