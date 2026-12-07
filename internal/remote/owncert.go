package remote

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// Your own certificate (docs/design/remote-access.md, "Bring your own"): the owner points Studio
// at a certificate and key file, such as what `tailscale cert` writes for a tailnet name. The
// listener serves it to a device that asks for one of its names (SNI), and Studio's own leaf
// otherwise, so a device that opens such a name doesn't need Studio's CA. Studio reads the
// files again when they change, as tailscale's renewals do; until a good pair is back it keeps
// serving the last one, while it lasts.

const (
	// ownCertKey stores OwnCertFiles as JSON, apart from Settings: saving the networks doesn't
	// touch it.
	ownCertKey = "remote-access-certificate"
	// ownCertWarnBefore is how long before the certificate ends the doctor and Settings warn:
	// tailscale renews its certificates a month before they end.
	ownCertWarnBefore = 14 * 24 * time.Hour
	// maxOwnCertFile bounds what Studio reads of each file.
	maxOwnCertFile = 1 << 20
)

// OwnCertFiles are the files of the owner's own certificate.
type OwnCertFiles struct {
	CertFile string `json:"certFile" maxLength:"4096" doc:"The certificate in PEM, the chain after it, such as studio-host.tail1234.ts.net.crt"`
	KeyFile  string `json:"keyFile" maxLength:"4096" doc:"Its private key in PEM, such as studio-host.tail1234.ts.net.key"`
}

// OwnCertView is the own certificate as Settings shows it.
type OwnCertView struct {
	CertFile  string     `json:"certFile"`
	KeyFile   string     `json:"keyFile"`
	Names     []string   `json:"names" nullable:"false" doc:"The names it covers; a name with * covers one label in its place"`
	Issuer    string     `json:"issuer,omitempty" doc:"Who signed it, such as Let's Encrypt's R11"`
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
	Serving   bool       `json:"serving" doc:"The listener serves it to devices that open one of its names"`
	Problem   string     `json:"problem,omitempty" doc:"What's wrong with the files as they are now, in plain words; the last good certificate is served while it lasts"`
	Expiring  bool       `json:"expiring" doc:"It ends within 14 days and hasn't been renewed"`
}

type fileStamp struct {
	size int64
	mod  time.Time
	err  string
}

func stampOf(path string) fileStamp {
	fi, err := os.Stat(path)
	if err != nil {
		return fileStamp{err: err.Error()}
	}
	return fileStamp{size: fi.Size(), mod: fi.ModTime()}
}

// ownCert is the owner's certificate as the listener has it.
type ownCert struct {
	files  OwnCertFiles
	stamps [2]fileStamp
	// cert is the last good pair read from the files, with names its DNS names, lowercase.
	cert    *tls.Certificate
	names   []string
	problem string
}

// servable returns the certificate while it is valid at now.
func (o *ownCert) servable(now time.Time) *tls.Certificate {
	if o.cert == nil || now.Before(o.cert.Leaf.NotBefore) || !now.Before(o.cert.Leaf.NotAfter) {
		return nil
	}
	return o.cert
}

// covers reports whether the servable certificate covers host.
func (o *ownCert) covers(host string, now time.Time) bool {
	return o.servable(now) != nil && coversName(o.names, host)
}

// exactNames are the certificate's names without a wildcard, while it is servable.
func (o *ownCert) exactNames(now time.Time) []string {
	if o.servable(now) == nil {
		return nil
	}
	var out []string
	for _, n := range o.names {
		if !strings.HasPrefix(n, "*.") {
			out = append(out, n)
		}
	}
	return out
}

// coversName reports whether one of names, as a certificate has them, covers host: the same
// name, or *.rest for one label in front of rest.
func coversName(names []string, host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host == "" {
		return false
	}
	for _, n := range names {
		if n == host {
			return true
		}
		if rest, ok := strings.CutPrefix(n, "*."); ok {
			if label, after, ok := strings.Cut(host, "."); ok && label != "" && after == rest {
				return true
			}
		}
	}
	return false
}

