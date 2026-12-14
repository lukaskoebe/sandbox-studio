package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/diagnostics"
	"github.com/lukaskoebe/sandbox-studio/internal/logfiles"
	"github.com/lukaskoebe/sandbox-studio/internal/paths"
	"github.com/lukaskoebe/sandbox-studio/internal/reports"
	"github.com/lukaskoebe/sandbox-studio/internal/runtime"
	"github.com/lukaskoebe/sandbox-studio/internal/sandboxes"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/tui"
	"github.com/lukaskoebe/sandbox-studio/internal/version"
)

// maxArchive bounds the archive `studio diagnostics` takes from Studio: a few MiB of
// compressed logs.
const maxArchive = 64 << 20

// archiveFiles are the files a diagnostics archive holds the end of: Studio's logs and the
// ones before them, and the crash files of runs that crashed.
func archiveFiles(data string) []diagnostics.File {
	var files []diagnostics.File
	for _, p := range studioLogs(data) {
		for _, suffix := range []string{"", ".1"} {
			files = append(files, diagnostics.File{Name: "logs/" + filepath.Base(p) + suffix, Path: p + suffix})
		}
	}
	crashes, _ := logfiles.Crashes(filepath.Join(data, "logs"))
	for _, c := range crashes {
		if c.Crashed() {
			files = append(files, diagnostics.File{Name: "crashes/" + filepath.Base(c.Path), Path: c.Path})
		}
	}
	return files
}

// runDiagnostics is `studio diagnostics`: it saves the diagnostics archive, from the running
// Studio at addr or, when none runs, from the data directory, and says where it is.
func runDiagnostics(ctx context.Context, w io.Writer, addr, image string, args []string) int {
	fs := flag.NewFlagSet("diagnostics", flag.ContinueOnError)
	fs.SetOutput(w)
	out := fs.String("o", "", "where to save the archive (default studio-diagnostics-<time>.tar.gz in the current directory)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(w, "studio diagnostics takes no arguments (got %q)\n", fs.Args())
		return 2
	}
	p, err := paths.Default()
	if err != nil {
		fmt.Fprintln(w, err)
		return 1
	}
	now := time.Now()
	path := *out
	if path == "" {
		path = diagnostics.ArchiveName(now)
	}
	var archive []byte
	unreplaced := "" // why the vault's values weren't replaced, if they weren't
	from := "the running Studio on " + addr
	if holdsData(p) {
		if archive, err = requestArchive(ctx, addr); err != nil {
			fmt.Fprintf(w, "Studio runs, but didn't give its diagnostics: %v\n", err)
			return 1
		}
	} else {
		from = "the data in " + p.Data + "; Studio isn't running"
		var buf bytes.Buffer
		in := offlineDiagnostics(ctx, p, addr, image, now)
		if _, err := diagnostics.Archive(ctx, &buf, in, archiveFiles(p.Data)); err != nil {
			fmt.Fprintln(w, err)
			return 1
		}
		archive = buf.Bytes()
		if !in.SecretValues {
			unreplaced = in.NoSecretValues
		}
	}
	if err := os.WriteFile(path, archive, 0o600); err != nil {
		fmt.Fprintln(w, err)
		return 1
	}
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	fmt.Fprintf(w, "Saved the diagnostics archive to %s (%d KB, from %s).\n", path, (len(archive)+1023)>>10, from)
	fmt.Fprintln(w, "Names, hosts, paths, addresses and secrets are replaced, and README.txt in it says exactly what, and what was left out.")
	if unreplaced != "" || diagnostics.SecretValuesUnreplaced(archive) {
		fmt.Fprintln(w, "WARNING: the values of Studio's secrets were NOT replaced: README.txt says why. Search the archive for your passwords and tokens before you share it.")
	}
	fmt.Fprintln(w, "Read it before you attach it to an issue: the replacing is a best effort.")
	return 0
}

