package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/diagnostics"
	"github.com/lukaskoebe/sandbox-studio/internal/secrets"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// memKey is a key store in memory.
type memKey struct {
	name string
	key  []byte
}

func (m *memKey) Name() string { return m.name }
func (m *memKey) Get() ([]byte, error) {
	if m.key == nil {
		return nil, secrets.ErrNoKey
	}
	return m.key, nil
}
func (m *memKey) Set(key []byte) error { m.key = key; return nil }

// Without a running Studio, the archive opens the vault from the read-only catalog, and
// replaces its values; with the keychain locked it doesn't ask, and says they weren't.
func TestOfflineDiagnosticsReplacesSecretValues(t *testing.T) {
	ctx := context.Background()
	data := t.TempDir()
	db := filepath.Join(data, "studio.db")
	st, err := store.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	keychain, file := &memKey{name: "keychain"}, &memKey{name: "file"}
	v, err := secrets.New(ctx, st, keychain, file, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	env, err := st.CreateEnvironment(ctx, "Work")
	if err != nil {
		t.Fatal(err)
	}
	const value = "correct-horse-battery-staple"
	if _, err := v.Create(ctx, store.Secret{EnvironmentID: env.ID, Name: "DB_PASSWORD", Hosts: []string{"db.example.com"}}, value); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()

	open, locked := openSecrets, keychainLocked
	t.Cleanup(func() { openSecrets, keychainLocked = open, locked })
	openSecrets = func(ctx context.Context, st *store.Store, _ string, log *slog.Logger) (*secrets.Vault, error) {
		return secrets.New(ctx, st, keychain, file, log)
	}
	for _, isLocked := range []bool{false, true} {
		keychainLocked = func() (bool, bool) { return isLocked, true }
		ro, err := store.OpenReadOnly(ctx, db)
		if err != nil {
			t.Fatal(err)
		}
		in := diagnostics.Input{Log: []string{"level=WARN msg=\"login failed\" password=" + value}}
		offlineSecretValues(ctx, ro, data, &in)
		_ = ro.Close()
		var buf bytes.Buffer
		if _, err := diagnostics.Archive(ctx, &buf, in, nil); err != nil {
			t.Fatal(err)
		}
		if in.SecretValues == isLocked || diagnostics.SecretValuesUnreplaced(buf.Bytes()) != isLocked {
			t.Fatalf("locked %v: replaced %v (%s)", isLocked, in.SecretValues, in.NoSecretValues)
		}
		gz, err := gzip.NewReader(&buf)
		if err != nil {
			t.Fatal(err)
		}
		tarred, _ := io.ReadAll(gz)
		if leaked := strings.Contains(string(tarred), value); leaked != isLocked {
			t.Errorf("locked %v: the value leaked %v", isLocked, leaked)
		}
	}
}
