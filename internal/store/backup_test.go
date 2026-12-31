package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/fstest"
)

// fakeMigrations has Open apply n small migrations instead of Studio's, so that the tests of
// the copies stay fast; migration failing (0: none) fails.
func fakeMigrations(t *testing.T, n, failing int) {
	t.Helper()
	fsys := fstest.MapFS{}
	for i := 1; i <= n; i++ {
		body := fmt.Sprintf("CREATE TABLE t%d (id INTEGER PRIMARY KEY, v TEXT); INSERT INTO t%d (v) VALUES ('row');", i, i)
		if i == failing {
			body = "INSERT INTO missing VALUES (1);"
		}
		fsys[fmt.Sprintf("migrations/%03d_t.sql", i)] = &fstest.MapFile{Data: []byte(body)}
	}
	old, pragmas := migrationFS, testPragmas
	migrationFS, testPragmas = fsys, "&_pragma=synchronous(OFF)"
	t.Cleanup(func() { migrationFS, testPragmas = old, pragmas })
}

// oldDatabase makes a database at path that an older Studio, knowing version migrations,
// left behind.
func oldDatabase(t *testing.T, path string, version int) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=synchronous(OFF)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	if err := s.migrateTo(context.Background(), version); err != nil {
		t.Fatal(err)
	}
	db.Close()
}

func setUserVersion(t *testing.T, path string, v int) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(fmt.Sprintf("PRAGMA user_version = %d", v)); err != nil {
		t.Fatal(err)
	}
}

func backupFiles(dir string) []string {
	var names []string
	for _, c := range listBackups(dir) {
		names = append(names, c.name)
	}
	return names
}

