package remote

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"errors"
	"math/big"
	"net"
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// signAnything signs a leaf for dnsNames and ips with the CA's key, past Leaf's own check: what
// someone who stole the key could do.
func signAnything(t *testing.T, ca *CA, dnsNames []string, ips []net.IP) *x509.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(7), Subject: pkix.Name{CommonName: "x"}, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, DNSNames: dnsNames, IPAddresses: ips}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.Cert, &key.PublicKey, ca.Key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return cert
}

func verify(ca *CA, cert *x509.Certificate, name string) error {
	roots := x509.NewCertPool()
	roots.AddCert(ca.Cert)
	_, err := cert.Verify(x509.VerifyOptions{Roots: roots, DNSName: name, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}})
	return err
}

// TestNameConstraints checks the CA's constraints with Go's own verifier: a certificate the
// CA's key signs for a public name or a public address fails, even though the key signed it.
func TestNameConstraints(t *testing.T) {
	ca, err := NewCA("lukas-um340", "fritz.box", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	c := ca.Cert
	if !c.IsCA || !c.PermittedDNSDomainsCritical || c.MaxPathLen != 0 || !c.MaxPathLenZero {
		t.Fatalf("CA: IsCA %v, critical constraints %v, max path %d", c.IsCA, c.PermittedDNSDomainsCritical, c.MaxPathLen)
	}
	if got := c.PublicKeyAlgorithm; got != x509.ECDSA {
		t.Fatalf("CA key: %v, want ECDSA", got)
	}
	if years := c.NotAfter.Sub(c.NotBefore).Hours() / 24 / 365; years < 4.9 || years > 5.1 {
		t.Fatalf("CA lifetime: %.1f years, want 5", years)
	}
	if !slices.Equal(c.PermittedDNSDomains, []string{"local", "home.arpa", "fritz.box"}) {
		t.Fatalf("DNS constraints: %v", c.PermittedDNSDomains)
	}
	var ranges []string
	for _, n := range c.PermittedIPRanges {
		ranges = append(ranges, n.String())
	}
	if !slices.Equal(ranges, []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "100.64.0.0/10"}) {
		t.Fatalf("IP constraints: %v", ranges)
	}

	for _, ok := range []struct {
		dns  string
		ip   string
		name string
	}{
		{dns: "lukas-um340.fritz.box", name: "lukas-um340.fritz.box"},
		{dns: "lukas-um340.local", name: "lukas-um340.local"},
		{dns: "studio.home.arpa", name: "studio.home.arpa"},
		{ip: "192.168.178.63", name: "192.168.178.63"},
		{ip: "100.88.1.2", name: "100.88.1.2"},
	} {
		var cert *x509.Certificate
		if ok.dns != "" {
			cert = signAnything(t, ca, []string{ok.dns}, nil)
		} else {
			cert = signAnything(t, ca, nil, []net.IP{net.ParseIP(ok.ip)})
		}
		if err := verify(ca, cert, ok.name); err != nil {
			t.Errorf("%s: %v, want it valid", ok.name, err)
		}
	}
	for _, bad := range []struct {
		dns  string
		ip   string
		name string
	}{
		{dns: "www.bank.com", name: "www.bank.com"},
		{dns: "fritz.box.evil.com", name: "fritz.box.evil.com"},
		{dns: "accounts.google.com", name: "accounts.google.com"},
		{ip: "8.8.8.8", name: "8.8.8.8"},
		{ip: "172.32.0.1", name: "172.32.0.1"},
		{ip: "127.0.0.1", name: "127.0.0.1"},
	} {
		var cert *x509.Certificate
		if bad.dns != "" {
			cert = signAnything(t, ca, []string{bad.dns}, nil)
		} else {
			cert = signAnything(t, ca, nil, []net.IP{net.ParseIP(bad.ip)})
		}
		var invalid x509.CertificateInvalidError
		if err := verify(ca, cert, bad.name); !errors.As(err, &invalid) || invalid.Reason != x509.CANotAuthorizedForThisName {
			t.Errorf("%s: err = %v, want the CA not authorized for this name", bad.name, err)
		}
	}
}

