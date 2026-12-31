package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/diskspace"
	"github.com/lukaskoebe/sandbox-studio/internal/repobackup"
)

// Backups has Open copy a database before it migrates it, so that an older Studio can run
// again on the copy: an older binary refuses the migrated database (ErrNewerSchema).
type Backups struct {
	// Dir holds the copies, <data>/backups.
	Dir string
	// Reuse is a copy of the database made moments ago, the in-app updater's: when it has the
	// database's schema it is linked into Dir instead of copied again.
	Reuse string
	// Repos is the folder of the Studio repositories, which each copy gets a copy of beside it
	// (internal/repobackup); empty: there are none.
	Repos string
	Log   *slog.Logger
}

// BackupsKept is how many of the copies made before a migration stay in Backups.Dir, besides
// the one from the oldest schema: the newest of each schema they were made from.
const BackupsKept = 3

// backupSlack is the room a copy leaves on the disk besides its own size: the migrations that
// follow it write too.
const backupSlack = 64 << 20

// freeSpace is diskspace.Free; tests replace it.
var freeSpace = diskspace.Free

// backupName matches the copies' names: the schema before and after the migration, and when
// it was made, which orders them. A copy is written as name.tmp and renamed when complete.
var backupName = regexp.MustCompile(`^studio-before-schema-(\d+)-to-(\d+)-(\d{8}T\d{6}Z)(?:-(\d+))?\.db$`)

// OpenBackedUp is Open for Studio's own database: one that an older Studio made is copied
// into b.Dir before its migrations run, and the errors about its schema name the copy to go
// back to. A new database, and one this binary already migrated, isn't copied.
func OpenBackedUp(ctx context.Context, path string, b Backups) (*Store, error) {
	return open(ctx, path, &b)
}

// backUp copies the database at path, now at schema from, into b.Dir before the migrations to
// schema to, prunes the older copies and returns the new one. It refuses when the disk hasn't
// room for the copy, rather than migrating without one.
func (s *Store) backUp(ctx context.Context, b *Backups, from, to int) (string, error) {
	name, err := newBackup(b.Dir, fmt.Sprintf("studio-before-schema-%d-to-%d", from, to))
	if err != nil {
		return "", err
	}
	if b.Reuse != "" && schemaOf(ctx, b.Reuse) == from && os.Link(b.Reuse, name) == nil {
		if err := os.Chmod(name, 0o600); err != nil {
			return "", err
		}
	} else if err := s.copyTo(ctx, b.Dir, name); err != nil {
		return "", err
	}
	if err := repobackup.Copy(b.Repos, repobackup.For(name)); err != nil {
		os.Remove(name)
		return "", fmt.Errorf("copy the Studio repositories: %w", err)
	}
	syncDir(b.Dir)
	pruneBackups(b.Dir)
	return name, nil
}

// BackUpBeforeGit copies the database, and the repositories beside it, before Studio moves
// teammates and environments into git (internal/gitdefault), and returns the copy. It stays.
func (s *Store) BackUpBeforeGit(ctx context.Context, b Backups) (string, error) {
	name, err := newBackup(b.Dir, "studio-before-git")
	if err != nil {
		return "", err
	}
	if err := s.copyTo(ctx, b.Dir, name); err != nil {
		return "", err
	}
	if err := repobackup.Copy(b.Repos, repobackup.For(name)); err != nil {
		os.Remove(name)
		return "", fmt.Errorf("copy the Studio repositories: %w", err)
	}
	syncDir(b.Dir)
	return name, nil
}

// newBackup is a free name for a copy in dir, which it makes: label, the time, and a number when
// one of that second is there.
func newBackup(dir, label string) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	base := filepath.Join(dir, label+"-"+time.Now().UTC().Format("20060102T150405Z"))
	name := base + ".db"
	for i := 2; fileExists(name) || fileExists(repobackup.For(name)); i++ {
		name = fmt.Sprintf("%s-%d.db", base, i)
	}
	return name, nil
}

