package store

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// oldDatabase makes a database at path that an older Studio, knowing version migrations,
// left behind.
func oldDatabase(t *testing.T, path string, version int) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	if err := s.migrateTo(context.Background(), version); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO environments (id, name, created_at) VALUES ('env', 'Default', 1)`); err != nil {
		t.Fatal(err)
	}
	db.Close()
}

func backupFiles(t *testing.T, dir string) []string {
	t.Helper()
	var names []string
	for _, c := range listBackups(dir) {
		names = append(names, c.name)
	}
	return names
}

// A database an older Studio made is copied before its migrations run, and the copy opens
// at the old schema with the old rows.
func TestOpenBackedUpCopiesBeforeMigrating(t *testing.T) {
	ctx := context.Background()
	data := t.TempDir()
	path, dir := filepath.Join(data, "studio.db"), filepath.Join(data, "backups")
	oldDatabase(t, path, 20)
	st, err := OpenBackedUp(ctx, path, Backups{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	known, _ := migrationCount()
	names := backupFiles(t, dir)
	if len(names) != 1 || !strings.HasPrefix(names[0], "studio-before-schema-20-to-"+strconv.Itoa(known)+"-") {
		t.Fatalf("copies: %v", names)
	}
	copied := filepath.Join(dir, names[0])
	if v := schemaOf(ctx, copied); v != 20 {
		t.Fatalf("the copy's schema is %d", v)
	}
	if fi, err := os.Stat(copied); err != nil || runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Fatalf("the copy: %v %v", fi.Mode(), err)
	}
	db, _ := sql.Open("sqlite", "file:"+copied+"?mode=ro")
	defer db.Close()
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM environments`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("the copy's rows: %d %v", n, err)
	}
	// Opening the migrated database again copies nothing.
	st, err = OpenBackedUp(ctx, path, Backups{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	if names := backupFiles(t, dir); len(names) != 1 {
		t.Fatalf("copies after a second start: %v", names)
	}
}

// A new database has nothing to copy.
func TestOpenBackedUpNewDatabase(t *testing.T) {
	data := t.TempDir()
	path, dir := filepath.Join(data, "studio.db"), filepath.Join(data, "backups")
	for range 2 {
		st, err := OpenBackedUp(context.Background(), path, Backups{Dir: dir})
		if err != nil {
			t.Fatal(err)
		}
		st.Close()
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("backups folder: %v", err)
	}
}

// Only the newest BackupsKept copies stay; other files in the folder are left alone.
func TestOpenBackedUpKeepsThree(t *testing.T) {
	data := t.TempDir()
	path, dir := filepath.Join(data, "studio.db"), filepath.Join(data, "backups")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		"studio-before-schema-5-to-9-20250101T000000Z.db",
		"studio-before-schema-9-to-12-20250201T000000Z.db",
		"studio-before-schema-12-to-15-20250301T000000Z.db",
		"studio-before-schema-12-to-15-20250301T000000Z-2.db",
		"notes.txt",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	oldDatabase(t, path, 15)
	st, err := OpenBackedUp(context.Background(), path, Backups{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	names := backupFiles(t, dir)
	if len(names) != BackupsKept || names[0] != "studio-before-schema-12-to-15-20250301T000000Z.db" ||
		names[1] != "studio-before-schema-12-to-15-20250301T000000Z-2.db" || !strings.HasPrefix(names[2], "studio-before-schema-15-to-") {
		t.Fatalf("copies: %v", names)
	}
	if _, err := os.Stat(filepath.Join(dir, "notes.txt")); err != nil {
		t.Fatal(err)
	}
}

// Without room for the copy, the database isn't migrated.
func TestOpenBackedUpRefusesWithoutSpace(t *testing.T) {
	ctx := context.Background()
	data := t.TempDir()
	path, dir := filepath.Join(data, "studio.db"), filepath.Join(data, "backups")
	oldDatabase(t, path, 20)
	defer func(f func(string) (uint64, error)) { freeSpace = f }(freeSpace)
	freeSpace = func(string) (uint64, error) { return 10 << 20, nil }
	_, err := OpenBackedUp(ctx, path, Backups{Dir: dir})
	if err == nil || !strings.Contains(err.Error(), "10 MB free") || !strings.Contains(err.Error(), dir) {
		t.Fatalf("open: %v", err)
	}
	if v := schemaOf(ctx, path); v != 20 {
		t.Fatalf("the database was migrated to %d", v)
	}
	if names := backupFiles(t, dir); len(names) != 0 {
		t.Fatalf("copies: %v", names)
	}
}

// The older Studio, refusing the migrated database, names the copy to go back to.
func TestNewerSchemaNamesTheBackup(t *testing.T) {
	ctx := context.Background()
	data := t.TempDir()
	path, dir := filepath.Join(data, "studio.db"), filepath.Join(data, "backups")
	known, _ := migrationCount()
	oldDatabase(t, path, known)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	want := "studio-before-schema-" + strconv.Itoa(known) + "-to-" + strconv.Itoa(known+4) + "-20260101T000000Z.db"
	for _, name := range []string{
		want,
		"studio-before-schema-" + strconv.Itoa(known+4) + "-to-" + strconv.Itoa(known+5) + "-20260201T000000Z.db",
		"studio-before-schema-3-to-" + strconv.Itoa(known) + "-20250101T000000Z.db",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	db, _ := sql.Open("sqlite", "file:"+path)
	if _, err := db.Exec("PRAGMA user_version = " + strconv.Itoa(known+5)); err != nil {
		t.Fatal(err)
	}
	db.Close()
	_, err := OpenBackedUp(ctx, path, Backups{Dir: dir})
	if !errors.Is(err, ErrNewerSchema) || !strings.Contains(err.Error(), filepath.Join(dir, want)) || !strings.Contains(err.Error(), "copy that file over "+path) {
		t.Fatalf("open: %v", err)
	}
}

// The in-app updater's copy, made moments before, is linked rather than copied again.
func TestOpenBackedUpReusesTheUpdatersCopy(t *testing.T) {
	ctx := context.Background()
	data := t.TempDir()
	path, dir := filepath.Join(data, "studio.db"), filepath.Join(data, "backups")
	oldDatabase(t, path, 20)
	reuse := filepath.Join(data, "updater.db")
	db, _ := sql.Open("sqlite", "file:"+path)
	if _, err := db.Exec("VACUUM INTO ?", reuse); err != nil {
		t.Fatal(err)
	}
	db.Close()
	st, err := OpenBackedUp(ctx, path, Backups{Dir: dir, Reuse: reuse})
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	names := backupFiles(t, dir)
	if len(names) != 1 {
		t.Fatalf("copies: %v", names)
	}
	a, _ := os.Stat(reuse)
	b, _ := os.Stat(filepath.Join(dir, names[0]))
	if !os.SameFile(a, b) {
		t.Fatal("the updater's copy was copied again")
	}

	// One of another schema is copied afresh.
	oldDatabase(t, filepath.Join(data, "other.db"), 25)
	st, err = OpenBackedUp(ctx, filepath.Join(data, "other.db"), Backups{Dir: dir, Reuse: reuse})
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	names = backupFiles(t, dir)
	b, _ = os.Stat(filepath.Join(dir, names[len(names)-1]))
	if len(names) != 2 || os.SameFile(a, b) || schemaOf(ctx, filepath.Join(dir, names[1])) != 25 {
		t.Fatalf("copies: %v", names)
	}
}
