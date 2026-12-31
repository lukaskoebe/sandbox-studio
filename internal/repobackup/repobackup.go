// Package repobackup copies the folder of Studio's repositories (gitreview's RepoDir) beside a
// copy of the database, and back. Git never changes an object or a pack once it is written, so a
// copy shares those files with the original through hard links and takes next to no space; refs,
// HEAD and config are copied.
package repobackup

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Suffix is what a copy of the repositories is named beside a copy of the database: x.db has
// x.repos.
const Suffix = ".repos"

// For is the repositories' copy that belongs to the database copy db.
func For(db string) string { return strings.TrimSuffix(db, ".db") + Suffix }

// Copy copies the repositories in src to dst, which must not exist; without a src there is
// nothing to copy, and no dst. A copy that didn't finish leaves only dst.tmp, which the next one
// replaces.
//
// Studio may be running: each repository's refs are read before its objects, and objects only
// ever come, so whatever a ref names is in the copy.
func Copy(src, dst string) error {
	if _, err := os.Stat(src); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if _, err := os.Lstat(dst); err == nil {
		return &fs.PathError{Op: "copy to", Path: dst, Err: fs.ErrExist}
	}
	tmp := dst + ".tmp"
	if err := os.RemoveAll(tmp); err != nil {
		return err
	}
	err := copyRepos(src, tmp)
	if err == nil {
		err = os.Rename(tmp, dst)
	}
	if err != nil {
		_ = os.RemoveAll(tmp)
	}
	return err
}

// copyRepos copies every *.git folder under src to the same place under dst.
func copyRepos(src, dst string) error {
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return err
	}
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if gone(err) && p != src {
			return nil // a teammate deleted meanwhile
		}
		if err != nil || !d.IsDir() || !strings.HasSuffix(p, ".git") {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		to := filepath.Join(dst, rel)
		if err := copyRepo(p, to); gone(err) {
			if _, serr := os.Stat(p); gone(serr) {
				return errors.Join(os.RemoveAll(to), fs.SkipDir)
			}
			return err
		} else if err != nil {
			return err
		}
		return fs.SkipDir
	})
}

func gone(err error) bool { return errors.Is(err, fs.ErrNotExist) }

// copyRepo copies one bare repository: what names objects first, then the objects.
func copyRepo(src, dst string) error {
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return err
	}
	// Loose refs before packed ones: a ref packed in between is then in one of them.
	for _, name := range []string{"refs", "packed-refs", "HEAD", "config"} {
		if err := tree(filepath.Join(src, name), filepath.Join(dst, name), false); err != nil {
			return err
		}
	}
	return tree(filepath.Join(src, "objects"), filepath.Join(dst, "objects"), true)
}

// tree copies the file or folder src to dst, its files as hard links with link where the disk
// can. A missing src is fine.
func tree(src, dst string, link bool) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if gone(err) {
			return nil
		}
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		to := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(to, 0o700)
		}
		// Half-written files: a ref's lock, git's and go-git's temporary objects.
		name := d.Name()
		if !d.Type().IsRegular() || strings.HasSuffix(name, ".lock") || strings.HasPrefix(name, "tmp") {
			return nil
		}
		if link && os.Link(p, to) == nil {
			return nil
		}
		if err := file(p, to); !gone(err) {
			return err
		}
		return nil
	})
}

func file(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	fi, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, fi.Mode().Perm()|0o200)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Sync(), out.Close())
}
