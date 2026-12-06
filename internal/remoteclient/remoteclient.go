// Package remoteclient is the terminal's side of remote access (docs/design/remote-access.md,
// stage 3). `studio pair` pairs this computer with another computer's Studio, over that Studio's
// remote listener: it fetches the listener's CA, shows its fingerprint words for the owner to
// compare with Settings → Remote access on the host, pins it, claims the pairing with the code the
// host shows, and waits for the host's Allow. The device cookie and the pinned CA are kept in the
// OS keychain. From then on, `studio -connect <name> tui` and the sandbox commands reach that
// Studio with the cookie, over TLS that trusts that CA alone, never the system's roots.
//
// Studio's remote CA may only sign for private names (internal/remote, ca.go), so pinning it
// trusts nothing beyond the owner's own Studio.
package remoteclient

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/remote"
)

// DefaultPort is the remote listener's port unless the owner changed it: Studio's port + 3.
const DefaultPort = 7881

// maxCA bounds what FetchCA reads: a certificate in PEM is a few hundred bytes.
const maxCA = 64 << 10

// DialFunc opens a connection, as net.Dialer's DialContext does. Tests point it at a loopback
// socket; nil dials the address itself.
type DialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// Origin turns what the owner typed for a remote Studio into the form pairings are kept by,
// https://name:port. It takes the address Settings → Remote access shows
// (https://studio-host.fritz.box:7881), the pairing page's (…/pair), name:port, or a bare name.
// The port is 7881 unless given; 443 is left out, as browsers leave it out of an origin.
func Origin(s string) (string, error) {
	typed := strings.TrimSpace(s)
	if typed == "" {
		return "", errors.New("give the remote Studio's address, such as https://studio-host.fritz.box:7881")
	}
	raw := typed
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return "", fmt.Errorf("%q isn't an address, such as https://studio-host.fritz.box:7881", typed)
	}
	if u.Scheme != "https" {
		return "", fmt.Errorf("remote access is HTTPS only: use https://%s", u.Host)
	}
	if u.User != nil {
		return "", fmt.Errorf("%q has a user name in it; give the address alone", typed)
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if ip := net.ParseIP(host); ip != nil && ip.To4() == nil {
		return "", errors.New("remote access listens on IPv4 addresses only: use the computer's name or its IPv4 address")
	}
	port := u.Port()
	if port == "" {
		port = strconv.Itoa(DefaultPort)
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return "", fmt.Errorf("%q has no valid port", typed)
	}
	if port == "443" {
		return "https://" + host, nil
	}
	return "https://" + net.JoinHostPort(host, port), nil
}

// hostOf is an origin's host name, without the port.
func hostOf(origin string) (string, error) {
	u, err := url.Parse(origin)
	if err != nil || u.Hostname() == "" {
		return "", fmt.Errorf("%q isn't an address", origin)
	}
	return u.Hostname(), nil
}

// Transport is HTTP over TLS to the Studio at origin that trusts ca alone, never the system's
// roots, and no proxy: the remote listener is on the owner's own network or VPN. HTTP/1.1, as
// the listener speaks.
func Transport(origin string, ca *x509.Certificate, dial DialFunc) (*http.Transport, error) {
	host, err := hostOf(origin)
	if err != nil {
		return nil, err
	}
	if ca == nil {
		return nil, errors.New("no CA to trust")
	}
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	if dial == nil {
		dial = (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	}
	return &http.Transport{
		Proxy:               nil,
		DialContext:         dial,
		TLSClientConfig:     &tls.Config{RootCAs: roots, ServerName: host, MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout: 10 * time.Second,
		IdleConnTimeout:     90 * time.Second,
	}, nil
}

// FetchCA fetches the CA of the Studio at origin from its remote listener, before anything
// trusts it: it reads /ca.crt over TLS that checks nothing yet, then checks that the certificate
// the listener showed on that very connection is one the CA signed for origin's name. That
// keeps out a CA the listener doesn't use, but not someone in between who serves their own
// pair: the owner compares the CA's words with the host's (Words) before it is pinned.
func FetchCA(ctx context.Context, origin, userAgent string, dial DialFunc) (*x509.Certificate, error) {
	host, err := hostOf(origin)
	if err != nil {
		return nil, err
	}
	if dial == nil {
		dial = (&net.Dialer{Timeout: 10 * time.Second}).DialContext
	}
	t := &http.Transport{
		Proxy:       nil,
		DialContext: dial,
		// Nothing is trusted yet: the leaf is checked against the CA below, and the owner
		// checks the CA's words before it is pinned.
		TLSClientConfig:     &tls.Config{InsecureSkipVerify: true, ServerName: host, MinVersion: tls.VersionTLS12}, //nolint:gosec // see above
		TLSHandshakeTimeout: 10 * time.Second,
	}
	defer t.CloseIdleConnections()
	client := &http.Client{Transport: t, Timeout: 20 * time.Second, CheckRedirect: noRedirect}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+"/ca.crt", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := client.Do(req)
	if err != nil {
		return nil, unreachable(origin, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s has no Studio CA to fetch (HTTP %d): check the address Settings → Remote access shows on the computer running Studio", origin, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxCA))
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(body)
	if block == nil || block.Type != "CERTIFICATE" {
		return nil, fmt.Errorf("%s served no certificate at /ca.crt: is it a Studio?", origin)
	}
	ca, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("%s served a certificate that can't be read: %w", origin, err)
	}
	// Studio's remote CA is a CA limited to private names; anything else isn't Studio's.
	if !ca.BasicConstraintsValid || !ca.IsCA || len(ca.PermittedDNSDomains) == 0 {
		return nil, fmt.Errorf("%s served a certificate that isn't a Studio CA, which may only sign for private names", origin)
	}
	if resp.TLS == nil || len(resp.TLS.PeerCertificates) == 0 {
		return nil, fmt.Errorf("%s showed no certificate", origin)
	}
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	inter := x509.NewCertPool()
	for _, c := range resp.TLS.PeerCertificates[1:] {
		inter.AddCert(c)
	}
	_, err = resp.TLS.PeerCertificates[0].Verify(x509.VerifyOptions{
		DNSName: host, Roots: roots, Intermediates: inter, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	})
	if err != nil {
		return nil, fmt.Errorf("the certificate %s shows isn't one its Studio CA signed for %s (%v). A certificate of your own can't pair a terminal yet", origin, host, err)
	}
	return ca, nil
}

// Words are a CA's fingerprint as the six words Settings → Remote access and the pairing page
// show, and Fingerprint its SHA-256 in hex, as browsers show it.
func Words(ca *x509.Certificate) []string { return (&remote.CA{Cert: ca}).Words() }

// Fingerprint is a CA's SHA-256 in hex with colons.
func Fingerprint(ca *x509.Certificate) string { return (&remote.CA{Cert: ca}).Fingerprint() }

// UserAgent is the User-Agent a terminal sends: the host lists the device by it, beside the name
// it was paired with. It names the system the way browsers do, so the host can tell it.
func UserAgent(version string) string {
	system := map[string]string{"linux": "Linux", "darwin": "Macintosh; Mac OS X", "windows": "Windows"}[runtime.GOOS]
	if system == "" {
		system = runtime.GOOS
	}
	return "SandboxStudio-Terminal/" + version + " (" + system + ")"
}

func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// unreachable says why a remote Studio didn't answer, in the terms of its settings.
func unreachable(origin string, err error) error {
	return fmt.Errorf("no answer from %s: check that remote access is on in Settings → Remote access on the computer running Studio, and that this computer is on a network it listens on (%w)", origin, err)
}
