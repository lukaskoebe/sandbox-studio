package diagnostics

import (
	"archive/tar"
	"compress/gzip"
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
const FileBytes = 2 << 20

// File is a file whose end an archive holds, anonymized: a log or a crash file.
type File struct {
	Name string // its path in the archive, such as logs/studio.log
	Path string
}

// readme says what an archive holds and what Studio left out of it.
const readme = `Sandbox Studio diagnostics archive

Created %s by %s. Studio sends it nowhere: look through it before you attach it to an issue.

What it holds
  report.txt   Studio's and microsandbox's versions, the system, the database's schema
               version, how many environments, computers, chats, teammates and MCP servers
               there are, each VM Studio keeps with its status and size, the host checks
               (studio doctor), and the last lines of Studio's log
%s
What was left out
  Secrets and their values, keys, tokens, passwords and cookies; the database itself;
  chats, prompts, memory, files and anything else from inside the computers; the files of
  the data directory other than the logs and crash files above.

What was replaced
  Every file went through the same replacer as Settings > Diagnostics' report: the names
  Studio knows (environments, computers, teammates and their git names and emails, MCP
  servers, forges, hosts of the local network list), the user and machine names, the data
  directory, email addresses, IP addresses other than loopback, the user part of home
  folders, projects under /workspace, hosts that aren't public services, URL paths, and
  what looks like a key or token. The same value reads the same stand-in in every file,
  such as <host-1>. %d things were replaced. The replacing is a best effort: read it.
`

// Archive writes the diagnostics archive to w, a gzipped tar: README.txt, which says what it
// holds and what was left out, report.txt (Text), and the last FileBytes of each of files that
// exists and isn't empty, under its Name. One replacer anonymizes them all, so a value reads
// the same stand-in in each. It returns how many things were replaced.
func Archive(w io.Writer, in Input, files []File) (int, error) {
	var r reports.Replacer
	type entry struct {
		name string
		body string
	}
	report, n := r.Anonymize(text(in), in.Names)
	entries := []entry{{"report.txt", report}}
	var listed, unread strings.Builder
	for _, f := range files {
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
	head, _ := r.Anonymize(fmt.Sprintf(readme, in.At.UTC().Format("2006-01-02 15:04 UTC"), by, listed.String(), n), in.Names)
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
