package remoteclient

import (
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/secrets"
)

// ErrNotPaired means this computer has no pairing with a remote Studio, or no cookie for it any
// more: Studio ended the pairing.
var ErrNotPaired = errors.New("this computer isn't paired with that Studio")

// ErrNoItem is a keychain's answer for an item it doesn't hold.
var ErrNoItem = errors.New("no such keychain item")

// Keychain holds secrets by account.
type Keychain interface {
	// Get returns the item, or ErrNoItem.
	Get(account string) ([]byte, error)
	Set(account string, value []byte) error
	// Delete removes the item; one that isn't there is no error.
	Delete(account string) error
}

// OSKeychain is the OS keychain, through the vault's own code (internal/secrets): macOS
// Keychain, Windows Credential Manager or the Secret Service on Linux, under "Sandbox Studio".
type OSKeychain struct{}

func (OSKeychain) Get(account string) ([]byte, error) {
	v, err := secrets.KeychainItem(account).Get()
	if errors.Is(err, secrets.ErrNoKey) {
		return nil, ErrNoItem
	}
	return v, err
}

func (OSKeychain) Set(account string, value []byte) error {
	return secrets.KeychainItem(account).Set(value)
}

func (OSKeychain) Delete(account string) error { return secrets.DeleteKeychainItem(account) }

// Entry is a remote Studio this computer paired with, as the index lists it. Nothing in it is
// secret: the cookie and the pinned CA are in the keychain.
type Entry struct {
	Origin   string    `json:"origin"`
	Name     string    `json:"name"` // this computer's name on the host
	PairedAt time.Time `json:"pairedAt"`
}

// Saved is a pairing with what the keychain holds for it.
type Saved struct {
	Entry
	CA     *x509.Certificate
	Cookie string // empty once Studio ended the pairing
}

// item is what the keychain holds per remote Studio: the device cookie and the pinned CA, side
// by side, so that a changed index can't point a cookie at another CA.
type item struct {
	Cookie string `json:"cookie"`
	CA     []byte `json:"ca"` // DER
}

// Store keeps the pairings: the cookie and the CA of each in the keychain, and a list of them in
// an index file, which names them for -connect and `studio pair`'s list.
type Store struct {
	Keychain Keychain
	Index    string // the index file's path

	mu sync.Mutex // the index's read-change-write
}

// DefaultStore is the OS keychain and the index in the user's config directory.
func DefaultStore() (*Store, error) {
	p, err := IndexPath()
	if err != nil {
		return nil, err
	}
	return &Store{Keychain: OSKeychain{}, Index: p}, nil
}

// IndexPath is the index file: remotes.json in $SANDBOX_STUDIO_HOME when that is set, else in
// sandbox-studio in the user's config directory (~/.config on Linux, ~/Library/Application
// Support on macOS, %AppData% on Windows). It isn't in Studio's data directory, which a computer
// that only pairs has none of.
func IndexPath() (string, error) {
	if dir := os.Getenv("SANDBOX_STUDIO_HOME"); dir != "" {
		return filepath.Join(dir, "remotes.json"), nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "sandbox-studio", "remotes.json"), nil
}

// Account is a pairing's keychain account, which `studio uninstall` removes too.
func Account(origin string) string { return "remote-device " + origin }

