package diagnostics

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/reports"
)

func readArchive(t *testing.T, b []byte) map[string]string {
	t.Helper()
	gz, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return files
		}
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(tr)
		files[strings.TrimPrefix(hdr.Name, "studio-diagnostics/")] = string(body)
	}
}

func TestArchiveHoldsTheEndOfEachFileAnonymized(t *testing.T) {
	dir := t.TempDir()
	big := filepath.Join(dir, "studio.log")
	var log strings.Builder
	for log.Len() <= FileBytes+1000 {
		log.WriteString("level=INFO msg=\"an older line about checkout-service\"\n")
	}
	log.WriteString("level=WARN msg=last sandbox=checkout-service\n")
	if err := os.WriteFile(big, []byte(log.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	crash := filepath.Join(dir, "crash.log")
	if err := os.WriteFile(crash, []byte("panic: checkout-service went away\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(dir, "empty.log")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	in := Input{Studio: "v0.45.0", At: time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC),
		Computers: []Computer{{Name: "checkout-service", Status: "running", CPUs: 2, MemoryMiB: 4096, DisksMiB: 24576}},
		Schema:    120, KnownSchema: 120, Live: true,
		Names: []reports.Name{{Text: "checkout-service", Label: "computer"}}}
	var buf bytes.Buffer
	n, err := Archive(context.Background(), &buf, in, []File{{"logs/studio.log", big}, {"crashes/crash.log", crash}, {"logs/empty.log", empty}, {"logs/missing.log", filepath.Join(dir, "missing")}})
	if err != nil {
		t.Fatal(err)
	}
	files := readArchive(t, buf.Bytes())
	if len(files) != 4 {
		t.Fatalf("files %v, want README, report, the log and the crash", len(files))
	}
	got := files["logs/studio.log"]
	if len(got) > FileBytes+100 || !strings.HasPrefix(got, "[the last 1 MiB of the file]\nlevel=INFO") || !strings.HasSuffix(got, "sandbox=<computer-1>\n") {
		t.Errorf("the log is %d bytes, begins %q", len(got), got[:80])
	}
	if !strings.Contains(files["crashes/crash.log"], "panic: <computer-1> went away") {
		t.Errorf("crash file %q", files["crashes/crash.log"])
	}
	report := files["report.txt"]
	for _, want := range []string{"Schema  120 (this Studio knows 120)", "VMs, as Studio sees them now", "computer   running    <computer-1> · 2 CPUs · 4.0 GiB memory · 24.0 GiB of disks"} {
		if !strings.Contains(report, want) {
			t.Errorf("no %q in\n%s", want, report)
		}
	}
	for name, body := range files {
		if strings.Contains(body, "checkout-service") {
			t.Errorf("the computer's name survives in %s", name)
		}
	}
	if n == 0 || !strings.Contains(files["README.txt"], "crashes/crash.log") || strings.Contains(files["README.txt"], "empty.log") ||
		!strings.Contains(files["README.txt"], "WARNING: the values of Studio's secrets were NOT replaced (unknown)") {
		t.Errorf("README (%d replaced):\n%s", n, files["README.txt"])
	}

	// With the vault's values, the README says they were replaced; and a context that ended
	// stops the archive.
	in.SecretValues = true
	buf.Reset()
	if _, err := Archive(context.Background(), &buf, in, nil); err != nil {
		t.Fatal(err)
	}
	if readme := readArchive(t, buf.Bytes())["README.txt"]; strings.Contains(readme, "WARNING") || !strings.Contains(readme, "the values of the vault's secrets, wherever they appear") {
		t.Errorf("README with the vault's values:\n%s", readme)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Archive(ctx, io.Discard, in, []File{{"logs/studio.log", big}}); !errors.Is(err, context.Canceled) {
		t.Errorf("a cancelled archive: %v", err)
	}
}

func TestSecretValuesUnreplaced(t *testing.T) {
	for _, replaced := range []bool{false, true} {
		var buf bytes.Buffer
		if _, err := Archive(context.Background(), &buf, Input{SecretValues: replaced, NoSecretValues: "the keychain is locked"}, nil); err != nil {
			t.Fatal(err)
		}
		if SecretValuesUnreplaced(buf.Bytes()) == replaced {
			t.Errorf("replaced %v: the archive says otherwise", replaced)
		}
	}
	if SecretValuesUnreplaced([]byte("not an archive")) {
		t.Error("not an archive")
	}
}