func TestLeaf(t *testing.T) {
	now := time.Now()
	ca, err := NewCA("host", "fritz.box", now)
	if err != nil {
		t.Fatal(err)
	}
	names := []string{"host.fritz.box", "host.local", "192.168.178.63"}
	leaf, err := ca.Leaf(names, now)
	if err != nil {
		t.Fatal(err)
	}
	l := leaf.Leaf
	if l.Subject.CommonName != "host.fritz.box" || !slices.Equal(l.DNSNames, names[:2]) || len(l.IPAddresses) != 1 || !l.IPAddresses[0].Equal(net.ParseIP("192.168.178.63")) {
		t.Fatalf("leaf names: CN %q, DNS %v, IP %v", l.Subject.CommonName, l.DNSNames, l.IPAddresses)
	}
	if !slices.Equal(l.ExtKeyUsage, []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}) || l.IsCA {
		t.Fatalf("leaf usage: %v, CA %v", l.ExtKeyUsage, l.IsCA)
	}
	if days := l.NotAfter.Sub(now).Hours() / 24; days < 89 || days > 91 {
		t.Fatalf("leaf lifetime: %.0f days, want 90", days)
	}
	for _, n := range names {
		if err := verify(ca, l, n); err != nil {
			t.Errorf("verify %s: %v", n, err)
		}
	}
	for _, bad := range [][]string{{"www.bank.com"}, {"host.fritz.box", "8.8.8.8"}, {"127.0.0.1"}} {
		if _, err := ca.Leaf(bad, now); err == nil {
			t.Errorf("Leaf(%v) succeeded", bad)
		}
	}
	// Renewal: due at 30 days left, and for other names.
	if needsLeaf(leaf, names, now) {
		t.Error("a fresh leaf needs replacing")
	}
	if !needsLeaf(leaf, names, now.Add(61*24*time.Hour)) {
		t.Error("a leaf with 29 days left doesn't need replacing")
	}
	if !needsLeaf(leaf, []string{"host.fritz.box", "host.local", "192.168.178.64"}, now) {
		t.Error("a leaf for an old address doesn't need replacing")
	}
	if !needsLeaf(leaf, []string{"host.local", "host.fritz.box", "192.168.178.63"}, now) {
		t.Error("a leaf whose first name changed doesn't need replacing")
	}
}

func TestValidSuffix(t *testing.T) {
	for _, ok := range []string{"", "fritz.box", "lan", "home", "my-net.example.org"} {
		if err := ValidSuffix(ok); err != nil {
			t.Errorf("ValidSuffix(%q) = %v", ok, err)
		}
	}
	for _, bad := range []string{"com", "box", "Fritz.Box", "-a.b", "a..b", "a b", strings.Repeat("a", 64) + ".b"} {
		if err := ValidSuffix(bad); err == nil {
			t.Errorf("ValidSuffix(%q) succeeded", bad)
		}
	}
}

