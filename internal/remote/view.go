package remote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// Errors of the settings.
var (
	ErrInvalid = errors.New("invalid remote access settings")
	ErrOff     = errors.New("remote access is off: tick a network in Settings → Remote access first")
)

// Access is remote access as Settings shows it.
type Access struct {
	On          bool     `json:"on" doc:"The listener is listening on at least one address"`
	OffByFlag   bool     `json:"offByFlag" doc:"Studio was started with -remote=off: the listener stays closed whatever the settings say"`
	URL         string   `json:"url,omitempty" doc:"The address devices open, by the name they should use"`
	Names       []string `json:"names" nullable:"false" doc:"The names the listener answers: the one devices should use first, the router's other names for this computer, <hostname>.local, each address, and your own certificate's names"`
	ByName      bool     `json:"byName" doc:"Apps or previews are open to devices at this computer's address, so Studio answers by its names only"`
	Previews    bool     `json:"previews" doc:"Paired devices may open previews of the ports of computers"`
	URLTrusted  bool     `json:"urlTrusted" doc:"Your own certificate covers the URL's name: devices that open it don't need Studio's CA"`
	Listening   []string `json:"listening" nullable:"false" doc:"The addresses listened on, with the port"`
	Problems    []string `json:"problems" nullable:"false" doc:"Why an address isn't listened on, such as a port in use"`
	Settings    Settings `json:"settings"`
	DefaultPort int      `json:"defaultPort"`
	// Interfaces are the host's, real networks first.
	Interfaces      []Interface  `json:"interfaces" nullable:"false"`
	Hostname        string       `json:"hostname" doc:"This computer's name as a DNS label"`
	RouterName      string       `json:"routerName,omitempty" doc:"The router's name for this computer, when one resolves to an address the listener binds"`
	RouterNameNotes string       `json:"routerNameNote,omitempty" doc:"Why the router's name isn't used, when it isn't"`
	Domains         []string     `json:"domains" nullable:"false" doc:"The DNS domains this computer's network hands out"`
	SuggestedSuffix string       `json:"suggestedSuffix" doc:"The DNS suffix to put in a new CA: the network's domain, such as lan"`
	CA              *CAView      `json:"ca,omitempty" doc:"The CA devices trust; absent before the first is made"`
	LeafExpires     *time.Time   `json:"leafExpires,omitempty" doc:"When the listener's certificate ends; Studio renews it 30 days before"`
	CAQR            string       `json:"caQr,omitempty" doc:"QR 1 as SVG: the address of the CA's page, for a phone's camera"`
	OwnCert         *OwnCertView `json:"ownCert,omitempty" doc:"Your own certificate, such as tailscale cert's for a tailnet name; absent without one"`
	Devices         int          `json:"devices"`
	OfflineDays     int          `json:"offlineDays" doc:"How many days after its last contact a paired device can show what it kept of Studio without a connection; 0 keeps nothing"`
}

// CAView is the CA as Settings shows it.
type CAView struct {
	Words       []string  `json:"words" doc:"The fingerprint as words, which the phone's page shows too"`
	Fingerprint string    `json:"fingerprint" doc:"The SHA-256 of the certificate, in hex"`
	Suffixes    []string  `json:"suffixes" doc:"The DNS suffixes it may sign for"`
	Suffix      string    `json:"suffix" doc:"The user's own suffix among them; empty without one"`
	CreatedAt   time.Time `json:"createdAt"`
	ExpiresAt   time.Time `json:"expiresAt"`
}

