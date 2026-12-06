package remote

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/netip"
	"slices"
	"strings"
	"time"
)

// The remote CA is Studio's own, apart from the environments' CAs (internal/ca), which sign
// for any host because they intercept the sandboxes' connections. This one may only sign for
// home names: X.509 name constraints limit it to the DNS suffixes and private address ranges
// below, so a stolen key can't spoof the phone's bank.
const (
	caLifetime   = 5 * 365 * 24 * time.Hour
	leafLifetime = 90 * 24 * time.Hour
	// leafRenewal is how long before it expires a leaf is replaced.
	leafRenewal = 30 * 24 * time.Hour
	// backdate keeps a certificate valid on a device whose clock is a little behind.
	backdate = time.Hour
)

// FixedSuffixes are the DNS suffixes every remote CA may sign for: multicast DNS names and
// the home network's own domain (RFC 8375). The user's suffix, such as the router's
// fritz.box, comes on top.
var FixedSuffixes = []string{"local", "home.arpa"}

// PrivateRanges are the address ranges the remote CA may sign for and the listener may bind:
// RFC 1918's and the shared range carrier-grade NAT and Tailscale use (RFC 6598). Only IPv4:
// with these as the only permitted IP ranges, an IPv6 address can't be signed for.
var PrivateRanges = []netip.Prefix{
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("100.64.0.0/10"),
}

// Private reports whether a is in one of PrivateRanges.
func Private(a netip.Addr) bool {
	a = a.Unmap()
	for _, p := range PrivateRanges {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// ValidSuffix checks the user's own DNS suffix: a domain of at least one label, such as
// fritz.box or lan, lowercased, without a leading dot. Empty is valid: the CA then has the
// fixed suffixes only.
func ValidSuffix(s string) error {
	if s == "" {
		return nil
	}
	if len(s) > 200 {
		return errors.New("the suffix is too long")
	}
	labels := strings.Split(s, ".")
	for _, label := range labels {
		if !validLabel(label) {
			return fmt.Errorf("%q isn't a DNS suffix: use letters, digits and hyphens between dots, such as fritz.box", s)
		}
	}
	// One label could be a public top-level domain, such as com, which would let the CA sign
	// for anyone's site: only the ones routers use at home pass.
	if len(labels) == 1 && !slices.Contains(homeLabels, s) {
		return fmt.Errorf("%q could be a public domain: use your router's domain, such as fritz.box, or one of %s", s, strings.Join(homeLabels, ", "))
	}
	return nil
}

// homeLabels are the one-label suffixes routers hand out at home.
var homeLabels = []string{"lan", "home", "internal", "localdomain", "intranet", "private", "router"}

func validLabel(l string) bool {
	if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
		return false
	}
	for _, c := range l {
		letter, digit := c >= 'a' && c <= 'z', c >= '0' && c <= '9'
		if !letter && !digit && c != '-' {
			return false
		}
	}
	return true
}

// CA is the remote listener's certificate authority.
type CA struct {
	Cert *x509.Certificate
	Key  crypto.Signer
	// Suffix is the user's own DNS suffix among the name constraints; empty without one.
	Suffix string
}

// NewCA makes a CA for host (its name in the subject) whose name constraints permit the fixed
// suffixes, suffix and the private ranges.
func NewCA(host, suffix string, now time.Time) (*CA, error) {
	suffix = strings.ToLower(strings.Trim(suffix, "."))
	if err := ValidSuffix(suffix); err != nil {
		return nil, err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, err := serialNumber()
	if err != nil {
		return nil, err
	}
	dns := slices.Clone(FixedSuffixes)
	if suffix != "" && !slices.Contains(dns, suffix) {
		dns = append(dns, suffix)
	}
	var ips []*net.IPNet
	for _, p := range PrivateRanges {
		ips = append(ips, &net.IPNet{IP: p.Addr().AsSlice(), Mask: net.CIDRMask(p.Bits(), 32)})
	}
	name := "Sandbox Studio remote access"
	if host != "" {
		name += " (" + host + ")"
	}
	tmpl := &x509.Certificate{
		SerialNumber:                serial,
		Subject:                     pkix.Name{CommonName: name, Organization: []string{"Sandbox Studio"}},
		NotBefore:                   now.Add(-backdate),
		NotAfter:                    now.Add(caLifetime),
		KeyUsage:                    x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid:       true,
		IsCA:                        true,
		MaxPathLenZero:              true,
		PermittedDNSDomainsCritical: true,
		PermittedDNSDomains:         dns,
		PermittedIPRanges:           ips,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	return &CA{Cert: cert, Key: key, Suffix: suffix}, nil
}

// Permits reports whether the CA's name constraints allow name, a DNS name or an address.
func (ca *CA) Permits(name string) bool {
	if a, err := netip.ParseAddr(name); err == nil {
		return a.Is4() && Private(a)
	}
	name = strings.ToLower(strings.TrimSuffix(name, "."))
	for _, d := range ca.Cert.PermittedDNSDomains {
		if name == d || strings.HasSuffix(name, "."+d) {
			return true
		}
	}
	return false
}

// PEM returns the CA's certificate in PEM, as /ca.crt serves it.
func (ca *CA) PEM() []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.Cert.Raw})
}

