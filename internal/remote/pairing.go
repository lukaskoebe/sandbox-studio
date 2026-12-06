package remote

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// Pairing (docs/remote-access.md#pairing). The host opens a pairing, which a phone claims with
// the secret in QR 2 or the 8-character code; the host then sees the phone's name and two
// match words and allows or denies it. Without the host's Allow there is no device, so a
// leaked code or a photographed QR is useless to someone who isn't at the host.
const (
	// codeLifetime is how long a pairing's code can be claimed.
	codeLifetime = 5 * time.Minute
	// allowWithin is how long the host has to allow a claimed pairing.
	allowWithin = 2 * time.Minute
	// maxWrongCodes wrong codes or secrets close a pairing.
	maxWrongCodes = 5
	// codeLength is the code's length in Crockford base32: 40 bits.
	codeLength = 8
)

// Pairing states.
const (
	PairingOpen    = "open"    // waiting for a phone
	PairingClaimed = "claimed" // a phone claimed it: the host allows or denies
	PairingAllowed = "allowed" // the phone is a device, or becomes one at its next look
	PairingClosed  = "closed"  // denied, expired, cancelled or too many wrong codes
)

// Errors of a phone's claim.
var (
	ErrNoPairing   = errors.New("no pairing is open: on the computer running Studio, open Settings → Remote access and choose Add a device")
	ErrWrongCode   = errors.New("that code is wrong")
	ErrClaimed     = errors.New("another device is pairing with this code: start over on the computer running Studio")
	ErrPairingGone = errors.New("this pairing is closed")
)

// Pairing is a pairing as the host's dialog shows it.
type Pairing struct {
	ID        string    `json:"id"`
	State     string    `json:"state" enum:"open,claimed,allowed,closed"`
	Code      string    `json:"code" doc:"The code to type on the phone, in two groups of four"`
	Secret    string    `json:"-"`
	ExpiresAt time.Time `json:"expiresAt" doc:"When the code stops working; once claimed, when the host's Allow does"`
	// WrongCodes counts the wrong codes tried so far.
	WrongCodes int    `json:"wrongCodes"`
	Reason     string `json:"reason,omitempty" doc:"Why a closed pairing closed"`
	Claim      *Claim `json:"claim,omitempty" doc:"The phone that claimed it"`
	Device     string `json:"device,omitempty" doc:"The device it paired, once allowed"`
}

// Claim is the phone that claimed a pairing.
type Claim struct {
	Name      string    `json:"name"`
	UserAgent string    `json:"userAgent"`
	IP        string    `json:"ip"`
	Words     []string  `json:"words" doc:"The match words the phone shows"`
	At        time.Time `json:"at"`
	token     string
}

type pairing struct {
	Pairing
	cookie    string // the device's cookie, set at Allow until the phone takes it
	handedOut bool
}

// Pairings holds the one pairing that can be open at a time.
type Pairings struct {
	now func() time.Time

	mu  sync.Mutex
	cur *pairing
}

func (ps *Pairings) clock() time.Time {
	if ps.now != nil {
		return ps.now()
	}
	return time.Now()
}

// Open opens a pairing, closing any other.
func (ps *Pairings) Open() (Pairing, error) {
	id, err := randomToken(8, base32NoPad)
	if err != nil {
		return Pairing{}, err
	}
	secret, err := randomToken(16, base32NoPad)
	if err != nil {
		return Pairing{}, err
	}
	code, err := randomCode()
	if err != nil {
		return Pairing{}, err
	}
	ps.mu.Lock()
	defer ps.mu.Unlock()
	ps.cur = &pairing{Pairing: Pairing{ID: strings.ToLower(id), State: PairingOpen, Code: code, Secret: strings.ToLower(secret),
		ExpiresAt: ps.clock().Add(codeLifetime)}}
	return ps.cur.Pairing, nil
}

// Current returns the pairing with id, closing it first if its time is up.
func (ps *Pairings) Current(id string) (Pairing, bool) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	p := ps.liveLocked()
	if p == nil || p.ID != id {
		return Pairing{}, false
	}
	return p.Pairing, true
}

// liveLocked returns the current pairing, after closing it if it expired.
func (ps *Pairings) liveLocked() *pairing {
	p := ps.cur
	if p == nil {
		return nil
	}
	if (p.State == PairingOpen || p.State == PairingClaimed) && !ps.clock().Before(p.ExpiresAt) {
		p.State, p.Reason = PairingClosed, "The time ran out. Start again."
	}
	return p
}

