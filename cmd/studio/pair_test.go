package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"math/big"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/remoteclient"
)

func TestConnectTarget(t *testing.T) {
	env := func(v string) func(string) string {
		return func(k string) string {
			if k == "STUDIO_CONNECT" {
				return v
			}
			return ""
		}
	}
	for _, c := range []struct {
		value    string
		explicit bool
		command  string
		env      string
		want     string
		wantErr  string
	}{
		{"", false, "ls", "", "", ""},
		{"", false, "tui", "studio-host", "studio-host", ""},
		{"", false, "stop", "studio-host", "studio-host", ""},
		{"", false, "quit", "studio-host", "", ""}, // the env var never sends quit elsewhere
		{"", false, "", "studio-host", "", ""},     // nor the server
		{"", false, "pair", "studio-host", "", ""}, // pair takes its address after the command
		{"studio-host", true, "tui", "", "studio-host", ""},
		{"studio-host", true, "ls", "other", "studio-host", ""}, // the flag wins
		{"studio-host", true, "unpair", "", "studio-host", ""},
		{"studio-host", true, "help", "", "studio-host", ""},
		{"studio-host", true, "quit", "", "", "this computer's Studio only"},
		{"studio-host", true, "login-url", "", "", "this computer's Studio only"},
		{"studio-host", true, "ssh", "", "", "this computer's Studio only"},
		{"studio-host", true, "", "", "", "-connect needs a command"},
		{"studio-host", true, "pair", "", "", "after the command"},
	} {
		got, err := connectTarget(c.value, c.explicit, c.command, env(c.env))
		switch {
		case c.wantErr != "" && (err == nil || !strings.Contains(err.Error(), c.wantErr)):
			t.Errorf("%+v: error %v, want %q", c, err, c.wantErr)
		case c.wantErr == "" && (err != nil || got != c.want):
			t.Errorf("%+v: %q, %v; want %q", c, got, err, c.want)
		}
	}
}

func TestShortName(t *testing.T) {
	for in, want := range map[string]string{
		"https://studio-host.fritz.box:7881": "studio-host",
		"https://studio-host.local":          "studio-host",
		"https://192.168.178.20:7881":        "https://192.168.178.20:7881",
	} {
		if got := shortName(in); got != want {
			t.Errorf("shortName(%q) = %q, want %q", in, got, want)
		}
	}
}

type mapKeychain map[string][]byte

func (k mapKeychain) Get(a string) ([]byte, error) {
	if v, ok := k[a]; ok {
		return v, nil
	}
	return nil, remoteclient.ErrNoItem
}
func (k mapKeychain) Set(a string, v []byte) error { k[a] = v; return nil }
func (k mapKeychain) Delete(a string) error        { delete(k, a); return nil }

// usePairings gives the pairing commands a fake keychain and an index in a temporary
// directory, and a dial that reaches nothing but a closed loopback port.
func usePairings(t *testing.T) *remoteclient.Store {
	t.Helper()
	s := &remoteclient.Store{Keychain: mapKeychain{}, Index: filepath.Join(t.TempDir(), "remotes.json")}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := l.Addr().String()
	l.Close()
	oldStore, oldDial := pairings, remoteDial
	t.Cleanup(func() { pairings, remoteDial = oldStore, oldDial })
	pairings = func() (*remoteclient.Store, error) { return s, nil }
	remoteDial = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, closed)
	}
	return s
}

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

// TestPairCommands: the list, -connect to a Studio this computer never paired with, and
// unpairing from one that doesn't answer, which forgets it here and says where to remove it.
func TestPairCommands(t *testing.T) {
	s := usePairings(t)
	ctx := context.Background()
	var out, errOut bytes.Buffer
	if status := runPair(ctx, strings.NewReader(""), &out, &errOut, nil); status != 0 || !strings.Contains(out.String(), "isn't paired") {
		t.Fatalf("empty list: %d %q %q", status, out.String(), errOut.String())
	}
	if _, err := connectRemote(ctx, "studio-host"); err == nil || !strings.Contains(err.Error(), "studio pair https://studio-host:7881") {
		t.Fatalf("-connect without a pairing: %v", err)
	}
	if status := runPair(ctx, strings.NewReader(""), &out, &errOut, []string{"http://studio-host.fritz.box"}); status != 2 {
		t.Fatalf("pair over HTTP: %d", status)
	}
	if status := runPair(ctx, strings.NewReader(""), &out, &errOut, []string{"a", "b"}); status != 2 {
		t.Fatalf("pair with two addresses: %d", status)
	}

	origin := "https://studio-host.fritz.box:7881"
	if err := s.Save(remoteclient.Paired{Origin: origin, Name: "Sam's laptop", CA: testCA(t), Cookie: "id.secret"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if status := runPair(ctx, strings.NewReader(""), &out, &errOut, nil); status != 0 || !strings.Contains(out.String(), "studio-host\t"+origin) {
		t.Fatalf("list: %d %q", status, out.String())
	}
	// It doesn't answer: connectRemote says so, in remote access's terms.
	if _, err := connectRemote(ctx, "studio-host"); err == nil || !strings.Contains(err.Error(), "Settings → Remote access") {
		t.Fatalf("-connect to a Studio that doesn't answer: %v", err)
	}
	out.Reset()
	if status := runUnpair(ctx, &out, &errOut, "", []string{"studio-host"}); status != 0 || !strings.Contains(out.String(), `remove "Sam's laptop" under Settings → Remote access`) {
		t.Fatalf("unpair: %d %q %q", status, out.String(), errOut.String())
	}
	if _, err := s.Load(origin); !errors.Is(err, remoteclient.ErrNotPaired) {
		t.Fatalf("after unpair: %v", err)
	}
	if status := runUnpair(ctx, &out, &errOut, "", []string{"studio-host"}); status != 1 {
		t.Fatalf("unpair again: %d", status)
	}
}
