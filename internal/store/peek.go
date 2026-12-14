package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
)

// PeekSetting reads one setting from the catalog at path without migrating it or writing to
// it. Clients of a running Studio (studio tui, login-url) read its key this way: a client of
// another version must not change the server's catalog under it.
func PeekSetting(ctx context.Context, path, key string) ([]byte, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	defer db.Close()
	var v []byte
	err = db.QueryRowContext(ctx, "SELECT value FROM settings WHERE key = ?", key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return v, err
}

// PeekSandboxIDs lists the IDs of every sandbox in the database at path, of all kinds, without
// a Store: `studio uninstall` tells this installation's VMs from others' by them.
func PeekSandboxIDs(ctx context.Context, path string) ([]string, error) {
	return peekStrings(ctx, path, "SELECT id FROM sandboxes ORDER BY id")
}

// PeekSandboxNames lists the names of the user's sandboxes from the database at path, without a
// Store: `studio uninstall` asks while Studio may be running, and whatever its version.
func PeekSandboxNames(ctx context.Context, path string) ([]string, error) {
	return peekStrings(ctx, path, "SELECT name FROM sandboxes WHERE kind = '' ORDER BY name")
}

func peekStrings(ctx context.Context, path, query string) ([]string, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, rows.Err()
}

// ErrOtherSchema is returned by OpenReadOnly for a catalog another version of Studio
// migrated: this binary's queries would misread it.
var ErrOtherSchema = errors.New("the database is from another version of Studio")

// OpenReadOnly opens the catalog at path without migrating it or writing to it, for a command
// that looks at the data of a Studio that isn't running, such as `studio diagnostics`. Every
// write fails. It refuses a catalog at another schema than this binary's (ErrOtherSchema).
func OpenReadOnly(ctx context.Context, path string) (*Store, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	current, known, err := s.SchemaVersion(ctx)
	if err == nil && current != known {
		err = fmt.Errorf("%w: schema %d, this Studio knows %d", ErrOtherSchema, current, known)
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// SchemaVersion is the catalog's schema version and the newest this binary knows.
func (s *Store) SchemaVersion(ctx context.Context) (current, known int, err error) {
	if err := s.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&current); err != nil {
		return 0, 0, err
	}
	known, err = migrationCount()
	return current, known, err
}