// copyTo writes the database to name in dir, complete or not at all. It refuses when the disk
// hasn't room for it.
func (s *Store) copyTo(ctx context.Context, dir, name string) error {
	var pages, free, size int64
	if err := s.db.QueryRowContext(ctx, "SELECT * FROM pragma_page_count, pragma_freelist_count, pragma_page_size").Scan(&pages, &free, &size); err != nil {
		return err
	}
	need := uint64((pages-free)*size) + backupSlack
	if avail, err := freeSpace(dir); err == nil && avail < need {
		return fmt.Errorf("%s has %s free and the copy needs about %s. Free some space and start Studio again; the database is left as it was",
			dir, megabytes(avail), megabytes(need))
	}
	// A crash leaves at most a .tmp, which isn't taken for a copy and goes with the next prune.
	tmp := name + ".tmp"
	os.Remove(tmp)
	if err := s.writeCopy(ctx, tmp); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, name); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// writeCopy writes the database to path with VACUUM INTO, owner-only, and flushes it to disk.
func (s *Store) writeCopy(ctx context.Context, path string) error {
	if _, err := s.db.ExecContext(ctx, "VACUUM INTO ?", path); err != nil {
		return err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return err
	}
	if testPragmas != "" {
		return nil
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	err = f.Sync()
	return errors.Join(err, f.Close())
}

// syncDir flushes dir's entries, so a rename in it survives a crash. Windows can't sync a
// directory, and needn't.
func syncDir(dir string) {
	if f, err := os.Open(dir); err == nil {
		_ = f.Sync()
		f.Close()
	}
}

// pruneBackups removes the copies dir no longer needs, and any partial one. Of each schema the
// copies were made from only the newest stays, as it holds the latest changes; of those the
// newest BackupsKept stay, and the one from the oldest schema, so that a few quick upgrades
// still leave a copy that the Studio from before them opens.
func pruneBackups(dir string) {
	if tmps, err := filepath.Glob(filepath.Join(dir, "studio-before-schema-*.tmp")); err == nil {
		for _, t := range tmps {
			os.Remove(t)
		}
	}
	if tmps, err := filepath.Glob(filepath.Join(dir, "studio-before-schema-*"+repobackup.Suffix+".tmp")); err == nil {
		for _, t := range tmps {
			os.RemoveAll(t)
		}
	}
	copies := listBackups(dir)
	newest := map[int]string{}
	for _, c := range copies {
		newest[c.from] = c.name
	}
	var perSchema []backupFile
	for _, c := range copies {
		if newest[c.from] == c.name {
			perSchema = append(perSchema, c)
		}
	}
	keep := map[string]bool{}
	for _, c := range perSchema[max(0, len(perSchema)-BackupsKept):] {
		keep[c.name] = true
	}
	if len(perSchema) > 0 {
		oldest := slices.MinFunc(perSchema, func(a, b backupFile) int { return a.from - b.from })
		keep[oldest.name] = true
	}
	for _, c := range copies {
		if !keep[c.name] {
			os.Remove(filepath.Join(dir, c.name))
			os.RemoveAll(repobackup.For(filepath.Join(dir, c.name)))
		}
	}
}

type backupFile struct {
	name     string
	from, to int
	order    string
}

// listBackups returns the complete copies in dir, oldest first.
func listBackups(dir string) []backupFile {
	if dir == "" {
		return nil
	}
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
	slices.SortStableFunc(out, func(a, b backupFile) int { return strings.Compare(a.order, b.order) })
	return out
}

// backupFor returns the copy in dir to go back to for a binary that knows schema known: the
// newest made from known itself, else the newest from the highest schema below it, which
// loses the fewest changes; "" without one.
func backupFor(dir string, known int) string {
	best, bestFrom := "", -1
	for _, c := range listBackups(dir) {
		if c.from <= known && c.from >= bestFrom {
			best, bestFrom = filepath.Join(dir, c.name), c.from
		}
	}
	return best
}

// upgradeMarker, in the backups folder, names the copy made before migrations that haven't
// all run yet. It goes once they have; a start that finds it, on a database between that
// copy's schema and its target, finds one an earlier start left partly upgraded.
const upgradeMarker = "upgrading"

// earlierBackup returns the copy an earlier start made before it began migrating to schema to
// and stopped at current, or "" without one.
func earlierBackup(dir string, current, to int) string {
	name, err := os.ReadFile(filepath.Join(dir, upgradeMarker))
	if err != nil {
		return ""
	}
	for _, c := range listBackups(dir) {
		if c.name == strings.TrimSpace(string(name)) && c.to == to && c.from < current {
			return filepath.Join(dir, c.name)
		}
	}
	return ""
}

// markUpgrading records that the migrations after the copy backup are under way, or with ""
// that they are done.
func markUpgrading(dir, backup string) {
	path := filepath.Join(dir, upgradeMarker)
	if backup == "" {
		os.Remove(path)
		return
	}
	_ = os.WriteFile(path, []byte(filepath.Base(backup)+"\n"), 0o600)
}

// restoreHint tells how to go back to the copy backup of the database.
func restoreHint(backup string) string {
	return fmt.Sprintf("The database from before the upgrade is kept as %s. To go back to the older Studio: stop Studio, run `studio restore-data %s`, and start the older Studio; changes made since the copy are kept aside",
		backup, filepath.Base(backup))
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
	names, err := fs.Glob(migrationFS, "migrations/*.sql")
	return len(names), err
}

func fileExists(path string) bool {
	_, err := os.Lstat(path)
	return !errors.Is(err, fs.ErrNotExist)
}

func megabytes(n uint64) string {
	return strconv.FormatUint((n+(1<<20)-1)>>20, 10) + " MB"
}

// DataCopy is a copy of the database, and of the repositories beside it, to go back to.
type DataCopy struct {
	Path   string
	At     time.Time
	Schema int
	// Repos is the repositories' copy; empty when the copy has none, as one made before they
	// were copied too.
	Repos string
}

// DataCopies lists the copies in dirs, newest first.
func DataCopies(ctx context.Context, dirs ...string) []DataCopy {
	var out []DataCopy
	for _, dir := range dirs {
		names, _ := filepath.Glob(filepath.Join(dir, "studio-*.db"))
		for _, p := range names {
			if c, err := dataCopy(ctx, p); err == nil {
				out = append(out, c)
			}
		}
	}
	slices.SortStableFunc(out, func(a, b DataCopy) int { return b.At.Compare(a.At) })
	return out
}

func dataCopy(ctx context.Context, path string) (DataCopy, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return DataCopy{}, err
	}
	c := DataCopy{Path: path, At: fi.ModTime(), Schema: schemaOf(ctx, path)}
	if c.Schema <= 0 {
		return c, fmt.Errorf("%s isn't a copy of Studio's database", path)
	}
	if _, err := os.Stat(repobackup.For(path)); err == nil {
		c.Repos = repobackup.For(path)
	}
	return c, nil
}