// readOwnCert reads and checks the files: that each parses, that the key is the certificate's,
// that the certificate is valid now and names a host. The errors say what's wrong in plain
// words, for Settings.
func readOwnCert(files OwnCertFiles, now time.Time) (*tls.Certificate, []string, error) {
	certPEM, err := readSmall(files.CertFile, "certificate")
	if err != nil {
		return nil, nil, err
	}
	keyPEM, err := readSmall(files.KeyFile, "key")
	if err != nil {
		return nil, nil, err
	}
	var block *pem.Block
	for rest := certPEM; ; {
		if block, rest = pem.Decode(rest); block == nil || block.Type == "CERTIFICATE" {
			break
		}
	}
	if block == nil {
		return nil, nil, fmt.Errorf("%s holds no certificate. Studio reads PEM files, such as the .crt that tailscale cert writes", files.CertFile)
	}
	if _, err := x509.ParseCertificate(block.Bytes); err != nil {
		return nil, nil, fmt.Errorf("Studio can't read the certificate in %s: %v", files.CertFile, err) //nolint:staticcheck // a sentence for Settings
	}
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		switch msg := err.Error(); {
		case strings.Contains(msg, "does not match"):
			return nil, nil, errors.New("the key doesn't belong to the certificate. Choose the key file that came with it")
		case strings.Contains(msg, "PEM"):
			return nil, nil, fmt.Errorf("%s holds no private key. Studio reads PEM files, such as the .key that tailscale cert writes", files.KeyFile)
		default:
			return nil, nil, fmt.Errorf("Studio can't read the key in %s: %v", files.KeyFile, err) //nolint:staticcheck // a sentence for Settings
		}
	}
	leaf := pair.Leaf
	switch {
	case !now.Before(leaf.NotAfter):
		return nil, nil, fmt.Errorf("the certificate expired on %s. Renew it, such as with tailscale cert, and Studio reads it again", leaf.NotAfter.Format(time.DateOnly))
	case now.Before(leaf.NotBefore):
		return nil, nil, fmt.Errorf("the certificate isn't valid until %s", leaf.NotBefore.Format(time.DateOnly))
	}
	var names []string
	for _, n := range leaf.DNSNames {
		n = strings.ToLower(strings.TrimSuffix(n, "."))
		if n != "" && !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	if len(names) == 0 {
		return nil, nil, errors.New("the certificate names no host. Devices check the name they open against the certificate's names")
	}
	return &pair, names, nil
}

func readSmall(path, what string) ([]byte, error) {
	f, err := os.Open(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, fmt.Errorf("there's no %s file at %s", what, path)
	case errors.Is(err, fs.ErrPermission):
		return nil, fmt.Errorf("Studio may not read %s. Let the user Studio runs as read it", path) //nolint:staticcheck // a sentence for Settings
	case err != nil:
		return nil, fmt.Errorf("Studio can't open %s: %v", path, err) //nolint:staticcheck // a sentence for Settings
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxOwnCertFile+1))
	if err != nil {
		return nil, fmt.Errorf("Studio can't read %s: %v", path, err) //nolint:staticcheck // a sentence for Settings
	}
	if len(b) > maxOwnCertFile {
		return nil, fmt.Errorf("%s is too big for a %s file", path, what)
	}
	return b, nil
}

// cleanPath makes a path the owner typed absolute: ~/ is the home folder.
func cleanPath(p string) (string, error) {
	p = strings.TrimSpace(p)
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		p = filepath.Join(home, rest)
	}
	if !filepath.IsAbs(p) {
		return "", certProblem("give the full path of each file, such as /etc/ssl/studio-host.crt")
	}
	return filepath.Clean(p), nil
}

