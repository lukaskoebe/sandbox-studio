//go:build linux

package guest

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// A server's install makes its companions (docs/mcp.md#companion-programs) once the package
// is in and the server's directory belongs to root again: a program of the package is found
// where the package manager put it, and a download, which the install's steps fetched as the
// agent user, is checked against its SHA-256 and, from an archive, unpacked by the guest agent
// itself, so that nothing it holds can lead out of the companion's directory.

// Limits of an archive a companion comes in.
const (
	maxArchiveBytes   = 4 * agentproto.MaxCompanionDownload // unpacked, in all
	maxArchiveEntries = 100_000
	maxArchiveLink    = 4096
)

// installCompanions makes in's companions in dir, which root owns, and removes the downloads.
func installCompanions(dir string, in agentproto.MCPInstall, out io.Writer) ([]agentproto.MCPCompanionInstalled, error) {
	defer os.RemoveAll(filepath.Join(dir, agentproto.CompanionDownloads))
	if err := os.RemoveAll(filepath.Join(dir, agentproto.CompanionsDir)); err != nil {
		return nil, err
	}
	var list []agentproto.MCPCompanionInstalled
	for _, c := range in.Companions {
		var got agentproto.MCPCompanionInstalled
		var err error
		if c.Program != "" {
			got, err = packageCompanion(dir, in, c)
		} else {
			got, err = downloadCompanion(dir, c, out)
		}
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(out, "Companion %s: %s\n", c.Name, got.Program)
		list = append(list, got)
	}
	return list, nil
}

// packageCompanion finds a companion that is a program of the server's package: a bin of the
// npm package, or a script in the PyPI venv.
func packageCompanion(dir string, in agentproto.MCPInstall, c agentproto.MCPCompanionInstall) (agentproto.MCPCompanionInstalled, error) {
	bin := filepath.Join(dir, "node_modules", ".bin")
	if in.Registry == agentproto.RegistryPyPI {
		bin = filepath.Join(dir, "venv", "bin")
	}
	program := filepath.Join(bin, c.Program)
	if err := checkProgram(dir, program); err != nil {
		have := consoleScripts(bin)
		if len(have) == 0 {
			return agentproto.MCPCompanionInstalled{}, fmt.Errorf("companion %s: %s has no program %s", c.Name, in.Package, c.Program)
		}
		return agentproto.MCPCompanionInstalled{}, fmt.Errorf("companion %s: %s has no program %s: it has %s", c.Name, in.Package, c.Program, strings.Join(have, ", "))
	}
	return agentproto.MCPCompanionInstalled{Name: c.Name, Program: program}, nil
}

// downloadCompanion checks a companion's download and puts its program in the companion's
// directory below dir.
func downloadCompanion(dir string, c agentproto.MCPCompanionInstall, out io.Writer) (agentproto.MCPCompanionInstalled, error) {
	fail := func(format string, args ...any) (agentproto.MCPCompanionInstalled, error) {
		return agentproto.MCPCompanionInstalled{}, fmt.Errorf("companion %s: "+format, append([]any{c.Name}, args...)...)
	}
	dl := filepath.Join(dir, agentproto.CompanionDownloads, c.Name)
	name := agentproto.CompanionFile(c.URL)
	file := filepath.Join(dl, name)
	sum, err := fileSHA256(file)
	if err != nil {
		return fail("the download: %v", err)
	}
	want, what := c.SHA256, "the SHA-256 given"
	if c.Pinned {
		what = "the SHA-256 pinned at the first install"
	}
	if want == "" && c.ChecksumURL != "" {
		text, err := readFileLimit(filepath.Join(dl, agentproto.CompanionChecksumFile), 1<<20)
		if err != nil {
			return fail("the checksum file: %v", err)
		}
		if want, err = checksumFor(string(text), name); err != nil {
			return fail("%v", err)
		}
		what = "the SHA-256 its checksum file lists"
	}
	if want != "" && sum != want {
		fmt.Fprintf(out, "Companion %s: the download's SHA-256 is %s\nExpected %s: %s\n", c.Name, sum, what, want)
		if c.Pinned {
			return fail("the download differs from the one pinned at the first install, so Studio doesn't run it. " +
				"Change the companion's download in Studio to trust a new one")
		}
		return fail("the download's SHA-256 isn't %s", what)
	}
	if want == "" {
		fmt.Fprintf(out, "Companion %s: SHA-256 %s, which Studio pins\n", c.Name, sum)
	} else {
		fmt.Fprintf(out, "Companion %s: SHA-256 %s, as expected\n", c.Name, sum)
	}
	target := filepath.Join(dir, agentproto.CompanionsDir, c.Name)
	if err := os.MkdirAll(target, 0o755); err != nil {
		return fail("%v", err)
	}
	var program string
	switch agentproto.CompanionArchive(c.URL) {
	case "tar.gz":
		err = untarGz(file, target)
	case "zip":
		err = unzip(file, target)
	default:
		program = filepath.Join(target, name)
		err = copyFile(file, program, 0o755)
	}
	if err != nil {
		return fail("%v", err)
	}
	if program == "" {
		inner, err := agentproto.CleanArchivePath(c.Path)
		if err != nil {
			return fail("%v", err)
		}
		program = filepath.Join(target, filepath.FromSlash(inner))
		if err := makeExecutable(target, program); err != nil {
			return fail("%s in the archive: %v", c.Path, err)
		}
	}
	if err := checkProgram(dir, program); err != nil {
		return fail("%v", err)
	}
	return agentproto.MCPCompanionInstalled{Name: c.Name, Program: program, SHA256: sum}, nil
}

