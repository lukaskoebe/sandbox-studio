package remote

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/doctor"
)

// testIssuer stands in for a public CA, such as Let's Encrypt's, that signs a tailnet name.
type testIssuer struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

func newTestIssuer(t *testing.T) *testIssuer {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{Organization: []string{"Test Encrypt"}, CommonName: "T1"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(365 * 24 * time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	return &testIssuer{cert: cert, key: key}
}

func (i *testIssuer) pool() *x509.CertPool {
	p := x509.NewCertPool()
	p.AddCert(i.cert)
	return p
}

// write writes a certificate for names, valid from notBefore to notAfter, with the issuer's
// after it, and its key, into dir; it returns the two paths.
func (i *testIssuer) write(t *testing.T, dir string, serial int64, names []string, notBefore, notAfter time.Time) OwnCertFiles {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: names[0]}, DNSNames: names,
		NotBefore: notBefore, NotAfter: notAfter, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, i.cert, &key.PublicKey, i.key)
	if err != nil {
		t.Fatal(err)
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	files := OwnCertFiles{CertFile: filepath.Join(dir, names[0]+".crt"), KeyFile: filepath.Join(dir, names[0]+".key")}
	chain := append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: i.cert.Raw})...)
	writeFile(t, files.CertFile, chain)
	writeFile(t, files.KeyFile, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8}))
	return files
}

// writeFile writes b at path with a modification time after the last one, as a renewal does.
func writeFile(t *testing.T, path string, b []byte) {
	t.Helper()
	before, _ := os.Stat(path)
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if before != nil {
		later := before.ModTime().Add(time.Second)
		if err := os.Chtimes(path, later, later); err != nil {
			t.Fatal(err)
		}
	}
}

const tailName = "studio-test.tail0test.ts.net"

// served dials the listener's socket on 10.1.2.3, asks for serverName, and returns the
// certificate it got.
func (ts *testServer) served(t *testing.T, serverName string) *x509.Certificate {
	t.Helper()
	socket := ts.net.socket(fmt.Sprintf("10.1.2.3:%d", ts.port))
	conn, err := tls.Dial("tcp", socket, &tls.Config{ServerName: serverName, InsecureSkipVerify: true}) //nolint:gosec // the test reads what's served
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	return conn.ConnectionState().PeerCertificates[0]
}

// clientFor trusts roots alone, and opens origin on the listener's socket on 10.1.2.3.
func (ts *testServer) clientFor(roots *x509.CertPool) *http.Client {
	return &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: roots},
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, ts.net.socket(fmt.Sprintf("10.1.2.3:%d", ts.port)))
		},
	}}
}

func TestReadOwnCertSaysWhatsWrong(t *testing.T) {
	dir := t.TempDir()
	iss := newTestIssuer(t)
	now := time.Now()
	good := iss.write(t, dir, 2, []string{tailName}, now.Add(-time.Hour), now.Add(90*24*time.Hour))
	other := iss.write(t, dir, 3, []string{"other.tail0test.ts.net"}, now.Add(-time.Hour), now.Add(90*24*time.Hour))
	expired := iss.write(t, dir, 4, []string{"expired.tail0test.ts.net"}, now.Add(-48*time.Hour), now.Add(-time.Hour))
	early := iss.write(t, dir, 5, []string{"early.tail0test.ts.net"}, now.Add(24*time.Hour), now.Add(90*24*time.Hour))
	junk := filepath.Join(dir, "junk.pem")
	writeFile(t, junk, []byte("not a certificate"))

	for name, c := range map[string]struct {
		files OwnCertFiles
		want  string
	}{
		"no file":        {OwnCertFiles{filepath.Join(dir, "missing.crt"), good.KeyFile}, "there's no certificate file at"},
		"no certificate": {OwnCertFiles{junk, good.KeyFile}, "holds no certificate"},
		"key as cert":    {OwnCertFiles{good.KeyFile, good.KeyFile}, "holds no certificate"},
		"no key":         {OwnCertFiles{good.CertFile, junk}, "holds no private key"},
		"another's key":  {OwnCertFiles{good.CertFile, other.KeyFile}, "the key doesn't belong to the certificate"},
		"expired":        {expired, "the certificate expired on"},
		"not valid yet":  {early, "isn't valid until"},
	} {
		if _, _, err := readOwnCert(c.files, now); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want %q", name, err, c.want)
		}
	}
	cert, names, err := readOwnCert(good, now)
	if err != nil || len(names) != 1 || names[0] != tailName || len(cert.Certificate) != 2 {
		t.Fatalf("good: %v %v", names, err)
	}
	if _, err := cleanPath("certs/studio.crt"); err == nil {
		t.Fatal("a relative path was taken")
	}
}