// Save keeps a pairing, replacing one with the same origin.
func (s *Store) Save(p Paired, at time.Time) error {
	raw, err := json.Marshal(item{Cookie: p.Cookie, CA: p.CA.Raw})
	if err != nil {
		return err
	}
	if err := s.Keychain.Set(Account(p.Origin), raw); err != nil {
		return fmt.Errorf("keep the device's cookie in the OS keychain: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.readIndex()
	if err != nil {
		return err
	}
	list = slices.DeleteFunc(list, func(e Entry) bool { return e.Origin == p.Origin })
	list = append(list, Entry{Origin: p.Origin, Name: p.Name, PairedAt: at.UTC()})
	return s.writeIndex(list)
}

// Load reads the pairing with origin. It fails with ErrNotPaired when there is none, or Studio
// ended it.
func (s *Store) Load(origin string) (Saved, error) {
	it, err := s.item(origin)
	if err != nil {
		return Saved{}, err
	}
	ca, err := x509.ParseCertificate(it.CA)
	if err != nil {
		return Saved{}, fmt.Errorf("the pinned CA of %s can't be read: pair again (%w)", origin, err)
	}
	out := Saved{Entry: Entry{Origin: origin}, CA: ca, Cookie: it.Cookie}
	s.mu.Lock()
	list, _ := s.readIndex()
	s.mu.Unlock()
	if i := slices.IndexFunc(list, func(e Entry) bool { return e.Origin == origin }); i >= 0 {
		out.Entry = list[i]
	}
	if out.Cookie == "" {
		return out, fmt.Errorf("%w any more: Studio at %s ended the pairing (revoked, signed out or expired)", ErrNotPaired, origin)
	}
	return out, nil
}

func (s *Store) item(origin string) (item, error) {
	raw, err := s.Keychain.Get(Account(origin))
	if errors.Is(err, ErrNoItem) {
		return item{}, fmt.Errorf("%w at %s", ErrNotPaired, origin)
	}
	if err != nil {
		return item{}, fmt.Errorf("read the device's cookie from the OS keychain: %w", err)
	}
	var it item
	if err := json.Unmarshal(raw, &it); err != nil {
		return item{}, fmt.Errorf("the keychain's item for %s can't be read: pair again (%w)", origin, err)
	}
	return it, nil
}

// SetCookie keeps the cookie Studio replaced the device's with, or drops it ("") when Studio
// ended the pairing. The pinned CA stays.
func (s *Store) SetCookie(origin, cookie string) error {
	it, err := s.item(origin)
	if err != nil {
		return err
	}
	if it.Cookie == cookie {
		return nil
	}
	it.Cookie = cookie
	raw, err := json.Marshal(it)
	if err != nil {
		return err
	}
	return s.Keychain.Set(Account(origin), raw)
}

// Forget removes the pairing with origin from the keychain and the index.
func (s *Store) Forget(origin string) error {
	if err := s.Keychain.Delete(Account(origin)); err != nil {
		return fmt.Errorf("remove the device's cookie from the OS keychain: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.readIndex()
	if err != nil {
		return err
	}
	n := len(list)
	list = slices.DeleteFunc(list, func(e Entry) bool { return e.Origin == origin })
	if len(list) == n {
		return nil
	}
	return s.writeIndex(list)
}

// List returns the pairings, by origin.
func (s *Store) List() ([]Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.readIndex()
	slices.SortFunc(list, func(a, b Entry) int { return strings.Compare(a.Origin, b.Origin) })
	return list, err
}

// ErrAmbiguous is a name that several pairings have.
var ErrAmbiguous = errors.New("could be")

// Resolve finds the origin -connect means: an address, as Origin takes it, or the first label
// of a paired Studio's name, such as studio-host for https://studio-host.lan:7881.
func (s *Store) Resolve(name string) (string, error) {
	origin, err := Origin(name)
	if err != nil {
		return "", err
	}
	list, err := s.List()
	if err != nil {
		return "", err
	}
	if slices.ContainsFunc(list, func(e Entry) bool { return e.Origin == origin }) || strings.ContainsAny(name, ".:/") {
		return origin, nil
	}
	short := strings.ToLower(strings.TrimSpace(name))
	var found []string
	for _, e := range list {
		if u, err := url.Parse(e.Origin); err == nil {
			if label, _, _ := strings.Cut(u.Hostname(), "."); label == short {
				found = append(found, e.Origin)
			}
		}
	}
	switch len(found) {
	case 0:
		return origin, nil
	case 1:
		return found[0], nil
	}
	return "", fmt.Errorf("%q %w %s: give the whole address", name, ErrAmbiguous, strings.Join(found, " or "))
}

func (s *Store) readIndex() ([]Entry, error) {
	data, err := os.ReadFile(s.Index)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var list []Entry
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, fmt.Errorf("%s can't be read: %w", s.Index, err)
	}
	return list, nil
}

// writeIndex replaces the index through a temporary file, so a write cut short leaves the old
// one. Only its owner may read it.
func (s *Store) writeIndex(list []Entry) error {
	if list == nil {
		list = []Entry{}
	}
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(s.Index)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, filepath.Base(s.Index)+".*")
	if err != nil {
		return err
	}
	_, err = tmp.Write(append(data, '\n'))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), s.Index)
	}
	if err != nil {
		os.Remove(tmp.Name())
	}
	return err
}
