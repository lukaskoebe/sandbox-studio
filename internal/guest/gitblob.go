//go:build linux

package guest

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"hash"
	"path"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// One version of a changed file, for the Changes tab's diff to show the lines between its
// hunks (agentproto.FilesGitBlob). The diff's index line names both versions by object ID:
// git keeps the staged and committed ones, and the working tree's is the file itself, read
// only while it still hashes to that ID, so a file edited since never misaligns the diff.

// errBlobGone says neither git nor the working tree has the version any more.
var errBlobGone = errors.New("this version of the file is gone: it changed since the diff")

// gitBlob reads object req.Blob of repository req.Path, or else the working tree's req.File
// when it hashes to req.Blob. Git runs with fixed arguments and the ID checked to be whole
// hex, so nothing but an object is ever named.
func gitBlob(ctx context.Context, workspace string, owner [2]int, req agentproto.FilesRequest, git gitFunc) (agentproto.FilesReply, error) {
	ctx, cancel := context.WithTimeout(ctx, gitStatusTimeout)
	defer cancel()
	if !agentproto.IsObjectID(req.Blob) {
		return agentproto.FilesReply{}, errors.New("invalid object ID")
	}
	repo := "."
	if req.Path != "" {
		var err error
		if repo, err = cleanName(req.Path); err != nil {
			return agentproto.FilesReply{}, errors.New("invalid repository")
		}
	}
	dir := path.Join(workspace, repo)
	if out, err := git(ctx, dir, "cat-file", "-s", req.Blob); err == nil {
		size, perr := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
		if perr != nil {
			return agentproto.FilesReply{}, errors.New("git said no size")
		}
		if size > agentproto.MaxReadBytes {
			return agentproto.FilesReply{Size: size, TooLarge: true}, nil
		}
		data, err := git(ctx, dir, "cat-file", "blob", req.Blob)
		if err != nil {
			return agentproto.FilesReply{}, errors.New(gitError(ctx, err))
		}
		return blobReply(data), nil
	} else if ctx.Err() != nil {
		return agentproto.FilesReply{}, errors.New(gitError(ctx, err))
	}
	// Git doesn't keep it: the working tree's side of a change not staged.
	if req.File == "" {
		return agentproto.FilesReply{}, errBlobGone
	}
	file, err := cleanName(req.File)
	if err != nil {
		return agentproto.FilesReply{}, errors.New("invalid file")
	}
	root, err := unix.Open(workspace, unix.O_DIRECTORY|unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return agentproto.FilesReply{}, err
	}
	defer unix.Close(root)
	read, err := readFile(root, path.Join(repo, file), owner)
	if err != nil {
		return agentproto.FilesReply{}, errBlobGone
	}
	if read.Unreadable || read.TooLarge || read.Binary {
		return agentproto.FilesReply{Size: read.Size, TooLarge: read.TooLarge, Binary: read.Binary, Unreadable: read.Unreadable}, nil
	}
	if blobID(read.Data, len(req.Blob)) != req.Blob {
		return agentproto.FilesReply{}, errBlobGone
	}
	return blobReply(read.Data), nil
}

// blobReply is a version's text, or Binary.
func blobReply(data []byte) agentproto.FilesReply {
	reply := agentproto.FilesReply{Size: int64(len(data))}
	if !isText(data) {
		reply.Binary = true
		return reply
	}
	reply.MimeType = "text/plain; charset=utf-8"
	reply.Data = data
	return reply
}

// blobID is the ID git gives data as a blob: SHA-1's for an ID of 40 digits, SHA-256's for 64.
func blobID(data []byte, digits int) string {
	var h hash.Hash
	if digits == 64 {
		h = sha256.New()
	} else {
		h = sha1.New()
	}
	h.Write([]byte("blob " + strconv.Itoa(len(data)) + "\x00"))
	h.Write(data)
	return hex.EncodeToString(h.Sum(nil))
}
