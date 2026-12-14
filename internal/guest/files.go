//go:build linux

package guest

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// The chat's read-only file browser: lists directories and reads files of /workspace, of /tmp
// or of the whole computer. Paths resolve beneath the root without following any symlink;
// symlinks are listed as such and never opened. The guest runs as root, but a folder is only
// listed and a file only shown if the agent user may reach and read it: pictures in chat
// messages and files handed to a page come this way too, on the agent's word.

// files serves a KindFiles stream.
func (a *Agent) files(st net.Conn, br *bufio.Reader) error {
	var req agentproto.FilesRequest
	if err := readBody(br, 64<<10, &req); err != nil {
		return replyError(st, err)
	}
	switch req.Op {
	case agentproto.FilesIndex:
		return agentproto.WriteJSONLine(st, index(context.Background(), Workdir, a.git))
	case agentproto.FilesGit:
		return agentproto.WriteJSONLine(st, gitStatus(context.Background(), Workdir, a.git))
	case agentproto.FilesGitRemotes:
		return agentproto.WriteJSONLine(st, gitRemotes(context.Background(), Workdir, a.git))
	case agentproto.FilesGitDiff:
		reply, err := gitDiff(context.Background(), Workdir, req, a.git)
		if err != nil {
			return replyError(st, err)
		}
		return agentproto.WriteJSONLine(st, reply)
	case agentproto.FilesGitBlob:
		reply, err := gitBlob(context.Background(), Workdir, [2]int{int(a.user.uid), int(a.user.gid)}, req, a.git)
		if err != nil {
			return replyError(st, err)
		}
		return agentproto.WriteJSONLine(st, reply)
	}
	dir := Workdir
	switch req.Root {
	case "":
	case agentproto.FilesRootTmp:
		dir = "/tmp"
	case agentproto.FilesRootFS:
		dir = "/"
	default:
		return replyError(st, errors.New("unknown files root"))
	}
	reply, err := browse(dir, [2]int{int(a.user.uid), int(a.user.gid)}, req)
	if err != nil {
		return replyError(st, err)
	}
	reply.Root = req.Root
	return agentproto.WriteJSONLine(st, reply)
}

func browse(workspace string, owner [2]int, req agentproto.FilesRequest) (agentproto.FilesReply, error) {
	name := "."
	if req.Path != "" {
		var err error
		if name, err = cleanName(req.Path); err != nil {
			return agentproto.FilesReply{}, errors.New("invalid path")
		}
	}
	root, err := unix.Open(workspace, unix.O_DIRECTORY|unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return agentproto.FilesReply{}, err
	}
	defer unix.Close(root)
	switch req.Op {
	case agentproto.FilesList:
		reply, err := listDir(root, name, owner)
		// Claude Code's sign-in isn't listed: Studio never reads it (privatePath).
		reply.Entries = slices.DeleteFunc(reply.Entries, func(e agentproto.FileEntry) bool {
			return privatePath(filepath.Join(workspace, name, e.Name))
		})
		return reply, err
	case agentproto.FilesRead:
		if name == "." {
			return agentproto.FilesReply{}, errors.New("no file to read")
		}
		if privatePath(filepath.Join(workspace, name)) {
			return agentproto.FilesReply{}, errPrivate
		}
		return readFile(root, name, owner)
	case agentproto.FilesReadRange:
		if name == "." {
			return agentproto.FilesReply{}, errors.New("no file to read")
		}
		if privatePath(filepath.Join(workspace, name)) {
			return agentproto.FilesReply{}, errPrivate
		}
		return readRange(root, name, owner, req.Offset, req.Limit)
	case agentproto.FilesSpace:
		dir, err := unix.Openat2(root, name, beneath)
		if err != nil {
			return agentproto.FilesReply{}, browseError(err)
		}
		defer unix.Close(dir)
		free, err := freeSpace(dir)
		return agentproto.FilesReply{Free: free}, err
	}
	return agentproto.FilesReply{}, errors.New("unknown files op")
}

// browseError turns the errors of a symlink or a missing path into plain ones.
func browseError(err error) error {
	switch {
	case errors.Is(err, unix.ENOENT):
		return errors.New("no such file or directory")
	case errors.Is(err, unix.ELOOP), errors.Is(err, unix.EXDEV):
		return errors.New("the path goes through a symlink")
	case errors.Is(err, unix.ENOTDIR):
		return errors.New("not a directory")
	}
	return err
}