// loadOwnCert reads the stored files at start.
func (s *Server) loadOwnCert(ctx context.Context) error {
	raw, err := s.Store.Setting(ctx, ownCertKey)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	var files OwnCertFiles
	if err := json.Unmarshal(raw, &files); err != nil || files.CertFile == "" || files.KeyFile == "" {
		s.logger().Warn("remote access: unreadable own certificate setting; Studio serves its own", "err", err)
		return nil
	}
	s.mu.Lock()
	s.own = ownCert{files: files}
	s.mu.Unlock()
	s.refreshOwnCert(time.Now())
	return nil
}

// refreshOwnCert reads the files again when they changed, or when the last read failed.
func (s *Server) refreshOwnCert(now time.Time) {
	s.mu.Lock()
	files, stamps, problem := s.own.files, s.own.stamps, s.own.problem
	s.mu.Unlock()
	if files.CertFile == "" {
		return
	}
	cur := [2]fileStamp{stampOf(files.CertFile), stampOf(files.KeyFile)}
	if cur == stamps && problem == "" {
		return
	}
	cert, names, err := readOwnCert(files, now)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.own.files != files {
		return // replaced meanwhile
	}
	s.own.stamps = cur
	if err != nil {
		msg := sentence(err.Error())
		if msg != s.own.problem {
			s.logger().Warn("remote access: can't use your own certificate", "cert", files.CertFile, "err", msg)
			s.own.problem = msg
			s.publish()
		}
		return
	}
	renewed := s.own.cert == nil || !slices.Equal(s.own.cert.Certificate[0], cert.Certificate[0])
	s.own.cert, s.own.names, s.own.problem = cert, names, ""
	if renewed {
		s.logger().Info("remote access: your own certificate", "names", names, "until", cert.Leaf.NotAfter.Format(time.DateOnly))
		s.publish()
	}
}

// certProblem says why Studio refuses a certificate, in plain words, as Settings shows it.
func certProblem(format string, args ...any) error {
	return &Problem{Status: http.StatusUnprocessableEntity, Title: "Studio can't use this certificate", Detail: sentence(fmt.Sprintf(format, args...)) + "."}
}

// sentence starts msg with a capital letter, as Settings shows it.
func sentence(msg string) string {
	if msg == "" {
		return msg
	}
	return strings.ToUpper(msg[:1]) + msg[1:]
}

// SetOwnCert points the listener at a certificate and key file. It refuses files that don't
// parse, don't match or aren't valid now, and a certificate none of whose names lead to the
// listener: the name devices use, the router's name, <hostname>.local, or a name that resolves
// to an address the listener binds.
func (s *Server) SetOwnCert(ctx context.Context, in OwnCertFiles) (Access, error) {
	s.updateMu.Lock()
	defer s.updateMu.Unlock()
	var files OwnCertFiles
	var err error
	if files.CertFile, err = cleanPath(in.CertFile); err != nil {
		return Access{}, err
	}
	if files.KeyFile, err = cleanPath(in.KeyFile); err != nil {
		return Access{}, err
	}
	now := time.Now()
	cert, names, err := readOwnCert(files, now)
	if err != nil {
		return Access{}, certProblem("%s", err)
	}
	s.mu.Lock()
	set, listenerNames, router := s.settings, slices.Clone(s.names), s.routerName
	s.mu.Unlock()
	bound := s.boundAddrs()
	if len(bound) == 0 {
		return Access{}, certProblem("turn remote access on first: Studio checks the certificate's names against the addresses it listens on")
	}
	if !s.certLeadsHere(ctx, names, set.Name, router, listenerNames, bound) {
		var addrs []string
		for _, a := range bound {
			addrs = append(addrs, a.String())
		}
		slices.Sort(addrs)
		if len(names) == 1 {
			return Access{}, certProblem("its name, %s, doesn't resolve to an address remote access listens on (%s). Tick the network it's on first, such as tailscale0 for a tailnet name",
				names[0], strings.Join(addrs, ", "))
		}
		shown := names
		if len(shown) > 3 {
			shown = append(slices.Clone(shown[:3]), "…")
		}
		return Access{}, certProblem("none of its names (%s) resolve to an address remote access listens on (%s). Tick the network they're on first, such as tailscale0 for a tailnet name",
			strings.Join(shown, ", "), strings.Join(addrs, ", "))
	}
	raw, err := json.Marshal(files)
	if err != nil {
		return Access{}, err
	}
	if err := s.Store.SetSetting(ctx, ownCertKey, raw); err != nil {
		return Access{}, err
	}
	s.mu.Lock()
	s.own = ownCert{files: files, stamps: [2]fileStamp{stampOf(files.CertFile), stampOf(files.KeyFile)}, cert: cert, names: names}
	s.resolvedOn = "" // look the names up again
	s.mu.Unlock()
	s.logger().Info("remote access: your own certificate", "names", names, "until", cert.Leaf.NotAfter.Format(time.DateOnly))
	s.apply(ctx)
	s.publish()
	return s.View(ctx)
}