func TestCARoundTrip(t *testing.T) {
	ca, err := NewCA("host", "lan", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	key, err := MarshalKey(ca.Key)
	if err != nil {
		t.Fatal(err)
	}
	back, err := ParseCA(ca.Cert.Raw, key, ca.Suffix)
	if err != nil {
		t.Fatal(err)
	}
	if back.Fingerprint() != ca.Fingerprint() || !slices.Equal(back.Words(), ca.Words()) || len(ca.Words()) != 6 {
		t.Fatalf("round trip: %s %v, want %s %v", back.Fingerprint(), back.Words(), ca.Fingerprint(), ca.Words())
	}
	if _, err := back.Leaf([]string{"host.lan"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	cfg := string(ca.MobileConfig())
	for _, want := range []string{"com.apple.security.root", strings.Join(ca.Words(), " "), "<data>"} {
		if !strings.Contains(cfg, want) {
			t.Errorf("the profile lacks %q", want)
		}
	}
}

func TestWords(t *testing.T) {
	seen := map[string]bool{}
	for _, w := range wordList {
		if w == "" || seen[w] || strings.ToLower(w) != w || strings.ContainsAny(w, " -") {
			t.Fatalf("word %q is empty, repeated or not one lowercase word", w)
		}
		seen[w] = true
	}
	if got := FingerprintWords([]byte{0, 255}); got[0] != wordList[0] || got[1] != wordList[255] {
		t.Fatalf("FingerprintWords = %v", got)
	}
}

func TestBindable(t *testing.T) {
	for _, a := range []string{"192.168.178.63", "10.1.2.3", "172.16.0.1", "172.31.255.254", "100.64.0.1", "100.127.1.1"} {
		if !Bindable(netip.MustParseAddr(a)) {
			t.Errorf("Bindable(%s) = false", a)
		}
	}
	for _, a := range []string{"0.0.0.0", "127.0.0.1", "127.0.0.2", "8.8.8.8", "172.32.0.1", "100.128.0.1", "169.254.1.1", "::", "fd00::1", "224.0.0.1"} {
		if Bindable(netip.MustParseAddr(a)) {
			t.Errorf("Bindable(%s) = true", a)
		}
	}
	i, ok := describe("wlp4s0", []netip.Prefix{netip.MustParsePrefix("192.168.178.63/24"), netip.MustParsePrefix("192.168.178.64/24"),
		netip.MustParsePrefix("203.0.113.9/28"), netip.MustParsePrefix("fe80::1/64"), netip.MustParsePrefix("169.254.3.3/16")}, Bindable)
	if !ok || i.Label != "Wi-Fi" || !i.Real || !slices.Equal(i.Addrs, []string{"192.168.178.63", "192.168.178.64", "203.0.113.9"}) ||
		!slices.Equal(i.Bindable, []string{"192.168.178.63", "192.168.178.64"}) {
		t.Fatalf("describe(wlp4s0) = %+v", i)
	}
	// Its networks: the addresses in each, and whether one is private.
	if want := []InterfaceNetwork{
		{Subnet: "192.168.178.0/24", Addrs: []string{"192.168.178.63", "192.168.178.64"}, Bindable: true},
		{Subnet: "203.0.113.0/28", Addrs: []string{"203.0.113.9"}},
	}; !reflect.DeepEqual(i.Networks, want) {
		t.Fatalf("networks %+v, want %+v", i.Networks, want)
	}
	for mask, want := range map[string]string{"ffffff00": "192.168.178.0/24", "ffff0000": "192.168.0.0/16", "ff00ff00": "192.168.178.63/32"} {
		m, _ := hex.DecodeString(mask)
		if p, ok := prefixOf(&net.IPNet{IP: net.ParseIP("192.168.178.63"), Mask: m}); !ok || p.Masked().String() != want {
			t.Errorf("prefixOf(mask %s) = %v, %v; want %s", mask, p.Masked(), ok, want)
		}
	}
	for name, want := range map[string]struct {
		label string
		real  bool
	}{
		"docker0": {"Docker", false}, "br-5f3a9c": {"Docker", false}, "veth12ab": {"Container link", false}, "virbr0": {"Bridge", false},
		"enp3s0": {"Ethernet", true}, "eth0": {"Ethernet", true}, "wg0": {"WireGuard", true}, "tailscale0": {"Tailscale", true}, "utun3": {"VPN", true},
	} {
		if l, r := label(name); l != want.label || r != want.real {
			t.Errorf("label(%s) = %s, %v; want %s, %v", name, l, r, want.label, want.real)
		}
	}
	list := []Interface{{Name: "docker0"}, {Name: "wlp4s0", Real: true}, {Name: "br-1"}, {Name: "enp3s0", Real: true}}
	SortInterfaces(list)
	if list[0].Name != "enp3s0" || list[1].Name != "wlp4s0" || list[2].Name != "br-1" {
		t.Fatalf("sorted: %v", list)
	}
}

func TestDomainDiscovery(t *testing.T) {
	got := resolvConfDomains([]byte("# generated\nnameserver 127.0.0.53\noptions edns0\nsearch fritz.box\n"))
	if !slices.Equal(got, []string{"fritz.box"}) {
		t.Errorf("resolv.conf: %v", got)
	}
	got = parseResolvectl([]byte("Global:\nLink 2 (enp3s0):\nLink 3 (wlp4s0): fritz.box\nLink 5 (docker0):\nLink 9 (wg0): ~.\n"))
	if d := cleanDomains(got); !slices.Equal(d, []string{"fritz.box"}) {
		t.Errorf("resolvectl: %v", d)
	}
	got = parseScutil([]byte("DNS configuration\n\nresolver #1\n  search domain[0] : fritz.box\n  nameserver[0] : 192.168.178.1\n"))
	if !slices.Equal(got, []string{"fritz.box"}) {
		t.Errorf("scutil: %v", got)
	}
	if d := cleanDomains([]string{"Fritz.Box.", "local", "home.arpa", "fritz.box", "com"}); !slices.Equal(d, []string{"fritz.box", "home.arpa"}) {
		t.Errorf("cleanDomains: %v", d)
	}
	if s := suggestSuffix([]string{"home.arpa", "fritz.box"}); s != "fritz.box" {
		t.Errorf("suggestSuffix = %q", s)
	}
	if h := dnsLabel("Lukas-UM340.fritz.box"); h != "lukas-um340" {
		t.Errorf("dnsLabel = %q", h)
	}
}