// errPrivate refuses Claude Code's sign-in, which stays in the computer: Studio never reads it.
var errPrivate = errors.New("this is Claude Code's sign-in, which stays in the computer: Studio doesn't read it")

// errUnreachable is a path through a folder the agent user may not search.
var errUnreachable = errors.New("the sandbox's user can't reach this path")

// reach opens the folder that holds name's last part beneath root, one folder at a time and
// without following a link, and returns it with that part ("." for the root itself). Each
// folder on the way must be one owner may search, as the kernel checks it for the agent user:
// a readable file in a folder it can't enter is out of its reach. The root isn't checked; the
// roots are folders every user may search.
func reach(root int, name string, owner [2]int) (int, string, error) {
	dir, err := unix.Openat2(root, ".", pathOnly)
	if err != nil {
		return -1, "", err
	}
	parts := strings.Split(name, "/")
	for _, part := range parts[:len(parts)-1] {
		next, err := unix.Openat2(dir, part, pathOnly)
		unix.Close(dir)
		if err != nil {
			return -1, "", err
		}
		dir = next
		var st unix.Stat_t
		if err := unix.Fstat(dir, &st); err != nil {
			unix.Close(dir)
			return -1, "", err
		}
		if !may(st, owner, 0o1) {
			unix.Close(dir)
			return -1, "", errUnreachable
		}
	}
	return dir, parts[len(parts)-1], nil
}

// pathOnly opens a folder to resolve names in and stat, not to read.
var pathOnly = &unix.OpenHow{
	Flags:   unix.O_PATH | unix.O_DIRECTORY | unix.O_CLOEXEC,
	Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_MAGICLINKS,
}

// readOnly opens a file to read without following a link or blocking on a FIFO.
var readOnly = &unix.OpenHow{
	Flags:   unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_NONBLOCK | unix.O_CLOEXEC,
	Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_MAGICLINKS,
}

// openReachable opens name beneath root with how, once reach found it within owner's reach.
func openReachable(root int, name string, owner [2]int, how *unix.OpenHow) (int, error) {
	dir, base, err := reach(root, name, owner)
	if err != nil {
		return -1, err
	}
	defer unix.Close(dir)
	return unix.Openat2(dir, base, how)
}

