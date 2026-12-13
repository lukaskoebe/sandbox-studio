package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/diskspace"
)

// Backups has Open copy a database before it migrates it, so that an older Studio can run
// again on the copy: an older binary refuses the migrated database (ErrNewerSchema).
type Backups struct {
	// Dir holds the copies, <data>/backups.
	Dir string
	// Reuse is a copy of the database made moments ago, the in-app updater's: when it has the
	// database's schema it is linked into Dir instead of copied again.
	Reuse string
	Log   *slog.Logger
}

// BackupsKept is how many of the copies made before a migration stay in Backups.Dir.
const BackupsKept = 3

// backupSlack is the room a copy leaves on the disk besides its own size: the migrations that
// follow it write too.
const backupSlack = 64 << 20

// freeSpace is diskspace.Free; tests replace it.
var freeSpace = diskspace.Free

// backupName matches the copies' names: the schema before and after the migration, and when
// it was made, which orders them.
var backupName = regexp.MustCompile(`^studio-before-schema-(\d+)-to-(\d+)-(\d{8}T\d{6}Z)(?:-(\d+))?\.db$`)

// OpenBackedUp is Open for Studio's own database: one that an older Studio made is copied
// into b.Dir before its migrations run, and the errors about its schema name the copy to go
// back to. A new database, and one this binary already migrated, isn't copied.
func OpenBackedUp(ctx context.Context, path string, b Backups) (*Store, error) {
	return open(ctx, path, &b)
}

// backUp copies the database at path, now at schema from, into b.Dir before the migrations to
// schema to, keeps the newest BackupsKept copies and returns the new one. It refuses when the
// disk hasn't room for the copy, rather than migrating without one.
func (s *Store) backUp(ctx context.Context, b *Backups, from, to int) (string, error) {
	if err := os.MkdirAll(b.Dir, 0o700); err != nil {
		return "", err
	}
	stamp := time.Now().UTC().Format("20060102T150405Z")
	name := filepath.Join(b.Dir, fmt.Sprintf("studio-before-schema-%d-to-%d-%s.db", from, to, stamp))
	for i := 2; fileExists(name); i++ {
		name = filepath.Join(b.Dir, fmt.Sprintf("studio-before-schema-%d-to-%d-%s-%d.db", from, to, stamp, i))
	}
	if b.Reuse != "" && schemaOf(ctx, b.Reuse) == from && os.Link(b.Reuse, name) == nil {
		pruneBackups(b.Dir)
		return name, nil
	}
	var pages, free, size int64
	if err := s.db.QueryRowContext(ctx, "SELECT * FROM pragma_page_count, pragma_freelist_count, pragma_page_size").Scan(&pages, &free, &size); err != nil {
		return "", err
	}
	need := uint64((pages-free)*size) + backupSlack
	if avail, err := freeSpace(b.Dir); err == nil && avail < need {
		return "", fmt.Errorf("%s has %s free and the copy needs about %s. Free some space and start Studio again; the database is left as it was",
			b.Dir, megabytes(avail), megabytes(need))
	}
	if _, err := s.db.ExecContext(ctx, "VACUUM INTO ?", name); err != nil {
		os.Remove(name)
		return "", err
	}
	if err := os.Chmod(name, 0o600); err != nil {
		return "", err
	}
	pruneBackups(b.Dir)
	return name, nil
}

// pruneBackups removes all but the newest BackupsKept copies in dir.
func pruneBackups(dir string) {
	copies := listBackups(dir)
	if len(copies) <= BackupsKept {
		return
	}
	for _, c := range copies[:len(copies)-BackupsKept] {
		os.Remove(filepath.Join(dir, c.name))
	}
}

type backupFile struct {
	name     string
	from, to int
	order    string
}

// listBackups returns the copies in dir, oldest first.
func listBackups(dir string) []backupFile {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []backupFile
	for _, e := range entries {
		m := backupName.FindStringSubmatch(e.Name())
		if m == nil || !e.Type().IsRegular() {
			continue
		}
		from, _ := strconv.Atoi(m[1])
		to, _ := strconv.Atoi(m[2])
		n, _ := strconv.Atoi(m[4])
		out = append(out, backupFile{e.Name(), from, to, fmt.Sprintf("%s-%06d", m[3], n)})
	}
	slices.SortStableFunc(out, func(a, b backupFile) int {
		if a.order < b.order {
			return -1
		}
		if a.order > b.order {
			return 1
		}
		return 0
	})
	return out
}

// backupFor returns the newest copy in dir that a binary knowing schema known can open, the
// one made before a migration from known itself first; "" without one.
func backupFor(dir string, known int) string {
	best, bestFrom := "", -1
	for _, c := range listBackups(dir) {
		if c.from <= known && c.from >= bestFrom {
			best, bestFrom = filepath.Join(dir, c.name), c.from
		}
	}
	return best
}

// restoreHint tells how to go back to the copy backup of the database at path.
func restoreHint(backup, path string) string {
	return fmt.Sprintf("The database from before the upgrade is kept as %s. To go back to the older Studio: stop Studio, copy that file over %s, delete %s-wal and %s-shm if they are there, and start the older Studio; changes made since the copy are lost",
		backup, path, path, path)
}

// schemaOf is the schema version of the database at path, read only; -1 if it can't be read.
func schemaOf(ctx context.Context, path string) int {
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		return -1
	}
	defer db.Close()
	var v int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&v); err != nil {
		return -1
	}
	return v
}

func migrationCount() (int, error) {
	names, err := fs.Glob(migrations, "migrations/*.sql")
	return len(names), err
}

func fileExists(path string) bool {
	_, err := os.Lstat(path)
	return !errors.Is(err, fs.ErrNotExist)
}

func megabytes(n uint64) string {
	return strconv.FormatUint((n+(1<<20)-1)>>20, 10) + " MB"
}