// fileSHA256 is the hex SHA-256 of a regular file, read without following a link.
func fileSHA256(name string) (string, error) {
	f, err := os.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return "", errors.New("not a regular file")
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func readFileLimit(name string, limit int64) ([]byte, error) {
	f, err := os.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err == nil && int64(len(b)) > limit {
		err = fmt.Errorf("larger than %d bytes", limit)
	}
	return b, err
}

var bsdChecksum = regexp.MustCompile(`^SHA256 ?\((.+)\) ?= ?([0-9A-Fa-f]{64})$`)

// checksumFor is the SHA-256 a checksum file lists for the file name: the line "<hash>  name"
// (or "<hash> *name", or BSD's "SHA256 (name) = <hash>"), or the file's only hash when it
// names no file.
func checksumFor(text, name string) (string, error) {
	type entry struct{ hash, file string }
	var entries []entry
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		var e entry
		if m := bsdChecksum.FindStringSubmatch(line); m != nil {
			e = entry{hash: m[2], file: m[1]}
		} else {
			fields := strings.Fields(line)
			e.hash = fields[0]
			if len(fields) > 1 {
				e.file = strings.TrimPrefix(strings.Join(fields[1:], " "), "*")
			}
		}
		e.hash = strings.ToLower(e.hash)
		if !agentproto.ValidSHA256(e.hash) {
			continue
		}
		if e.file != "" {
			e.file = path.Base(e.file)
		}
		if e.file == name {
			return e.hash, nil
		}
		entries = append(entries, e)
	}
	if len(entries) == 1 && entries[0].file == "" {
		return entries[0].hash, nil
	}
	if len(entries) == 0 {
		return "", errors.New("the checksum file lists no SHA-256")
	}
	return "", fmt.Errorf("the checksum file lists no SHA-256 for %s", name)
}

// copyFile copies a regular file to a new one of mode perm.
func copyFile(from, to string, perm fs.FileMode) error {
	src, err := os.OpenFile(from, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_TRUNC|syscall.O_NOFOLLOW, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(dst, src); err != nil {
		dst.Close()
		return err
	}
	if err := dst.Chmod(perm); err != nil {
		dst.Close()
		return err
	}
	return dst.Close()
}

// makeExecutable gives the program found in an unpacked archive its execute bits, once it
// resolves to a regular file below root.
func makeExecutable(root, program string) error {
	real, err := filepath.EvalSymlinks(program)
	if err != nil {
		return errors.New("the archive has no such file")
	}
	if !strings.HasPrefix(real, root+string(filepath.Separator)) {
		return errors.New("it leads out of the companion's directory")
	}
	fi, err := os.Lstat(real)
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return errors.New("not a regular file")
	}
	return os.Chmod(real, fi.Mode().Perm()|0o111)
}

// unpacker writes an archive's entries below root. Names are cleaned and may not leave root;
// no entry is written through a link; a hard link must name a file the archive made; and a
// symbolic link must lead to a place below root, which check tells once every entry is in.
type unpacker struct {
	root    string
	entries int
	bytes   int64
	links   []string
}

// target is where the entry named name goes, with its parent directories made: each must be
// a directory, not a link.
func (u *unpacker) target(name string) (string, error) {
	u.entries++
	if u.entries > maxArchiveEntries {
		return "", fmt.Errorf("the archive holds more than %d entries", maxArchiveEntries)
	}
	clean, err := agentproto.CleanArchivePath(name)
	if err != nil {
		return "", fmt.Errorf("the archive's entry %q leaves its directory", name)
	}
	parts := strings.Split(clean, "/")
	at := u.root
	for _, p := range parts[:len(parts)-1] {
		at = filepath.Join(at, p)
		fi, err := os.Lstat(at)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			if err := os.Mkdir(at, 0o755); err != nil {
				return "", err
			}
		case err != nil:
			return "", err
		case fi.Mode()&fs.ModeSymlink != 0:
			return "", fmt.Errorf("the archive's entry %q goes through a link", name)
		case !fi.IsDir():
			return "", fmt.Errorf("the archive's entry %q goes through a file", name)
		}
	}
	return filepath.Join(u.root, filepath.FromSlash(clean)), nil
}