// View returns remote access as Settings shows it.
func (s *Server) View(ctx context.Context) (Access, error) {
	ifs, err := s.interfaces()
	if err != nil {
		return Access{}, err
	}
	d := s.discover(ctx)
	devices, err := s.Devices.List(ctx)
	if err != nil {
		return Access{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	v := Access{
		On: len(s.listeners) > 0, OffByFlag: s.Off, URL: s.urlLocked(), Names: s.servedNamesLocked(), ByName: s.byName, Previews: s.previewsOn, Listening: []string{}, Problems: []string{},
		Settings: s.settings, DefaultPort: s.DefaultPort, Interfaces: ifs, Hostname: d.host, RouterName: s.routerName,
		Domains: d.domains, Devices: len(devices), OfflineDays: s.offlineLocked(),
	}
	// Settings reads these lists' lengths: never null, even on a network without a DNS domain
	// (always on Windows) or a host with no network.
	if v.Names == nil {
		v.Names = []string{}
	}
	if v.Domains == nil {
		v.Domains = []string{}
	}
	if v.Interfaces == nil {
		v.Interfaces = []Interface{}
	}
	if v.Settings.Networks == nil {
		v.Settings.Networks = []Network{}
	}
	for k := range s.listeners {
		v.Listening = append(v.Listening, k)
	}
	slices.Sort(v.Listening)
	for k, p := range s.problems {
		if k != "" {
			p = k + ": " + p
		}
		v.Problems = append(v.Problems, p)
	}
	slices.Sort(v.Problems)
	v.SuggestedSuffix = suggestSuffix(d.domains)
	if s.ca != nil {
		v.CA = &CAView{Words: s.ca.Words(), Fingerprint: s.ca.Fingerprint(), Suffixes: s.ca.Cert.PermittedDNSDomains, Suffix: s.ca.Suffix,
			CreatedAt: s.ca.Cert.NotBefore.Add(backdate), ExpiresAt: s.ca.Cert.NotAfter}
		if s.routerName != "" && !s.ca.Permits(s.routerName) {
			v.RouterNameNotes = fmt.Sprintf("The CA can't sign for %s. Make a new CA with the suffix %s to use it.", s.routerName, domainOf(s.routerName))
		}
	}
	if s.leaf != nil && len(s.listeners) > 0 {
		t := s.leaf.Leaf.NotAfter
		v.LeafExpires = &t
	}
	now := time.Now()
	v.OwnCert = s.ownCertViewLocked(now)
	v.URLTrusted = len(s.listeners) > 0 && len(s.names) > 0 && s.own.covers(s.names[0], now)
	if u := s.urlLocked(); u != "" {
		if svg, err := QRSVG(u + "/ca"); err == nil {
			v.CAQR = svg
		}
	}
	return v, nil
}

func domainOf(name string) string {
	_, d, _ := strings.Cut(name, ".")
	return d
}

// Update is a change of the settings. Suffix is the user's DNS suffix for the CA made when
// remote access is first turned on; a CA that exists keeps its own (NewCA replaces it).
type Update struct {
	Settings
	Suffix *string
}

// Update saves the settings and applies them. Turning remote access on for the first time
// makes the CA. A network ticked now must be one an interface is on, with a private address.
// One ticked before may be absent: a laptop away from home keeps its home network ticked.
func (s *Server) Update(ctx context.Context, u Update) (Access, error) {
	s.updateMu.Lock()
	defer s.updateMu.Unlock()
	set := u.Settings
	set.Name = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(set.Name), "."))
	if set.Port != 0 && (set.Port < 1 || set.Port > 65535) {
		return Access{}, fmt.Errorf("%w: the port must be between 1 and 65535", ErrInvalid)
	}
	if set.Port != 0 && slices.Contains(s.Reserved, set.Port) {
		return Access{}, fmt.Errorf("%w: port %d is one of Studio's own", ErrInvalid, set.Port)
	}
	ifs, err := s.interfaces()
	if err != nil {
		return Access{}, err
	}
	s.mu.Lock()
	ca, before := s.ca, s.settings
	s.mu.Unlock()
	networks := []Network{}
	for _, n := range set.Networks {
		p, ok := n.prefix()
		if !ok {
			return Access{}, fmt.Errorf("%w: a network needs an interface and an IPv4 subnet, such as 192.168.178.0/24", ErrInvalid)
		}
		n = Network{Interface: n.Interface, Subnet: p.String()}
		if slices.Contains(networks, n) {
			continue
		}
		if !before.ticked(n.Interface, n.Subnet) {
			at := slices.IndexFunc(ifs, func(i Interface) bool { return i.Name == n.Interface })
			if at < 0 {
				return Access{}, fmt.Errorf("%w: there's no interface %s with an address", ErrInvalid, n.Interface)
			}
			net := slices.IndexFunc(ifs[at].Networks, func(in InterfaceNetwork) bool { return in.Subnet == n.Subnet })
			switch {
			case net < 0:
				return Access{}, fmt.Errorf("%w: %s isn't on %s now", ErrInvalid, n.Interface, n.Subnet)
			case !ifs[at].Networks[net].Bindable:
				return Access{}, fmt.Errorf("%w: %s has no private address on %s; remote access only listens on private ones", ErrInvalid, n.Interface, n.Subnet)
			}
		}
		networks = append(networks, n)
	}
	set.Networks = networks
	if set.on() && ca == nil {
		suffix := ""
		if u.Suffix != nil {
			suffix = *u.Suffix
		}
		if ca, err = s.makeCA(ctx, suffix); err != nil {
			return Access{}, fmt.Errorf("%w: %w", ErrInvalid, err)
		}
	}
	if set.Name != "" {
		if a, err := netip.ParseAddr(set.Name); err == nil && !a.Is4() {
			return Access{}, fmt.Errorf("%w: use a name or an IPv4 address", ErrInvalid)
		}
		s.mu.Lock()
		ownCovers := s.own.covers(set.Name, time.Now())
		s.mu.Unlock()
		if ca != nil && !ca.Permits(set.Name) && !ownCovers {
			return Access{}, fmt.Errorf("%w: the CA can't sign for %s; it may sign for names ending in %s. Make a new CA with your suffix to use it, or add your own certificate for it",
				ErrInvalid, set.Name, strings.Join(ca.Cert.PermittedDNSDomains, ", "))
		}
	}
	raw, err := json.Marshal(set)
	if err != nil {
		return Access{}, err
	}
	if err := s.Store.SetSetting(ctx, settingsKey, raw); err != nil {
		return Access{}, err
	}
	s.mu.Lock()
	s.settings, s.ca = set, ca
	s.mu.Unlock()
	s.apply(ctx)
	s.publish()
	return s.View(ctx)
}