func listDir(root int, name string, owner [2]int) (agentproto.FilesReply, error) {
	fd, err := openReachable(root, name, owner, beneath)
	if errors.Is(err, errUnreachable) {
		return agentproto.FilesReply{}, errors.New("the sandbox's user can't reach this folder")
	}
	if err != nil {
		return agentproto.FilesReply{}, browseError(err)
	}
	f := os.NewFile(uintptr(fd), name)
	defer f.Close()
	var ds unix.Stat_t
	if err := unix.Fstat(fd, &ds); err != nil {
		return agentproto.FilesReply{}, err
	}
	if !may(ds, owner, 0o5) {
		return agentproto.FilesReply{}, errors.New("the sandbox's user can't read this folder")
	}
	names, err := f.Readdirnames(-1)
	if err != nil {
		return agentproto.FilesReply{}, err
	}
	var reply agentproto.FilesReply
	reply.Entries = []agentproto.FileEntry{}
	for _, n := range names {
		if name == "." && n == lostFound {
			continue
		}
		var fs unix.Stat_t
		if unix.Fstatat(fd, n, &fs, unix.AT_SYMLINK_NOFOLLOW) != nil {
			continue
		}
		e := agentproto.FileEntry{Name: n, Type: "other", ModTime: fs.Mtim.Sec}
		switch fs.Mode & unix.S_IFMT {
		case unix.S_IFREG:
			e.Type, e.Size = "file", fs.Size
		case unix.S_IFDIR:
			e.Type = "dir"
		case unix.S_IFLNK:
			e.Type = "symlink"
		}
		reply.Entries = append(reply.Entries, e)
	}
	slices.SortFunc(reply.Entries, func(a, b agentproto.FileEntry) int {
		if (a.Type == "dir") != (b.Type == "dir") {
			if a.Type == "dir" {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	if len(reply.Entries) > agentproto.MaxListEntries {
		reply.Entries, reply.Truncated = reply.Entries[:agentproto.MaxListEntries], true
	}
	return reply, nil
}

// previewable are the image types the browser shows; anything else that isn't text is
// only described.
var previewable = []string{"image/png", "image/jpeg", "image/gif", "image/webp"}

// readRange reads limit bytes of a file from offset, at most MaxRangeBytes, whatever it holds:
// the host puts a larger file together from its parts.
func readRange(root int, name string, owner [2]int, offset, limit int64) (agentproto.FilesReply, error) {
	if offset < 0 || limit < 0 {
		return agentproto.FilesReply{}, errors.New("invalid range")
	}
	fd, err := openReachable(root, name, owner, readOnly)
	if errors.Is(err, errUnreachable) {
		return agentproto.FilesReply{Unreadable: true}, nil // whether it is there is out of reach too
	}
	if err != nil {
		return agentproto.FilesReply{}, browseError(err)
	}
	f := os.NewFile(uintptr(fd), name)
	defer f.Close()
	var fs unix.Stat_t
	if err := unix.Fstat(fd, &fs); err != nil {
		return agentproto.FilesReply{}, err
	}
	if fs.Mode&unix.S_IFMT != unix.S_IFREG {
		return agentproto.FilesReply{}, errors.New("not a regular file")
	}
	if privateFile(fs) {
		return agentproto.FilesReply{}, errPrivate
	}
	reply := agentproto.FilesReply{Size: fs.Size}
	if !may(fs, owner, 0o4) {
		reply.Unreadable = true
		return reply, nil
	}
	data := make([]byte, min(limit, agentproto.MaxRangeBytes))
	n, err := f.ReadAt(data, offset)
	if err != nil && !errors.Is(err, io.EOF) {
		return agentproto.FilesReply{}, err
	}
	reply.Data = data[:n]
	return reply, nil
}

func readFile(root int, name string, owner [2]int) (agentproto.FilesReply, error) {
	fd, err := openReachable(root, name, owner, readOnly)
	if errors.Is(err, errUnreachable) {
		return agentproto.FilesReply{Unreadable: true}, nil // whether it is there is out of reach too
	}
	if err != nil {
		return agentproto.FilesReply{}, browseError(err)
	}
	f := os.NewFile(uintptr(fd), name)
	defer f.Close()
	var fs unix.Stat_t
	if err := unix.Fstat(fd, &fs); err != nil {
		return agentproto.FilesReply{}, err
	}
	if fs.Mode&unix.S_IFMT != unix.S_IFREG {
		return agentproto.FilesReply{}, errors.New("not a regular file")
	}
	if privateFile(fs) {
		return agentproto.FilesReply{}, errPrivate
	}
	reply := agentproto.FilesReply{Size: fs.Size}
	if !may(fs, owner, 0o4) {
		reply.Unreadable = true
		return reply, nil
	}
	if fs.Size > agentproto.MaxReadBytes {
		reply.TooLarge = true
		return reply, nil
	}
	data := make([]byte, agentproto.MaxReadBytes+1)
	n, err := readFull(f, data)
	if err != nil {
		return agentproto.FilesReply{}, err
	}
	if n > agentproto.MaxReadBytes {
		reply.TooLarge = true
		return reply, nil
	}
	data = data[:n]
	reply.Size = int64(n)
	reply.MimeType = http.DetectContentType(data)
	switch {
	case isText(data):
		reply.MimeType = "text/plain; charset=utf-8"
		reply.Data = data
	case slices.Contains(previewable, reply.MimeType):
		reply.Data = data
	default:
		reply.Binary = true
	}
	return reply, nil
}

// may reports whether owner (uid, gid) has the permission bits want (4 read, 2 write, 1 search)
// on a file, from its owner, group or other bits, as the kernel checks them. The agent user's
// other groups aren't counted.
func may(fs unix.Stat_t, owner [2]int, want uint32) bool {
	mode := fs.Mode
	switch {
	case owner[0] == 0:
		return true
	case int(fs.Uid) == owner[0]:
		return (mode>>6)&want == want
	case int(fs.Gid) == owner[1]:
		return (mode>>3)&want == want
	}
	return mode&want == want
}

// readFull reads until buf is full or the file ends.
func readFull(f *os.File, buf []byte) (int, error) {
	n := 0
	for n < len(buf) {
		m, err := f.Read(buf[n:])
		n += m
		if err != nil {
			if m == 0 && errors.Is(err, os.ErrClosed) {
				return n, err
			}
			break
		}
	}
	return n, nil
}