func TestCoversName(t *testing.T) {
	names := []string{"studio.example.com", "*.studio.example.com"}
	for host, want := range map[string]bool{
		"studio.example.com": true, "STUDIO.example.com.": true, "a.studio.example.com": true,
		"a.b.studio.example.com": false, "example.com": false, "": false, ".studio.example.com": false,
	} {
		if got := coversName(names, host); got != want {
			t.Errorf("covers %q = %v, want %v", host, got, want)
		}
	}
}

// The listener serves the own certificate to a device that asks for its name, and Studio's
// leaf for every other name; the URL moves to the name that needs no CA, the Host check takes
// it, and the pairing page says the device needs no Studio CA there. A renewal is read again,
// files that break keep the last good one, and removing it brings Studio's leaf back.
func TestOwnCertServedBySNI(t *testing.T) {
	app, tier := testApp()
	ts := newTestServer(t, app, tier)
	ts.turnOn(t)
	ctx := context.Background()
	iss := newTestIssuer(t)
	dir := t.TempDir()
	now := time.Now()
	files := iss.write(t, dir, 10, []string{tailName}, now.Add(-time.Hour), now.Add(90*24*time.Hour))

	// Its name must lead here.
	if _, err := ts.SetOwnCert(ctx, files); err == nil || !strings.Contains(err.Error(), "Its name, "+tailName+", doesn't resolve to an address remote access listens on (10.1.2.3)") {
		t.Fatalf("a name that leads nowhere: %v", err)
	}
	ts.net.resolve(tailName, "10.1.2.3")
	v, err := ts.SetOwnCert(ctx, files)
	if err != nil {
		t.Fatal(err)
	}
	if v.URL != "https://"+tailName+":17881" || !v.URLTrusted || v.OwnCert == nil || !v.OwnCert.Serving || v.OwnCert.Issuer != "Test Encrypt T1" ||
		v.OwnCert.Names[0] != tailName || v.Names[0] != tailName || v.Names[1] != "testhost.fritz.box" {
		t.Fatalf("view: url %q trusted %v names %v own %+v", v.URL, v.URLTrusted, v.Names, v.OwnCert)
	}
	if got := ts.served(t, tailName); got.SerialNumber.Int64() != 10 {
		t.Fatalf("served for %s: %v", tailName, got.Subject)
	}
	if got := ts.served(t, "testhost.fritz.box"); got.Issuer.CommonName == "T1" {
		t.Fatal("the own certificate was served for the router's name")
	}
	if got := ts.served(t, ""); got.Issuer.CommonName == "T1" {
		t.Fatal("the own certificate was served without a name")
	}

	// A device that trusts the issuer alone, not Studio's CA, opens the tailnet name.
	c := ts.clientFor(iss.pool())
	resp, err := c.Get("https://" + tailName + ":17881/api/pair/info")
	if err != nil {
		t.Fatal(err)
	}
	var info PairInfo
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil || resp.StatusCode != 200 || !info.Trusted || info.URL != v.URL {
		t.Fatalf("pair info by the tailnet name: %d %+v %v", resp.StatusCode, info, err)
	}
	resp.Body.Close()
	resp = request(t, ts.client(t), "GET", "/api/pair/info", "", "")
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil || info.Trusted {
		t.Fatalf("pair info by the router's name: %+v %v", info, err)
	}
	resp.Body.Close()

	// The name devices use may be the certificate's.
	if _, err := ts.Update(ctx, Update{Settings: Settings{Networks: home, Name: "nope.example.com"}}); err == nil {
		t.Fatal("a name neither the CA nor the certificate covers was taken")
	}
	if v, err := ts.Update(ctx, Update{Settings: Settings{Networks: home, Name: "testhost.fritz.box"}}); err != nil || v.URL != testOrigin || v.URLTrusted {
		t.Fatalf("the router's name first: %q %v %v", v.URL, v.URLTrusted, err)
	}
	if v, err := ts.Update(ctx, Update{Settings: Settings{Networks: home, Name: tailName}}); err != nil || !v.URLTrusted {
		t.Fatalf("the certificate's name as the name: %+v %v", v, err)
	}

	// A renewal is read again.
	renewed := iss.write(t, dir, 11, []string{tailName}, now.Add(-time.Hour), now.Add(120*24*time.Hour))
	ts.Refresh(ctx)
	if got := ts.served(t, tailName); got.SerialNumber.Int64() != 11 {
		t.Fatalf("after a renewal: serial %v", got.SerialNumber)
	}
	// Files that break keep the last good certificate, and say why.
	writeFile(t, renewed.KeyFile, []byte("half written"))
	ts.Refresh(ctx)
	if got := ts.served(t, tailName); got.SerialNumber.Int64() != 11 {
		t.Fatalf("after a broken key: serial %v", got.SerialNumber)
	}
	v, _ = ts.View(ctx)
	if !strings.Contains(v.OwnCert.Problem, "holds no private key") || !v.OwnCert.Serving {
		t.Fatalf("a broken key: %+v", v.OwnCert)
	}
	if checks := ts.Checks(ctx); checks[len(checks)-1].ID != "remote-own-certificate" || checks[len(checks)-1].Status != doctor.Warn {
		t.Fatalf("doctor with a broken key: %+v", checks[len(checks)-1])
	}
	iss.write(t, dir, 12, []string{tailName}, now.Add(-time.Hour), now.Add(120*24*time.Hour))
	ts.Refresh(ctx)
	if v, _ := ts.View(ctx); v.OwnCert.Problem != "" || ts.served(t, tailName).SerialNumber.Int64() != 12 {
		t.Fatalf("after fixing the files: %+v", v.OwnCert)
	}

	// Removing it: Studio's leaf for every name, and the name only it covered goes.
	v, err = ts.RemoveOwnCert(ctx)
	if err != nil || v.OwnCert != nil || v.URL != testOrigin || v.Settings.Name != "" || v.URLTrusted {
		t.Fatalf("removed: %+v %v", v, err)
	}
	if got := ts.served(t, tailName); got.Issuer.CommonName == "T1" {
		t.Fatal("the own certificate was served after it was removed")
	}
	if allowedHost(ts.Hosts(), tailName+":17881") {
		t.Fatal("the Host check takes the tailnet name after the certificate went")
	}
}