// Fingerprint is the SHA-256 of the CA's certificate in hex with colons, as iOS and browsers
// show it.
func (ca *CA) Fingerprint() string {
	sum := sha256.Sum256(ca.Cert.Raw)
	parts := make([]string, len(sum))
	for i, b := range sum {
		parts[i] = strings.ToUpper(hex.EncodeToString([]byte{b}))
	}
	return strings.Join(parts, ":")
}

// Words are the CA's fingerprint as words, which the owner compares between the host and the
// phone before installing the CA.
func (ca *CA) Words() []string {
	sum := sha256.Sum256(ca.Cert.Raw)
	return FingerprintWords(sum[:fingerprintWords])
}

// fingerprintWords is how many words the fingerprint shows: 48 bits of the hash.
const fingerprintWords = 6

// Leaf issues the listener's certificate for names: DNS names and addresses, the first being
// the one the UI recommends. Every name must be within the CA's constraints.
func (ca *CA) Leaf(names []string, now time.Time) (*tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, err := serialNumber()
	if err != nil {
		return nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		NotBefore:    now.Add(-backdate),
		NotAfter:     now.Add(leafLifetime),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	for _, n := range names {
		if !ca.Permits(n) {
			return nil, fmt.Errorf("the remote CA may not sign for %s", n)
		}
		if a, err := netip.ParseAddr(n); err == nil {
			tmpl.IPAddresses = append(tmpl.IPAddresses, a.AsSlice())
		} else {
			tmpl.DNSNames = append(tmpl.DNSNames, n)
		}
	}
	if len(names) == 0 {
		return nil, errors.New("a certificate needs a name")
	}
	tmpl.Subject = pkix.Name{CommonName: names[0]}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.Cert, &key.PublicKey, ca.Key)
	if err != nil {
		return nil, err
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, nil
}

// MarshalKey and ParseKey store the CA's key, which the vault seals.
func MarshalKey(key crypto.Signer) ([]byte, error) { return x509.MarshalPKCS8PrivateKey(key) }

// ParseCA reads a CA back from its certificate (DER) and key (PKCS #8).
func ParseCA(certDER, keyDER []byte, suffix string) (*CA, error) {
	cert, err := x509.ParseCertificate(certDER)
	if err != nil {
		return nil, err
	}
	k, err := x509.ParsePKCS8PrivateKey(keyDER)
	if err != nil {
		return nil, err
	}
	key, ok := k.(crypto.Signer)
	if !ok {
		return nil, errors.New("the remote CA's key can't sign")
	}
	return &CA{Cert: cert, Key: key, Suffix: suffix}, nil
}

func serialNumber() (*big.Int, error) {
	return rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
}

// needsLeaf reports whether leaf must be replaced: it is missing, ends within leafRenewal, or
// names other names than names.
func needsLeaf(leaf *tls.Certificate, names []string, now time.Time) bool {
	if leaf == nil || leaf.Leaf == nil || now.Add(leafRenewal).After(leaf.Leaf.NotAfter) {
		return true
	}
	var have []string
	have = append(have, leaf.Leaf.DNSNames...)
	for _, ip := range leaf.Leaf.IPAddresses {
		if a, ok := netip.AddrFromSlice(ip); ok {
			have = append(have, a.Unmap().String())
		}
	}
	want := slices.Clone(names)
	slices.Sort(have)
	slices.Sort(want)
	return !slices.Equal(have, want) || (len(names) > 0 && leaf.Leaf.Subject.CommonName != names[0])
}