// NewCA makes a new CA with suffix, which replaces the old one: every device installs it
// again. Paired devices stay paired.
func (s *Server) NewCA(ctx context.Context, suffix string) (Access, error) {
	s.updateMu.Lock()
	defer s.updateMu.Unlock()
	ca, err := s.makeCA(ctx, suffix)
	if err != nil {
		return Access{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	s.mu.Lock()
	s.ca, s.leaf = ca, nil
	if s.settings.Name != "" && !ca.Permits(s.settings.Name) && !s.own.covers(s.settings.Name, time.Now()) {
		s.settings.Name = ""
	}
	s.mu.Unlock()
	s.apply(ctx)
	s.publish()
	return s.View(ctx)
}

// PairingView is a pairing as the host's dialog shows it, with QR 2.
type PairingView struct {
	Pairing
	URL     string `json:"url" doc:"QR 2's address, with the secret after the #"`
	PairURL string `json:"pairUrl" doc:"The page to type the code on"`
	QR      string `json:"qr" doc:"QR 2 as SVG"`
}

func (s *Server) pairingView(p Pairing) PairingView {
	base := s.URL()
	v := PairingView{Pairing: p, PairURL: base + "/pair", URL: base + "/pair#" + p.Secret}
	if p.State == PairingOpen {
		v.QR, _ = QRSVG(v.URL)
	}
	if p.State != PairingOpen {
		v.Code, v.URL = "", ""
	}
	return v
}

// OpenPairing opens a pairing, closing any other. Remote access must be on.
func (s *Server) OpenPairing() (PairingView, error) {
	if s.URL() == "" {
		return PairingView{}, ErrOff
	}
	p, err := s.Pairings.Open()
	if err != nil {
		return PairingView{}, err
	}
	s.publish()
	return s.pairingView(p), nil
}

// Pairing returns the pairing with id.
func (s *Server) Pairing(id string) (PairingView, error) {
	p, ok := s.Pairings.Current(id)
	if !ok {
		return PairingView{}, store.ErrNotFound
	}
	return s.pairingView(p), nil
}

// AllowPairing makes the phone that claimed the pairing a device.
func (s *Server) AllowPairing(ctx context.Context, id string) (PairingView, error) {
	p, err := s.Pairings.Allow(ctx, id, s.Devices.add)
	if err != nil {
		return PairingView{}, err
	}
	if p.Claim != nil {
		s.Devices.Note(ctx, store.RemoteLogEntry{Kind: LogPaired, DeviceID: p.Device, Device: p.Claim.Name, IP: p.Claim.IP, Detail: DescribeAgent(p.Claim.UserAgent)})
	}
	return s.pairingView(p), nil
}

// DenyPairing refuses the phone that claimed the pairing.
func (s *Server) DenyPairing(ctx context.Context, id string) (PairingView, error) {
	p, err := s.Pairings.Deny(id)
	if err != nil {
		return PairingView{}, err
	}
	if p.Claim != nil {
		s.Devices.Note(ctx, store.RemoteLogEntry{Kind: LogDenied, Device: p.Claim.Name, IP: p.Claim.IP, Detail: DescribeAgent(p.Claim.UserAgent)})
	} else {
		s.publish()
	}
	return s.pairingView(p), nil
}

// CancelPairing closes the pairing with id.
func (s *Server) CancelPairing(id string) {
	s.Pairings.Cancel(id)
	s.publish()
}

// RevokeAll revokes every device and turns remote access off.
func (s *Server) RevokeAll(ctx context.Context, by string) (Access, error) {
	if _, err := s.Devices.Revoke(ctx, by); err != nil && !errors.Is(err, store.ErrNotFound) {
		return Access{}, err
	}
	s.mu.Lock()
	set := s.settings
	s.mu.Unlock()
	set.Networks = nil
	return s.Update(ctx, Update{Settings: set})
}

// Entries returns the newest entries of the remote access log.
func (s *Server) Entries(ctx context.Context, limit int) ([]store.RemoteLogEntry, error) {
	return s.Store.RemoteLog(ctx, limit)
}
