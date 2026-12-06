package remoteclient

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestOrigin(t *testing.T) {
	for in, want := range map[string]string{
		"https://studio-host.fritz.box:7881":      "https://studio-host.fritz.box:7881",
		"https://studio-host.fritz.box:7881/pair": "https://studio-host.fritz.box:7881",
		"Studio-Host.fritz.box.":                  "https://studio-host.fritz.box:7881",
		"studio-host.local:9443":                  "https://studio-host.local:9443",
		"https://studio-host.fritz.box:443":       "https://studio-host.fritz.box",
		"192.168.178.20":                          "https://192.168.178.20:7881",
		" studio-host ":                           "https://studio-host:7881",
	} {
		if got, err := Origin(in); err != nil || got != want {
			t.Errorf("Origin(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "http://studio-host.fritz.box:7881", "https://user@studio-host:7881", "https://[fd00::1]:7881", "https://studio-host:99999"} {
		if got, err := Origin(in); err == nil {
			t.Errorf("Origin(%q) = %q, want an error", in, got)
		}
	}
}

type mapKeychain map[string][]byte

func (k mapKeychain) Get(a string) ([]byte, error) {
	if v, ok := k[a]; ok {
		return v, nil
	}
	return nil, ErrNoItem
}
func (k mapKeychain) Set(a string, v []byte) error { k[a] = v; return nil }
func (k mapKeychain) Delete(a string) error        { delete(k, a); return nil }

func testCA(t *testing.T) *x509.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test CA"}, NotBefore: time.Now(), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign, PermittedDNSDomains: []string{"fritz.box"}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	ca, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return ca
}

func TestStore(t *testing.T) {
	keys := mapKeychain{}
	s := &Store{Keychain: keys, Index: filepath.Join(t.TempDir(), "sub", "remotes.json")}
	ca := testCA(t)
	if _, err := s.Load("https://studio-host.fritz.box:7881"); !errors.Is(err, ErrNotPaired) {
		t.Fatalf("Load before pairing: %v", err)
	}
	for _, o := range []string{"https://studio-host.fritz.box:7881", "https://studio-host.local:7881", "https://other.fritz.box:7881"} {
		if err := s.Save(Paired{Origin: o, Name: "Sam's laptop", CA: ca, Cookie: "id.secret"}, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	// The index names them, and holds nothing secret; only its owner reads it.
	data, err := os.ReadFile(s.Index)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "id.secret") {
		t.Fatalf("the index holds the cookie: %s", data)
	}
	if info, err := os.Stat(filepath.Dir(s.Index)); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0) {
		t.Fatalf("index directory: %v, %v", info.Mode(), err)
	}

	got, err := s.Load("https://studio-host.fritz.box:7881")
	if err != nil || got.Cookie != "id.secret" || !got.CA.Equal(ca) || got.Name != "Sam's laptop" {
		t.Fatalf("Load: %+v, %v", got, err)
	}
	// Resolve: an address, a unique first label, or an ambiguous one.
	if o, err := s.Resolve("other"); err != nil || o != "https://other.fritz.box:7881" {
		t.Errorf("Resolve(other) = %q, %v", o, err)
	}
	if _, err := s.Resolve("studio-host"); err == nil || !strings.Contains(err.Error(), "give the whole address") {
		t.Errorf("Resolve(studio-host), which two pairings start with: %v", err)
	}
	if o, err := s.Resolve("studio-host.local"); err != nil || o != "https://studio-host.local:7881" {
		t.Errorf("Resolve(studio-host.local) = %q, %v", o, err)
	}
	if o, err := s.Resolve("unknown"); err != nil || o != "https://unknown:7881" {
		t.Errorf("Resolve(unknown) = %q, %v", o, err)
	}

	// A rotated cookie replaces the old; a cleared one ends the pairing but keeps the CA.
	if err := s.SetCookie("https://studio-host.fritz.box:7881", "id.new"); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Load("https://studio-host.fritz.box:7881"); got.Cookie != "id.new" {
		t.Fatalf("after rotation: %q", got.Cookie)
	}
	if err := s.SetCookie("https://studio-host.fritz.box:7881", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Load("https://studio-host.fritz.box:7881"); !errors.Is(err, ErrNotPaired) || !strings.Contains(err.Error(), "ended the pairing") {
		t.Fatalf("after the clear: %v", err)
	}

	if err := s.Forget("https://studio-host.local:7881"); err != nil {
		t.Fatal(err)
	}
	list, err := s.List()
	if err != nil || len(list) != 2 || list[0].Origin != "https://other.fritz.box:7881" {
		t.Fatalf("List after Forget: %+v, %v", list, err)
	}
	if _, ok := keys[account("https://studio-host.local:7881")]; ok {
		t.Fatal("Forget left the keychain item")
	}
	if o, err := s.Resolve("studio-host"); err != nil || o != "https://studio-host.fritz.box:7881" {
		t.Errorf("Resolve(studio-host) once unique = %q, %v", o, err)
	}
}

func TestUserAgent(t *testing.T) {
	ua := UserAgent("v1.2.3")
	if !strings.HasPrefix(ua, "SandboxStudio-Terminal/v1.2.3 (") || !strings.HasSuffix(ua, ")") {
		t.Fatalf("UserAgent = %q", ua)
	}
}