// Cancel closes the pairing with id.
func (ps *Pairings) Cancel(id string) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if p := ps.liveLocked(); p != nil && p.ID == id && p.State != PairingAllowed {
		p.State, p.Reason = PairingClosed, "Cancelled on the host."
	}
}

// Claim is a phone's claim of the open pairing with its secret or code. It answers the claim's
// match words and the token the phone asks with later. A wrong secret or code counts towards
// the pairing's maxWrongCodes.
func (ps *Pairings) Claim(secret, code, name, userAgent, ip string) (Claim, string, error) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	p := ps.liveLocked()
	if p == nil || p.State == PairingClosed || p.State == PairingAllowed {
		return Claim{}, "", ErrNoPairing
	}
	var ok bool
	switch {
	case secret != "":
		ok = subtle.ConstantTimeCompare([]byte(strings.ToLower(secret)), []byte(p.Secret)) == 1
	case code != "":
		ok = subtle.ConstantTimeCompare([]byte(normalizeCode(code)), []byte(normalizeCode(p.Code))) == 1
	}
	if !ok {
		p.WrongCodes++
		if p.WrongCodes >= maxWrongCodes {
			p.State, p.Reason = PairingClosed, "Too many wrong codes. Start again."
		}
		return Claim{}, "", ErrWrongCode
	}
	if p.State == PairingClaimed {
		return Claim{}, "", ErrClaimed
	}
	token, err := randomToken(32, base32NoPad)
	if err != nil {
		return Claim{}, "", err
	}
	name = cleanName(name)
	if name == "" {
		name = "Phone"
	}
	if len(userAgent) > 512 {
		userAgent = userAgent[:512]
	}
	now := ps.clock()
	p.Claim = &Claim{Name: name, UserAgent: userAgent, IP: ip, Words: randomWords(2), At: now, token: token}
	p.State = PairingClaimed
	p.ExpiresAt = now.Add(allowWithin)
	return *p.Claim, token, nil
}

// Allow makes the phone that claimed the pairing with id a device, through add, which
// returns the device and its cookie. The phone takes the cookie at its next Status.
func (ps *Pairings) Allow(ctx context.Context, id string, add func(ctx context.Context, name, userAgent, ip string) (Device, string, error)) (Pairing, error) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	p := ps.liveLocked()
	if p == nil || p.ID != id {
		return Pairing{}, store.ErrNotFound
	}
	if p.State != PairingClaimed {
		return p.Pairing, ErrPairingGone
	}
	d, cookie, err := add(ctx, p.Claim.Name, p.Claim.UserAgent, p.Claim.IP)
	if err != nil {
		return p.Pairing, err
	}
	p.State, p.Device, p.cookie = PairingAllowed, d.ID, cookie
	return p.Pairing, nil
}

// Deny closes the claimed pairing with id: the phone is told so, and gets nothing.
func (ps *Pairings) Deny(id string) (Pairing, error) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	p := ps.liveLocked()
	if p == nil || p.ID != id {
		return Pairing{}, store.ErrNotFound
	}
	if p.State != PairingOpen && p.State != PairingClaimed {
		return p.Pairing, ErrPairingGone
	}
	p.State, p.Reason = PairingClosed, "Denied on the host."
	return p.Pairing, nil
}

// Status is a phone's look at its claim: the state, and once allowed the device's cookie,
// which is handed out once.
func (ps *Pairings) Status(token string) (state, cookie string) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	p := ps.liveLocked()
	if p == nil || p.Claim == nil || token == "" || subtle.ConstantTimeCompare([]byte(token), []byte(p.Claim.token)) != 1 {
		return PairingClosed, ""
	}
	if p.State == PairingAllowed {
		if p.handedOut {
			return PairingClosed, ""
		}
		p.handedOut = true
		cookie, p.cookie = p.cookie, ""
		return PairingAllowed, cookie
	}
	return p.State, ""
}

// crockford is Crockford's base32 alphabet: no I, L, O or U, so a code reads back unambiguously.
const crockford = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

func randomCode() (string, error) {
	b := make([]byte, codeLength)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	out := make([]byte, 0, codeLength+1)
	for i, v := range b {
		if i == codeLength/2 {
			out = append(out, '-')
		}
		out = append(out, crockford[v&31])
	}
	return string(out), nil
}

// normalizeCode reads a typed code as Crockford base32 does: any case, I and L as 1, O as 0,
// without hyphens or spaces.
func normalizeCode(s string) string {
	var b strings.Builder
	for _, c := range strings.ToUpper(s) {
		switch c {
		case '-', ' ':
		case 'I', 'L':
			b.WriteByte('1')
		case 'O':
			b.WriteByte('0')
		default:
			b.WriteRune(c)
		}
	}
	return b.String()
}