// A certificate is kept across restarts by its files, and one that expired isn't served.
func TestOwnCertAfterRestartAndExpiry(t *testing.T) {
	app, tier := testApp()
	ts := newTestServer(t, app, tier)
	ts.turnOn(t)
	ctx := context.Background()
	if _, err := ts.SetOwnCert(ctx, OwnCertFiles{"/nonexistent/a.crt", "/nonexistent/a.key"}); err == nil {
		t.Fatal("missing files were taken")
	}
	var p *Problem
	_, err := ts.SetOwnCert(ctx, OwnCertFiles{"a.crt", "a.key"})
	if !errors.As(err, &p) || p.Status != http.StatusUnprocessableEntity || !strings.HasPrefix(p.Detail, "Give the full path") {
		t.Fatalf("relative paths: %v", err)
	}
	iss := newTestIssuer(t)
	dir := t.TempDir()
	now := time.Now()
	files := iss.write(t, dir, 20, []string{tailName}, now.Add(-time.Hour), now.Add(10*24*time.Hour))
	ts.net.resolve(tailName, "10.1.2.3")
	if v, err := ts.SetOwnCert(ctx, files); err != nil || !v.OwnCert.Expiring {
		t.Fatalf("a certificate that ends in 10 days: %+v %v", v.OwnCert, err)
	}
	if checks := ts.Checks(ctx); checks[len(checks)-1].Status != doctor.Warn || !strings.Contains(checks[len(checks)-1].Message, "hasn't been renewed") {
		t.Fatalf("doctor: %+v", checks[len(checks)-1])
	}

	// Another Server on the same store, as after a restart, reads the files again.
	again := New(ts.st, plainSealer{}, nil, ts.Log)
	if err := again.load(ctx); err != nil {
		t.Fatal(err)
	}
	again.mu.Lock()
	ok := again.own.covers(tailName, now)
	again.mu.Unlock()
	if !ok {
		t.Fatal("the own certificate wasn't loaded after a restart")
	}
	// Past its end it isn't served.
	again.mu.Lock()
	later := now.Add(11 * 24 * time.Hour)
	ok = again.own.covers(tailName, later)
	view := again.ownCertViewLocked(later)
	again.mu.Unlock()
	if ok || view.Serving || !strings.Contains(view.Problem, "expired") {
		t.Fatalf("an expired certificate: covers %v, %+v", ok, view)
	}
}

// Without remote access on, Studio can't check the certificate's names.
func TestOwnCertNeedsRemoteAccessOn(t *testing.T) {
	app, tier := testApp()
	ts := newTestServer(t, app, tier)
	iss := newTestIssuer(t)
	now := time.Now()
	files := iss.write(t, t.TempDir(), 30, []string{tailName}, now.Add(-time.Hour), now.Add(90*24*time.Hour))
	if _, err := ts.SetOwnCert(context.Background(), files); err == nil || !strings.Contains(err.Error(), "Turn remote access on first") {
		t.Fatalf("off: %v", err)
	}
}