// requestArchive asks the Studio at addr for its archive (createDiagnosticsArchive), signed in
// as the local owner.
func requestArchive(ctx context.Context, addr string) ([]byte, error) {
	control, err := controlCredential(ctx)
	if err != nil {
		return nil, err
	}
	c, err := tui.Connect(ctx, addr, control)
	if err != nil {
		return nil, err
	}
	defer func() { _ = c.Close(context.WithoutCancel(ctx)) }()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	return c.Raw(ctx, http.MethodPost, "/api/system/diagnostics/archive", maxArchive)
}

// offlineDiagnostics is what the archive says when no Studio runs: the host checks, and what
// the catalog holds, read without changing it. A catalog of another version of Studio gives
// its computers, but not the names that identify the user, which are then replaced by their
// patterns only.
func offlineDiagnostics(ctx context.Context, p paths.Paths, addr, image string, now time.Time) diagnostics.Input {
	in := diagnostics.Input{Studio: version.Version, MSB: runtime.MSBVersion(), OS: goruntime.GOOS, Arch: goruntime.GOARCH, At: now}
	agentForges, _ := store.CountAgentForges(ctx, p.DB())
	sandboxList := func(ctx context.Context) ([]store.Sandbox, error) {
		if _, err := os.Stat(p.DB()); errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return store.ReadSandboxes(ctx, p.DB())
	}
	in.Doctor = doctorCheck(ctx, p.Data, image, addr, false, agentForges, nil, sandboxList)
	in.Notes = append(in.Notes, "Studio isn't running: the log lines are in the files under logs/, and the VMs' status is whether msb runs them.")
	if st, err := store.OpenReadOnly(ctx, p.DB()); err == nil {
		if err := diagnostics.Gather(ctx, st, &in); err != nil {
			in.Notes = append(in.Notes, "Reading the names in Studio's database failed, so only their patterns are replaced: "+err.Error())
		}
		in.Schema, in.KnownSchema, _ = st.SchemaVersion(ctx)
		offlineSecretValues(ctx, st, p.Data, &in)
		_ = st.Close()
	} else if errors.Is(err, os.ErrNotExist) {
		in.NoSecretValues = "Studio has no database yet"
	} else {
		in.Notes = append(in.Notes, "Studio's database wasn't read, so names are replaced by their patterns only: "+err.Error())
		in.NoSecretValues = "Studio's database wasn't read"
	}
	sbs, err := sandboxList(ctx)
	if err != nil {
		in.Notes = append(in.Notes, "The list of VMs couldn't be read: "+err.Error())
	}
	var running []string
	for _, vm := range runningVMs(sandboxes.VMPrefix) {
		running = append(running, vm.Name)
	}
	in.Computers = diagnostics.Computers(sbs, func(sb store.Sandbox) string {
		if slices.Contains(running, sandboxes.VMName(sb)) {
			return "running"
		}
		return "not running"
	})
	for _, sb := range sbs {
		in.Names = append(in.Names, reports.Name{Text: sb.Name, Label: "computer"})
	}
	in.Names = append(in.Names, reports.Name{Text: p.Data, Label: "path"})
	in.Names = append(in.Names, reports.SystemNames()...)
	return in
}

// offlineSecretValues adds the vault's values to in.Names, opening the vault as Studio does,
// through the OS keychain or the key file, without writing to the catalog. A keychain known to
// be locked isn't asked, as on Linux that prompts; one that doesn't answer gives up after the
// keychain's own wait. Either way in says why the values weren't replaced.
func offlineSecretValues(ctx context.Context, st *store.Store, data string, in *diagnostics.Input) {
	if locked, ok := keychainLocked(); ok && locked {
		in.NoSecretValues = "the OS keychain that holds the vault's key is locked: unlock it and run studio diagnostics again"
		return
	}
	v, err := openSecrets(ctx, st, data, slog.New(slog.DiscardHandler))
	if err != nil {
		in.NoSecretValues = "the vault didn't open: " + err.Error()
		return
	}
	values, err := diagnostics.SecretValues(ctx, st, v.Value)
	if err != nil {
		in.NoSecretValues = err.Error()
		return
	}
	in.Names, in.SecretValues = append(in.Names, values...), true
}
