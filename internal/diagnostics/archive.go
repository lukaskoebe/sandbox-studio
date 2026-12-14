package diagnostics

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/reports"
)

// FileBytes is how much of the end of a log or crash file an archive holds.
const FileBytes = 1 << 20

// File is a file whose end an archive holds, anonymized: a log or a crash file.
type File struct {
	Name string // its path in the archive, such as logs/studio.log
	Path string
}

// readme says what an archive holds, what Studio left out of it and what it replaced.
const readme = `Sandbox Studio diagnostics archive

Created %s by %s. Studio sends it nowhere. Read every file in it before you share it: the
replacing below is a best effort, and only you know which names are yours.
%s
What it holds
  report.txt   Studio's and microsandbox's versions, the system, the database's schema
               version, how many environments, computers, chats, teammates and MCP servers
               there are, each VM Studio keeps with its status and size, the host checks
               (studio doctor), and the last lines of Studio's log
%s
What was left out
  The database itself; chats, prompts, memory, files and anything else from inside the
  computers; the files of the data directory other than the logs and crash files above.

What was replaced
  Every file went through one replacer, and the same value reads the same stand-in in
  every file, such as <host-1>. %d things were replaced:
  - %s
  - names Studio knows: environments, computers, teammates and their git names and emails,
    MCP servers, forges and their user names, the hosts of the local network list, the
    names of secrets and browser logins' user names, the repositories and branches of the
    last 180 days' pushes, this machine's user and host names, and the data directory;
  - what looks like a key or token: API keys of the usual shapes, JWTs, long mixed-case
    runs, runs of 32 or more lower-case hex digits (commits too), and the values of
    Authorization, Cookie and Set-Cookie headers;
  - email addresses, and IP addresses other than loopback;
  - hosts: those in URLs and git remotes, those on private suffixes (.local, .lan,
    .internal...), every host under a public top-level domain other than public services
    Studio and package managers use (github.com, anthropic.com, openai.com, ghcr.io,
    npmjs.org, pypi.org and a few more), and the values of host=, origin= and remote=;
  - the values of repo=, owner=, ref=, branch= and secret= in log lines;
  - URL paths, except on package registries; the user part of home folders; projects under
    /workspace; and every absolute path outside the system's folders (/usr, /etc, /tmp,
    /var, /opt and the like) after its first segment, such as /mnt/<path-1>.
  Not replaced: names Studio doesn't know, in words of their own, such as a customer's
  name in a commit message or a path under your home folder, and hosts under top-level
  domains not listed above.
`

// Archive writes the diagnostics archive to w, a gzipped tar: README.txt, which says what it
// holds, what was left out and what was replaced, report.txt (Text), and the last FileBytes of
// each of files that exists and isn't empty, under its Name. One replacer anonymizes them all,
// so a value reads the same stand-in in each. It stops when ctx ends, and returns how many
// things were replaced.
func Archive(ctx context.Context, w io.Writer, in Input, files []File) (int, error) {
	var r reports.Replacer
	type entry struct {
		name string
		body string
	}
	report, n := r.Anonymize(text(in), in.Names)
	entries := []entry{{"report.txt", report}}
	var listed, unread strings.Builder
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return n, err
		}
		body, cut, err := tail(f.Path, FileBytes)
		if errors.Is(err, fs.ErrNotExist) || err == nil && body == "" {
			continue
		}
		if err != nil {
			fmt.Fprintf(&unread, "  %s couldn't be read: %s\n", f.Name, oneLine(err.Error()))
			continue
		}
		if cut {
			body = fmt.Sprintf("[the last %d MiB of the file]\n", FileBytes>>20) + body
		}
		body, m := r.Anonymize(body, in.Names)
		n += m
		entries = append(entries, entry{f.Name, body})
		fmt.Fprintf(&listed, "  %s\n", f.Name)
	}
	if listed.Len() > 0 {
		listed.WriteString("               the end of Studio's logs and the stacks of its crashes, at most\n")
		fmt.Fprintf(&listed, "               the last %d MiB of each\n", FileBytes>>20)
	}
	by := "Studio " + orNone(in.Studio)
	if unread.Len() > 0 {
		listed.WriteString(unread.String())
	}
	warning, secrets := "", "the values of the vault's secrets, wherever they appear, before anything else;"
	if !in.SecretValues {
		why := orNone(in.NoSecretValues)
		warning = "\n" + unreplacedWarning + " (" + oneLine(why) + ").\n" +
			"Search the files for your passwords and tokens before you share it.\n"
		secrets = "not the values of the vault's secrets: see the warning above;"
	}
	head, _ := r.Anonymize(fmt.Sprintf(readme, in.At.UTC().Format("2006-01-02 15:04 UTC"), by, warning, listed.String(), n, secrets), in.Names)
	entries = append([]entry{{"README.txt", head}}, entries...)
	gz := gzip.NewWriter(w)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		hdr := &tar.Header{Name: "studio-diagnostics/" + e.name, Mode: 0o600, Size: int64(len(e.body)), ModTime: in.At, Typeflag: tar.TypeReg}
		if err := tw.WriteHeader(hdr); err != nil {
			return n, err
		}
		if _, err := io.WriteString(tw, e.body); err != nil {
			return n, err
		}
	}
	if err := tw.Close(); err != nil {
		return n, err
	}
	return n, gz.Close()
}

// unreplacedWarning begins the README's warning that the vault's values weren't replaced.
const unreplacedWarning = "WARNING: the values of Studio's secrets were NOT replaced"

// SecretValuesUnreplaced says whether the archive's README warns that the vault's values
// weren't replaced, for `studio diagnostics` to say so too.
func SecretValuesUnreplaced(archive []byte) bool {
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return false
	}
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err != nil {
			return false
		}
		if strings.HasSuffix(hdr.Name, "/README.txt") {
			b, _ := io.ReadAll(io.LimitReader(tr, 1<<20))
			return strings.Contains(string(b), unreplacedWarning)
		}
	}
}

// tail reads the last max bytes of the file at path, from the start of a line, and says
// whether it left the start out.
func tail(path string, max int64) (string, bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", false, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", false, err
	}
	if !info.Mode().IsRegular() {
		return "", false, fs.ErrNotExist
	}
	cut := info.Size() > max
	if cut {
		if _, err := f.Seek(-max, io.SeekEnd); err != nil {
			return "", false, err
		}
	}
	b, err := io.ReadAll(io.LimitReader(f, max))
	if err != nil {
		return "", false, err
	}
	if cut {
		if i := strings.IndexByte(string(b), '\n'); i >= 0 {
			b = b[i+1:]
		}
	}
	return string(b), cut, nil
}

// ArchiveName is the file name of an archive made at t.
func ArchiveName(t time.Time) string {
	return "studio-diagnostics-" + t.UTC().Format("20060102-150405") + ".tar.gz"
}
