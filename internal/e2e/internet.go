//go:build e2e

package e2e

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"sync"
	"time"
)

// Dial stands in for the internet behind the gateway: every host answers HTTP requests
// with "hello from <host>", over TLS too, with a certificate UpstreamRoots trust. A request to
// MCPHost with an X-Api-Key header gets 200 only with MCPKey, which a broker VM's server sends
// as a placeholder the gateway swaps (broker.go). No connection leaves the machine.
func Dial(_ context.Context, _, addr string) (net.Conn, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	client, server := net.Pipe()
	go func() {
		defer server.Close()
		br := bufio.NewReader(server)
		var conn io.Writer = server
		if b, err := br.Peek(1); err == nil && b[0] == 0x16 { // a TLS handshake
			cert, err := internetCert(host)
			if err != nil {
				return
			}
			tc := tls.Server(peeked{server, br}, &tls.Config{Certificates: []tls.Certificate{*cert}, MinVersion: tls.VersionTLS12})
			defer tc.Close()
			conn, br = tc, bufio.NewReader(tc)
		}
		for {
			req, err := http.ReadRequest(br)
			if err != nil {
				return
			}
			io.Copy(io.Discard, req.Body)
			status, body := "200 OK", "hello from "+host+"\n"
			if key, ok := req.Header["X-Api-Key"]; ok && host == MCPHost && (len(key) != 1 || key[0] != MCPKey) {
				status, body = "401 Unauthorized", "wrong X-Api-Key\n"
			}
			if _, err := fmt.Fprintf(conn, "HTTP/1.1 %s\r\nContent-Type: text/plain\r\nContent-Length: %d\r\n\r\n%s", status, len(body), body); err != nil || req.Close {
				return
			}
		}
	}()
	return client, nil
}

// peeked reads a connection through the reader that peeked at it.
type peeked struct {
	net.Conn
	r *bufio.Reader
}

func (p peeked) Read(b []byte) (int, error) { return p.r.Read(b) }

// internet is the fake internet's CA, made on first use, and the certificates it signed.
var internet struct {
	once  sync.Once
	err   error
	ca    *x509.Certificate
	key   *ecdsa.PrivateKey
	roots *x509.CertPool

	mu    sync.Mutex
	certs map[string]*tls.Certificate
}

func internetCA() error {
	internet.once.Do(func() {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			internet.err = err
			return
		}
		tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "e2e internet"},
			NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(7 * 24 * time.Hour),
			IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
		if err != nil {
			internet.err = err
			return
		}
		ca, err := x509.ParseCertificate(der)
		if err != nil {
			internet.err = err
			return
		}
		internet.ca, internet.key, internet.roots = ca, key, x509.NewCertPool()
		internet.roots.AddCert(ca)
		internet.certs = map[string]*tls.Certificate{}
	})
	return internet.err
}

// UpstreamRoots trust the certificates Dial's hosts present.
func UpstreamRoots() *x509.CertPool {
	if internetCA() != nil {
		return x509.NewCertPool()
	}
	return internet.roots
}

func internetCert(host string) (*tls.Certificate, error) {
	if err := internetCA(); err != nil {
		return nil, err
	}
	internet.mu.Lock()
	defer internet.mu.Unlock()
	if c, ok := internet.certs[host]; ok {
		return c, nil
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(int64(len(internet.certs) + 2)), Subject: pkix.Name{CommonName: host},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(7 * 24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	if ip := net.ParseIP(host); ip != nil {
		tmpl.IPAddresses = []net.IP{ip}
	} else {
		tmpl.DNSNames = []string{host}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, internet.ca, &key.PublicKey, internet.key)
	if err != nil {
		return nil, err
	}
	c := &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
	internet.certs[host] = c
	return c, nil
}