func (u *unpacker) dir(name string) error {
	if strings.Trim(name, "./") == "" {
		return nil // the archive's own directory
	}
	at, err := u.target(name)
	if err != nil {
		return err
	}
	fi, err := os.Lstat(at)
	if err == nil && fi.IsDir() {
		return nil
	}
	if err == nil {
		return fmt.Errorf("the archive's entry %q is twice in it", name)
	}
	return os.Mkdir(at, 0o755)
}

func (u *unpacker) file(name string, mode fs.FileMode, r io.Reader) error {
	at, err := u.target(name)
	if err != nil {
		return err
	}
	perm := fs.FileMode(0o644)
	if mode&0o111 != 0 {
		perm = 0o755
	}
	f, err := os.OpenFile(at, os.O_WRONLY|os.O_CREATE|os.O_TRUNC|syscall.O_NOFOLLOW, perm)
	if err != nil {
		return fmt.Errorf("the archive's entry %q: %w", name, err)
	}
	n, err := io.Copy(f, io.LimitReader(r, maxArchiveBytes-u.bytes+1))
	u.bytes += n
	if err == nil && u.bytes > maxArchiveBytes {
		err = fmt.Errorf("the archive unpacks to more than %d MiB", maxArchiveBytes>>20)
	}
	if err == nil {
		err = f.Chmod(perm)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

func (u *unpacker) symlink(name, to string) error {
	at, err := u.target(name)
	if err != nil {
		return err
	}
	if to == "" || len(to) > maxArchiveLink || strings.ContainsRune(to, 0) || path.IsAbs(to) {
		return fmt.Errorf("the archive's link %q leads out of its directory", name)
	}
	if err := os.Symlink(to, at); err != nil {
		return err
	}
	u.links = append(u.links, at)
	return nil
}

func (u *unpacker) hardlink(name, to string) error {
	at, err := u.target(name)
	if err != nil {
		return err
	}
	from, err := u.target(to)
	if err != nil {
		return err
	}
	fi, err := os.Lstat(from)
	if err != nil || !fi.Mode().IsRegular() {
		return fmt.Errorf("the archive's link %q names no file of the archive", name)
	}
	return os.Link(from, at)
}

// check refuses the archive when one of its links leads out of root, or nowhere.
func (u *unpacker) check() error {
	root, err := filepath.EvalSymlinks(u.root)
	if err != nil {
		return err
	}
	for _, l := range u.links {
		real, err := filepath.EvalSymlinks(l)
		if err != nil {
			return fmt.Errorf("the archive's link %s leads nowhere", strings.TrimPrefix(l, u.root+"/"))
		}
		if real != root && !strings.HasPrefix(real, root+string(filepath.Separator)) {
			return fmt.Errorf("the archive's link %s leads out of its directory", strings.TrimPrefix(l, u.root+"/"))
		}
	}
	return nil
}

// untarGz unpacks a .tar.gz into root. Devices, pipes and the like are left out.
func untarGz(file, root string) error {
	f, err := os.OpenFile(file, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("the download isn't a .tar.gz: %w", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	u := &unpacker{root: root}
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("reading the archive: %w", err)
		}
		switch h.Typeflag {
		case tar.TypeDir:
			err = u.dir(h.Name)
		case tar.TypeReg:
			err = u.file(h.Name, fs.FileMode(h.Mode), tr)
		case tar.TypeSymlink:
			err = u.symlink(h.Name, h.Linkname)
		case tar.TypeLink:
			err = u.hardlink(h.Name, h.Linkname)
		default:
			continue
		}
		if err != nil {
			return err
		}
	}
	return u.check()
}

// unzip unpacks a .zip into root.
func unzip(file, root string) error {
	zr, err := zip.OpenReader(file)
	if err != nil {
		return fmt.Errorf("the download isn't a .zip: %w", err)
	}
	defer zr.Close()
	u := &unpacker{root: root}
	for _, zf := range zr.File {
		mode := zf.Mode()
		switch {
		case mode.IsDir():
			err = u.dir(zf.Name)
		case mode&fs.ModeSymlink != 0:
			var to []byte
			to, err = readZipEntry(zf, maxArchiveLink)
			if err == nil {
				err = u.symlink(zf.Name, string(to))
			}
		case mode.IsRegular():
			var r io.ReadCloser
			if r, err = zf.Open(); err == nil {
				err = u.file(zf.Name, mode, r)
				r.Close()
			}
		default:
			continue
		}
		if err != nil {
			return err
		}
	}
	return u.check()
}

func readZipEntry(zf *zip.File, limit int64) ([]byte, error) {
	r, err := zf.Open()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err == nil && int64(len(b)) > limit {
		err = errors.New("a link in the archive is too long")
	}
	return b, err
}

// recordedCompanion is the program the install of server recorded for companion name.
func recordedCompanion(rec agentproto.MCPRecord, name string) (string, bool) {
	i := slices.IndexFunc(rec.Companions, func(c agentproto.MCPCompanionInstalled) bool { return c.Name == name })
	if i < 0 {
		return "", false
	}
	return rec.Companions[i].Program, true
}