// certLeadsHere reports whether one of a certificate's names leads to the listener: it covers
// the name devices use, the router's name or another of the listener's names, or resolves to
// an address the listener binds.
func (s *Server) certLeadsHere(ctx context.Context, names []string, name, router string, listenerNames []string, bound []netip.Addr) bool {
	for _, n := range append([]string{name, router}, listenerNames...) {
		if _, err := netip.ParseAddr(n); err != nil && coversName(names, n) {
			return true
		}
	}
	for _, n := range names {
		if !strings.HasPrefix(n, "*.") && resolvesTo(s.lookup(ctx, n), bound) {
			return true
		}
	}
	return false
}

// RemoveOwnCert stops serving the own certificate: devices get Studio's own leaf for every
// name again. A name devices use that only the own certificate covered goes too.
func (s *Server) RemoveOwnCert(ctx context.Context) (Access, error) {
	s.updateMu.Lock()
	defer s.updateMu.Unlock()
	if err := s.Store.DeleteSetting(ctx, ownCertKey); err != nil && !errors.Is(err, store.ErrNotFound) {
		return Access{}, err
	}
	s.mu.Lock()
	s.own = ownCert{}
	s.resolvedOn = ""
	set, ca := s.settings, s.ca
	s.mu.Unlock()
	if set.Name != "" && (ca == nil || !ca.Permits(set.Name)) {
		set.Name = ""
		raw, err := json.Marshal(set)
		if err != nil {
			return Access{}, err
		}
		if err := s.Store.SetSetting(ctx, settingsKey, raw); err != nil {
			return Access{}, err
		}
		s.mu.Lock()
		s.settings.Name = ""
		s.mu.Unlock()
	}
	s.logger().Info("remote access: stopped serving your own certificate")
	s.apply(ctx)
	s.publish()
	return s.View(ctx)
}

// ownCertViewLocked is the own certificate as Settings shows it; nil without one.
func (s *Server) ownCertViewLocked(now time.Time) *OwnCertView {
	o := &s.own
	if o.files.CertFile == "" {
		return nil
	}
	v := &OwnCertView{CertFile: o.files.CertFile, KeyFile: o.files.KeyFile, Names: []string{}, Problem: o.problem}
	if o.cert != nil {
		v.Names = slices.Clone(o.names)
		v.Issuer = issuerName(o.cert.Leaf)
		t := o.cert.Leaf.NotAfter
		v.ExpiresAt = &t
		v.Serving = o.servable(now) != nil && len(s.listeners) > 0
		v.Expiring = t.Sub(now) < ownCertWarnBefore
		if !now.Before(t) && v.Problem == "" {
			v.Problem = fmt.Sprintf("It expired on %s, so devices get Studio's own certificate. Renew it, such as with tailscale cert, and Studio reads it again.", t.Format(time.DateOnly))
		}
	}
	return v
}

func issuerName(c *x509.Certificate) string {
	org := ""
	if len(c.Issuer.Organization) > 0 {
		org = c.Issuer.Organization[0]
	}
	switch cn := c.Issuer.CommonName; {
	case org != "" && cn != "" && cn != org:
		return org + " " + cn
	case cn != "":
		return cn
	}
	return org
}
