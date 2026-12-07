//go:build e2e

package e2e

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// serveOwnCert writes a certificate for names, as tailscale cert writes one for a tailnet
// name: the certificate with its issuer's after it, and its key, signed by a CA of its own
// that stands in for a public one (POST /api/e2e/remote/own-cert).
//
//	{"dir": "/tmp/studio-e2e-x", "names": ["studio-e2e.tail0e2e.ts.net"], "days": 90}
//
// answers {"certFile", "keyFile"}. Days may be negative, for one that expired.
func serveOwnCert(w http.ResponseWriter, req *http.Request) {
	var body struct {
		Dir   string   `json:"dir"`
		Names []string `json:"names"`
		Days  int      `json:"days"`
	}
	if err := json.NewDecoder(io.LimitReader(req.Body, 4096)).Decode(&body); err != nil || !filepath.IsAbs(body.Dir) || len(body.Names) == 0 || body.Days == 0 {
		http.Error(w, "want {dir, names, days}", http.StatusBadRequest)
		return
	}
	certFile, keyFile, err := writeOwnCert(body.Dir, body.Names, body.Days)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"certFile": certFile, "keyFile": keyFile})
}

func writeOwnCert(dir string, names []string, days int) (string, string, error) {
	now := time.Now()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", "", err
	}
	caTmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{Organization: []string{"E2E Encrypt"}, CommonName: "E1"},
		NotBefore: now.Add(-48 * time.Hour), NotAfter: now.Add(365 * 24 * time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		return "", "", err
	}
	ca, err := x509.ParseCertificate(caDER)
	if err != nil {
		return "", "", err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", "", err
	}
	notBefore, notAfter := now.Add(-time.Hour), now.Add(time.Duration(days)*24*time.Hour)
	if days < 0 {
		notBefore = notAfter.Add(-24 * time.Hour)
	}
	serial, err := rand.Int(rand.Reader, big.NewInt(1<<62))
	if err != nil {
		return "", "", err
	}
	tmpl := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: names[0]}, DNSNames: names, NotBefore: notBefore, NotAfter: notAfter,
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca, &key.PublicKey, caKey)
	if err != nil {
		return "", "", err
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return "", "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", err
	}
	certFile, keyFile := filepath.Join(dir, names[0]+".crt"), filepath.Join(dir, names[0]+".key")
	chain := append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})...)
	if err := errors.Join(os.WriteFile(certFile, chain, 0o600),
		os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8}), 0o600)); err != nil {
		return "", "", err
	}
	return certFile, keyFile, nil
}
