//go:build linux

package guest

import (
	"bufio"
	"cmp"
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// mcpFile serves a KindMCPFile stream: a file for an MCP server's tools, in this broker VM.
func (a *Agent) mcpFile(st net.Conn, br *bufio.Reader) error {
	a.mcpPut.Lock()
	defer a.mcpPut.Unlock()
	dir, owner := agentproto.MCPFilesDir, [2]int{int(a.user.uid), int(a.user.gid)}
	err := os.Mkdir(dir, 0o755)
	if err == nil {
		err = os.Chown(dir, owner[0], owner[1])
	}
	if err != nil && !errors.Is(err, fs.ErrExist) {
		return replyError(st, err)
	}
	if err := pruneMCPFiles(dir, time.Now()); err != nil {
		a.log.Warn("removing old files of an MCP server", "err", err)
	}
	return serveUpload(st, br, dir, "", owner)
}

// pruneMCPFiles removes the folders of dir whose copies are too old, and the oldest until there
// is room for one more file.
func pruneMCPFiles(dir string, now time.Time) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	type folder struct {
		path string
		at   time.Time
		size int64
	}
	var list []folder
	var total int64
	for _, e := range entries {
		f := folder{path: filepath.Join(dir, e.Name())}
		if info, err := e.Info(); err == nil {
			f.at = info.ModTime()
		}
		// The walk follows no symlink.
		_ = filepath.WalkDir(f.path, func(_ string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if info, err := d.Info(); err == nil {
				f.size += info.Size()
			}
			return nil
		})
		total += f.size
		list = append(list, f)
	}
	slices.SortFunc(list, func(a, b folder) int { return cmp.Or(a.at.Compare(b.at), cmp.Compare(a.path, b.path)) })
	var errs []error
	for _, f := range list {
		if now.Sub(f.at) < agentproto.MCPFileDays*24*time.Hour && total <= agentproto.MaxMCPFiles-agentproto.MaxMCPFile {
			break
		}
		if err := os.RemoveAll(f.path); err != nil {
			errs = append(errs, err)
			continue
		}
		total -= f.size
	}
	return errors.Join(errs...)
}
