package studiorepo

import (
	"path"

	"github.com/go-git/go-billy/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/format/objfile"
	"github.com/go-git/go-git/v5/plumbing/storer"
)

// ObjectSize is the size of object h, read from its header. go-git's own EncodedObjectSize
// leaves a loose object's file open until the garbage collector closes it, which on Windows
// keeps the repository from being removed; this reads a loose object's header itself and
// closes the file. A packed object's size is go-git's, which closes the pack.
func ObjectSize(s storer.EncodedObjectStorer, h plumbing.Hash) (int64, error) {
	if fs, ok := s.(interface{ Filesystem() billy.Filesystem }); ok {
		hex := h.String()
		if f, err := fs.Filesystem().Open(path.Join("objects", hex[:2], hex[2:])); err == nil {
			defer f.Close()
			r, err := objfile.NewReader(f)
			if err != nil {
				return 0, err
			}
			defer r.Close()
			_, size, err := r.Header()
			return size, err
		}
	}
	return s.EncodedObjectSize(h)
}