// RestoreData puts the copy at from in place of the database db and, if it has them, of the
// repositories in repos, with Studio stopped. What was there moves to a new folder in backups,
// which it returns; the copy stays. Everything is written beside its place first, so a full disk
// changes nothing.
func RestoreData(ctx context.Context, from, db, repos, backups string) (DataCopy, string, error) {
	c, err := dataCopy(ctx, from)
	if err != nil {
		return c, "", err
	}
	newDB, newRepos := db+".restore", repos+".restore"
	clean := func() error { return errors.Join(os.RemoveAll(newDB), os.RemoveAll(newRepos)) }
	if err := clean(); err != nil {
		return c, "", err
	}
	defer func() { _ = clean() }()
	if err := copyFile(from, newDB); err != nil {
		return c, "", err
	}
	if c.Repos != "" {
		if err := repobackup.Copy(c.Repos, newRepos); err != nil {
			return c, "", err
		}
	}
	aside := filepath.Join(backups, "replaced-"+time.Now().UTC().Format("20060102T150405Z"))
	for base, i := aside, 2; fileExists(aside); i++ {
		aside = fmt.Sprintf("%s-%d", base, i)
	}
	if err := os.MkdirAll(aside, 0o700); err != nil {
		return c, "", err
	}
	type move struct{ from, to string }
	moves := []move{{db, filepath.Join(aside, "studio.db")}, {db + "-wal", filepath.Join(aside, "studio.db-wal")}, {db + "-shm", filepath.Join(aside, "studio.db-shm")}}
	if c.Repos != "" {
		moves = append(moves, move{repos, filepath.Join(aside, "studio-repos")}, move{newRepos, repos})
	}
	moves = append(moves, move{newDB, db})
	for i, m := range moves {
		err := os.Rename(m.from, m.to)
		if err == nil || errors.Is(err, fs.ErrNotExist) && m.from != newDB && m.from != newRepos {
			continue
		}
		// All of it or none: what moved goes back.
		for _, m := range slices.Backward(moves[:i]) {
			if fileExists(m.to) {
				err = errors.Join(err, os.Rename(m.to, m.from))
			}
		}
		return c, aside, err
	}
	syncDir(filepath.Dir(db))
	return c, aside, nil
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Sync(), out.Close())
}