func touch(t *testing.T, dir string, names ...string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func openBackedUp(t *testing.T, path, dir string) error {
	t.Helper()
	st, err := OpenBackedUp(context.Background(), path, Backups{Dir: dir})
	if err == nil {
		st.Close()
	}
	return err
}

// A database an older Studio made is copied before its migrations run, and the copy opens
// at the old schema with the old rows.
func TestOpenBackedUpCopiesBeforeMigrating(t *testing.T) {
	fakeMigrations(t, 5, 0)
	ctx := context.Background()
	data := t.TempDir()
	path, dir := filepath.Join(data, "studio.db"), filepath.Join(data, "backups")
	oldDatabase(t, path, 2)
	if err := openBackedUp(t, path, dir); err != nil {
		t.Fatal(err)
	}
	names := backupFiles(dir)
	if len(names) != 1 || !strings.HasPrefix(names[0], "studio-before-schema-2-to-5-") {
		t.Fatalf("copies: %v", names)
	}
	copied := filepath.Join(dir, names[0])
	if v := schemaOf(ctx, copied); v != 2 {
		t.Fatalf("the copy's schema is %d", v)
	}
	if fi, err := os.Stat(copied); err != nil || runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Fatalf("the copy: %v %v", fi.Mode(), err)
	}
	db, _ := sql.Open("sqlite", "file:"+copied+"?mode=ro")
	defer db.Close()
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM t2`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("the copy's rows: %d %v", n, err)
	}
	if tmps, _ := filepath.Glob(filepath.Join(dir, "*.tmp")); len(tmps) != 0 {
		t.Fatalf("left over: %v", tmps)
	}
	// Opening the migrated database again copies nothing.
	if err := openBackedUp(t, path, dir); err != nil {
		t.Fatal(err)
	}
	if names := backupFiles(dir); len(names) != 1 {
		t.Fatalf("copies after a second start: %v", names)
	}
}

// A new database has nothing to copy.
func TestOpenBackedUpNewDatabase(t *testing.T) {
	fakeMigrations(t, 3, 0)
	data := t.TempDir()
	path, dir := filepath.Join(data, "studio.db"), filepath.Join(data, "backups")
	for range 2 {
		if err := openBackedUp(t, path, dir); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("backups folder: %v", err)
	}
}

// Of each schema only the newest copy stays, of those the newest BackupsKept and the one from
// the oldest schema; other files stay, and a partial copy goes.
func TestOpenBackedUpPrunes(t *testing.T) {
	fakeMigrations(t, 9, 0)
	data := t.TempDir()
	path, dir := filepath.Join(data, "studio.db"), filepath.Join(data, "backups")
	touch(t, dir,
		"studio-before-schema-1-to-3-20250101T000000Z.db",
		"studio-before-schema-3-to-5-20250201T000000Z.db",
		"studio-before-schema-5-to-6-20250301T000000Z.db",
		"studio-before-schema-6-to-8-20250401T000000Z.db",
		"studio-before-schema-6-to-8-20250401T000000Z-2.db",
		"studio-before-schema-8-to-9-20250501T000000Z.db.tmp",
		"notes.txt",
	)
	if got := backupFiles(dir); len(got) != 5 {
		t.Fatalf("a partial copy is listed: %v", got)
	}
	oldDatabase(t, path, 8)
	if err := openBackedUp(t, path, dir); err != nil {
		t.Fatal(err)
	}
	names := backupFiles(dir)
	if len(names) != 4 || names[0] != "studio-before-schema-1-to-3-20250101T000000Z.db" ||
		names[1] != "studio-before-schema-5-to-6-20250301T000000Z.db" ||
		names[2] != "studio-before-schema-6-to-8-20250401T000000Z-2.db" || !strings.HasPrefix(names[3], "studio-before-schema-8-to-9-") {
		t.Fatalf("copies: %v", names)
	}
	if _, err := os.Stat(filepath.Join(dir, "notes.txt")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "studio-before-schema-8-to-9-20250501T000000Z.db.tmp")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the partial copy: %v", err)
	}
}

// Migrations commit one by one, so a failed start leaves the database partly upgraded. The
// starts after it keep the copy from before the first, which the older Studio opens, instead
// of copying the partly upgraded database and pruning that copy away.
func TestOpenBackedUpKeepsTheCopyFromBeforeAFailedStart(t *testing.T) {
	fakeMigrations(t, 6, 5)
	ctx := context.Background()
	data := t.TempDir()
	path, dir := filepath.Join(data, "studio.db"), filepath.Join(data, "backups")
	oldDatabase(t, path, 2)
	var first string
	for start := range 5 {
		err := openBackedUp(t, path, dir)
		names := backupFiles(dir)
		if err == nil || len(names) != 1 || !strings.HasPrefix(names[0], "studio-before-schema-2-to-6-") {
			t.Fatalf("start %d: %v; copies %v", start, err, names)
		}
		first = filepath.Join(dir, names[0])
		if !strings.Contains(err.Error(), "kept as "+first) {
			t.Fatalf("start %d names another copy: %v", start, err)
		}
		if v := schemaOf(ctx, path); v != 4 {
			t.Fatalf("start %d left schema %d", start, v)
		}
	}
	// The older Studio, knowing schema 2, is pointed at it.
	fakeMigrations(t, 2, 0)
	if err := openBackedUp(t, path, dir); !errors.Is(err, ErrNewerSchema) || !strings.Contains(err.Error(), "kept as "+first) {
		t.Fatalf("older Studio: %v", err)
	}
	// Once the migrations go through, the marker goes: a database later found between that
	// copy's schemas, such as one restored from another copy, is copied afresh.
	fakeMigrations(t, 6, 0)
	if err := openBackedUp(t, path, dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, upgradeMarker)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("marker: %v", err)
	}
	restored := filepath.Join(data, "restored.db")
	oldDatabase(t, restored, 3)
	if err := openBackedUp(t, restored, dir); err != nil {
		t.Fatal(err)
	}
	if names := backupFiles(dir); len(names) != 2 || !strings.HasPrefix(names[1], "studio-before-schema-3-to-6-") {
		t.Fatalf("copies: %v", names)
	}
}

// Without room for the copy, the database isn't migrated.
func TestOpenBackedUpRefusesWithoutSpace(t *testing.T) {
	fakeMigrations(t, 4, 0)
	ctx := context.Background()
	data := t.TempDir()
	path, dir := filepath.Join(data, "studio.db"), filepath.Join(data, "backups")
	oldDatabase(t, path, 2)
	defer func(f func(string) (uint64, error)) { freeSpace = f }(freeSpace)
	freeSpace = func(string) (uint64, error) { return 10 << 20, nil }
	err := openBackedUp(t, path, dir)
	if err == nil || !strings.Contains(err.Error(), "10 MB free") || !strings.Contains(err.Error(), dir) {
		t.Fatalf("open: %v", err)
	}
	if v := schemaOf(ctx, path); v != 2 {
		t.Fatalf("the database was migrated to %d", v)
	}
	if names := backupFiles(dir); len(names) != 0 {
		t.Fatalf("copies: %v", names)
	}
}

// The older Studio, refusing the migrated database, names the copy to go back to, from Open
// and from SchemaFits (studio restart).
func TestNewerSchemaNamesTheBackup(t *testing.T) {
	fakeMigrations(t, 4, 0)
	ctx := context.Background()
	data := t.TempDir()
	path, dir := filepath.Join(data, "studio.db"), filepath.Join(data, "backups")
	oldDatabase(t, path, 4)
	want := "studio-before-schema-4-to-8-20260101T000000Z.db"
	touch(t, dir, want, "studio-before-schema-8-to-9-20260201T000000Z.db", "studio-before-schema-3-to-4-20250101T000000Z.db")
	setUserVersion(t, path, 9)
	hint := "kept as " + filepath.Join(dir, want) + ". To go back to the older Studio: stop Studio, run `studio restore-data " + want + "`"
	if err := openBackedUp(t, path, dir); !errors.Is(err, ErrNewerSchema) || !strings.Contains(err.Error(), hint) {
		t.Fatalf("open: %v", err)
	}
	if err := SchemaFits(ctx, path, dir); !errors.Is(err, ErrNewerSchema) || !strings.Contains(err.Error(), hint) {
		t.Fatalf("schema fits: %v", err)
	}
	// Without one from its own schema, the newest from below it.
	if err := os.Remove(filepath.Join(dir, want)); err != nil {
		t.Fatal(err)
	}
	if err := SchemaFits(ctx, path, dir); !strings.Contains(err.Error(), "studio-before-schema-3-to-4-") {
		t.Fatalf("schema fits: %v", err)
	}
}

// The in-app updater's copy, made moments before, is linked rather than copied again, and
// made owner-only.
func TestOpenBackedUpReusesTheUpdatersCopy(t *testing.T) {
	fakeMigrations(t, 5, 0)
	ctx := context.Background()
	data := t.TempDir()
	path, dir := filepath.Join(data, "studio.db"), filepath.Join(data, "backups")
	oldDatabase(t, path, 2)
	reuse := filepath.Join(data, "updater.db")
	db, _ := sql.Open("sqlite", "file:"+path)
	if _, err := db.Exec("VACUUM INTO ?", reuse); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if err := os.Chmod(reuse, 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := OpenBackedUp(ctx, path, Backups{Dir: dir, Reuse: reuse})
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	names := backupFiles(dir)
	if len(names) != 1 {
		t.Fatalf("copies: %v", names)
	}
	a, _ := os.Stat(reuse)
	b, _ := os.Stat(filepath.Join(dir, names[0]))
	if !os.SameFile(a, b) {
		t.Fatal("the updater's copy was copied again")
	}
	if runtime.GOOS != "windows" && b.Mode().Perm() != 0o600 {
		t.Fatalf("the linked copy's mode is %v", b.Mode())
	}

	// One of another schema is copied afresh.
	other := filepath.Join(data, "other.db")
	oldDatabase(t, other, 3)
	st, err = OpenBackedUp(ctx, other, Backups{Dir: dir, Reuse: reuse})
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	names = backupFiles(dir)
	b, _ = os.Stat(filepath.Join(dir, names[len(names)-1]))
	if len(names) != 2 || os.SameFile(a, b) || schemaOf(ctx, filepath.Join(dir, names[1])) != 3 {
		t.Fatalf("copies: %v", names)
	}
}

// A copy made before a migration has the repositories beside it, goes with them, and puts both
// back, keeping what was there.
func TestRestoreData(t *testing.T) {
	fakeMigrations(t, 5, 0)
	ctx := context.Background()
	data := t.TempDir()
	path, dir, repos := filepath.Join(data, "studio.db"), filepath.Join(data, "backups"), filepath.Join(data, "studio-repos")
	oldDatabase(t, path, 2)
	head := filepath.Join(repos, "env", "iris.git", "HEAD")
	write := func(s string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(head), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(head, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(p string) string {
		b, _ := os.ReadFile(p)
		return string(b)
	}
	write("before")
	st, err := OpenBackedUp(ctx, path, Backups{Dir: dir, Repos: repos})
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	write("after")
	copies := DataCopies(ctx, dir)
	if len(copies) != 1 || copies[0].Schema != 2 || copies[0].Repos == "" {
		t.Fatalf("copies: %+v", copies)
	}
	_, aside, err := RestoreData(ctx, copies[0].Path, path, repos, dir)
	if err != nil {
		t.Fatal(err)
	}
	if v := schemaOf(ctx, path); v != 2 {
		t.Errorf("the database is at schema %d", v)
	}
	if got := read(head); got != "before" {
		t.Errorf("the repository says %q", got)
	}
	if v := schemaOf(ctx, filepath.Join(aside, "studio.db")); v != 5 {
		t.Errorf("the database kept aside is at schema %d", v)
	}
	if got := read(filepath.Join(aside, "studio-repos", "env", "iris.git", "HEAD")); got != "after" {
		t.Errorf("the repository kept aside says %q", got)
	}
	// Something else changes nothing.
	other := filepath.Join(data, "notes.db")
	if err := os.WriteFile(other, []byte("no database"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := RestoreData(ctx, other, path, repos, dir); err == nil || read(head) != "before" {
		t.Errorf("restored from something else: %v", err)
	}
}
