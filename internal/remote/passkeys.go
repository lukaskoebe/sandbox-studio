package remote

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/google/uuid"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// Passkeys (docs/design/remote-access.md, stage 2). A paired device may add WebAuthn passkeys
// for the listener's name. A check with one needs the owner's face, finger or PIN. It opens
// the device's step-up window for 10 minutes, renews its pairing, and signs it in again once
// its pairing expired. Each ceremony that passes gives the device a new secret, so a copy of
// its cookie stops working at the owner's next check. The ceremonies are plain handlers under
// /api/auth/passkey, on the remote listener only: the host needs no passkey.

const (
	// stepUpFor is how long a passkey check lets a device do step-up operations.
	stepUpFor = 10 * time.Minute
	// passkeyWindowFor is how long a device without a passkey may add one: after its pairing,
	// or after the host allowed one.
	passkeyWindowFor = 10 * time.Minute
	// ceremonyFor is how long a challenge stays good, and how long a check for adding a
	// passkey lets the device add one.
	ceremonyFor = 2 * time.Minute
	// maxPasskeys passkeys a device may have.
	maxPasskeys = 8
	// cookieMaxAge is how long the browser keeps the cookie of a device with a passkey: as
	// long as browsers allow, so that it can sign in again after its pairing expired.
	cookieMaxAge   = 400 * 24 * time.Hour
	maxPasskeyBody = 32 << 10
	rpName         = "Sandbox Studio"
)

// What a passkey ceremony is for. A device with a passkey adds another in two: a check with
// one it has ("register-check"), then the new one ("register"). The step-up window doesn't
// let it: it belongs to the device, so a copy of the cookie could use it.
const (
	UseRegister      = "register"
	UseRegisterCheck = "register-check"
	UseStepUp        = "step-up"
	UseSignIn        = "sign-in"
)

// Problem types the web UI recognises.
const (
	// ProblemStepUp: the operation needs a passkey check; the UI runs one and retries.
	ProblemStepUp = "urn:sandbox-studio:step-up"
	// ProblemNoPasskey: the operation needs a passkey check, and the device has no passkey.
	ProblemNoPasskey = "urn:sandbox-studio:no-passkey"
	// ProblemSignIn: the device's pairing expired; its passkey signs it in again.
	ProblemSignIn = "urn:sandbox-studio:sign-in"
	// ProblemPasskeyWindow: adding a passkey needs the host's OK first.
	ProblemPasskeyWindow = "urn:sandbox-studio:passkey-window"
	// ProblemPasskeyCheck: adding another passkey needs a check with one the device has first.
	ProblemPasskeyCheck = "urn:sandbox-studio:passkey-check"
	// ProblemAddress: the device opens Studio by an address, which can't carry a passkey.
	ProblemAddress = "urn:sandbox-studio:address"
)

// NoPasskey is what a device without a passkey is told when it asks for a step-up operation.
const NoPasskey = "This needs a passkey check, and this device has no passkey. Add one in Settings → Remote access, or do this on the computer running Studio."

// Problem is an RFC 9457 problem with a type the web UI acts on.
type Problem struct {
	Type   string `json:"type,omitempty"`
	Status int    `json:"status"`
	Title  string `json:"title"`
	Detail string `json:"detail"`
}

func (p *Problem) Error() string { return p.Detail }

// StepUpProblem says why the device a request came from may not do a step-up operation now,
// or nil when it may: after a passkey check in the last 10 minutes. A request with no device
// is the host's, which may.
func StepUpProblem(ctx context.Context) *Problem {
	d, ok := DeviceFrom(ctx)
	switch {
	case !ok, d.StepUpUntil != nil:
		return nil
	case len(d.Passkeys) == 0:
		return &Problem{Type: ProblemNoPasskey, Status: http.StatusForbidden, Title: "Add a passkey first", Detail: NoPasskey}
	}
	return &Problem{Type: ProblemStepUp, Status: http.StatusForbidden, Title: "Check your passkey",
		Detail: "This needs a passkey check on this device. One check lasts 10 minutes."}
}

// Passkey is a device's passkey, as the API lists it.
type Passkey struct {
	ID        string     `json:"id" doc:"The credential ID, base64url"`
	Name      string     `json:"name" doc:"The listener's name it belongs to"`
	CreatedAt time.Time  `json:"createdAt"`
	LastUsed  *time.Time `json:"lastUsed,omitempty"`
	Synced    bool       `json:"synced" doc:"It may sync to the owner's other devices, through iCloud Keychain, Google Password Manager or a password manager"`
	Provider  string     `json:"provider,omitempty" doc:"What keeps it, when its authenticator says: iCloud Keychain, Google Password Manager, Windows Hello, …"`
}

// providers names the authenticators of well-known passkey providers, by AAGUID.
var providers = map[string]string{
	"fbfc3007-154e-4ecc-8c0b-6e020557d7bd": "iCloud Keychain",
	"ea9b8d66-4d01-1d21-3ce4-b6b48cb575d4": "Google Password Manager",
	"adce0002-35bc-c60a-648b-0b25f1f05503": "Chrome on Mac",
	"08987058-cadc-4b81-b6e1-30de50dcbe96": "Windows Hello",
	"9ddd1817-af5a-4672-a2b9-3e3dd95000a9": "Windows Hello",
	"6028b017-b1d4-4c02-b4b3-afcdafc96bb2": "Windows Hello",
	"bada5566-a7aa-401f-bd96-45619a55120d": "1Password",
	"d548826e-79b4-db40-a3d8-11116f7e8349": "Bitwarden",
	"53414d53-554e-4700-0000-000000000000": "Samsung Pass",
}

func passkeyView(p store.RemotePasskey) Passkey {
	v := Passkey{ID: base64.RawURLEncoding.EncodeToString(p.ID), Name: p.RPID, CreatedAt: p.CreatedAt, Synced: p.BackupEligible}
	if !p.LastUsed.IsZero() {
		t := p.LastUsed
		v.LastUsed = &t
	}
	if id, err := uuid.FromBytes(p.AAGUID); err == nil {
		v.Provider = providers[id.String()]
	}
	return v
}

// describePasskey names a passkey for the log.
func describePasskey(p store.RemotePasskey) string {
	v := passkeyView(p)
	s := "a passkey"
	if v.Provider != "" {
		s = "a passkey in " + v.Provider
	}
	if v.Synced {
		s += " that may sync"
	}
	return s + " made " + p.CreatedAt.Format(time.DateOnly)
}

// ceremony is a passkey check under way: one per device, used once.
type ceremony struct {
	use     string
	session webauthn.SessionData
	rpID    string
	origin  string
	expires time.Time
}

// passkeyUser is a device as go-webauthn sees it: its ID is the user handle, and its passkeys
// for one name are its credentials.
type passkeyUser struct {
	d    *device
	rpID string
}

func (u passkeyUser) WebAuthnID() []byte          { return []byte(u.d.ID) }
func (u passkeyUser) WebAuthnName() string        { return u.d.Name }
func (u passkeyUser) WebAuthnDisplayName() string { return u.d.Name }

func (u passkeyUser) WebAuthnCredentials() []webauthn.Credential {
	var out []webauthn.Credential
	for _, p := range u.d.passkeys {
		if p.RPID != u.rpID {
			continue
		}
		flags := protocol.FlagUserPresent | protocol.FlagUserVerified
		if p.BackupEligible {
			flags |= protocol.FlagBackupEligible
		}
		if p.BackupState {
			flags |= protocol.FlagBackupState
		}
		var transports []protocol.AuthenticatorTransport
		for _, t := range p.Transports {
			transports = append(transports, protocol.AuthenticatorTransport(t))
		}
		out = append(out, webauthn.Credential{ID: p.ID, PublicKey: p.PublicKey, AttestationType: "none", Transport: transports,
			Flags: webauthn.NewCredentialFlags(flags), Authenticator: webauthn.Authenticator{AAGUID: p.AAGUID, SignCount: p.SignCount}})
	}
	return out
}

// relyingParty returns the RP ID and origin for a request: the listener's name it came to.
// An address can't be an RP ID, so a device that uses one can't have a passkey.
func relyingParty(r *http.Request) (rpID, origin string, ok bool) {
	host := strings.ToLower(r.Host)
	name := host
	if h, _, err := net.SplitHostPort(host); err == nil {
		name = h
	}
	name = strings.TrimSuffix(name, ".")
	if _, err := netip.ParseAddr(strings.Trim(name, "[]")); err == nil || name == "" {
		return "", "", false
	}
	return name, "https://" + host, true
}

func newRelyingParty(rpID, origin string) (*webauthn.WebAuthn, error) {
	return webauthn.New(&webauthn.Config{
		RPID: rpID, RPDisplayName: rpName, RPOrigins: []string{origin},
		AttestationPreference: protocol.PreferNoAttestation,
		AuthenticatorSelection: protocol.AuthenticatorSelection{
			ResidentKey: protocol.ResidentKeyRequirementPreferred, RequireResidentKey: protocol.ResidentKeyNotRequired(),
			UserVerification: protocol.VerificationRequired,
		},
		Timeouts: webauthn.TimeoutsConfig{
			Login:        webauthn.TimeoutConfig{Timeout: ceremonyFor, TimeoutUVD: ceremonyFor},
			Registration: webauthn.TimeoutConfig{Timeout: ceremonyFor, TimeoutUVD: ceremonyFor},
		},
	})
}

// usable reports whether d has a passkey for rpID.
func (d *device) usable(rpID string) bool {
	for _, p := range d.passkeys {
		if p.RPID == rpID {
			return true
		}
	}
	return false
}

// AllowPasskey lets a device add a passkey without a check for the next 10 minutes: the host's
// OK, as at pairing.
func (ds *Devices) AllowPasskey(ctx context.Context, id string) (Device, error) {
	ds.mu.Lock()
	defer ds.mu.Unlock()
	if err := ds.loadLocked(ctx); err != nil {
		return Device{}, err
	}
	d, ok := ds.devices[id]
	if !ok {
		return Device{}, store.ErrNotFound
	}
	now := ds.clock()
	d.passkeyUntil = now.Add(passkeyWindowFor)
	ds.publish()
	return d.view(now), nil
}

// RemovePasskey removes a device's passkey. by says who did, for the log. The host may remove
// any. A device needs a passkey check, except to remove its own last passkey: that leaves it
// as it was before it had one, which takes less than revoking itself, as any device may. A
// new passkey then needs the host's OK. It is also the way out for a phone whose passkey is
// gone from its keychain.
func (ds *Devices) RemovePasskey(ctx context.Context, by, deviceID, passkeyID string) error {
	id, err := base64.RawURLEncoding.DecodeString(passkeyID)
	if err != nil {
		return store.ErrNotFound
	}
	ds.mu.Lock()
	defer ds.mu.Unlock()
	if err := ds.loadLocked(ctx); err != nil {
		return err
	}
	d, ok := ds.devices[deviceID]
	if !ok {
		return store.ErrNotFound
	}
	if from, ok := DeviceFrom(ctx); ok && (from.ID != deviceID || len(d.passkeys) > 1) {
		if p := StepUpProblem(ctx); p != nil {
			return p
		}
	}
	if err := ds.Store.DeleteRemotePasskey(ctx, deviceID, id); err != nil {
		return err
	}
	for i, p := range d.passkeys {
		if string(p.ID) == string(id) {
			d.passkeys = append(d.passkeys[:i:i], d.passkeys[i+1:]...)
			ds.logLocked(ctx, store.RemoteLogEntry{Kind: LogPasskeyRemoved, DeviceID: d.ID, Device: d.Name, Detail: describePasskey(p) + ", " + by})
			break
		}
	}
	if len(d.passkeys) == 0 {
		d.stepUpUntil, d.addUntil = time.Time{}, time.Time{}
	}
	ds.publish()
	return nil
}

type passkeyIn struct {
	Use        string          `json:"use"`
	Credential json.RawMessage `json:"credential"`
}

// servePasskey serves the passkey ceremonies. POST /api/auth/passkey/options {"use"} answers
// with the options for navigator.credentials.create or get; POST /api/auth/passkey {"use",
// "credential"} checks what the browser answered.
func (s *Server) servePasskey(w http.ResponseWriter, r *http.Request, ip string) {
	var in passkeyIn
	if !readJSONMax(w, r, &in, maxPasskeyBody) {
		return
	}
	switch in.Use {
	case UseRegister, UseRegisterCheck, UseStepUp, UseSignIn:
	default:
		writeProblem(w, http.StatusBadRequest, "Unknown use", `use is "register", "register-check", "step-up" or "sign-in".`)
		return
	}
	rpID, origin, ok := relyingParty(r)
	if !ok {
		writeTyped(w, &Problem{Type: ProblemAddress, Status: http.StatusConflict, Title: "Passkeys need a name",
			Detail: "This device opens Studio by its address, and a passkey belongs to a name. Open Studio by its name, pair there, and add the passkey then."})
		return
	}
	ds := &s.Devices
	ds.mu.Lock()
	defer ds.mu.Unlock()
	d, state := ds.fromCookieLocked(w, r, ip)
	switch {
	case state == cookieSignedOut && in.Use != UseSignIn:
		writeTyped(w, signInProblem())
		return
	case state == cookieOK && in.Use == UseSignIn:
		writeProblem(w, http.StatusConflict, "Signed in", "This device is signed in already.")
		return
	case state == cookieStale:
		// The browser has the new cookie by now; a copy of the old one gets nothing here.
		writeProblem(w, http.StatusConflict, "Try again", "This device's sign-in changed a moment ago. Try again.")
		return
	case state != cookieOK && state != cookieSignedOut:
		writeProblem(w, http.StatusUnauthorized, "Pair this device", "This device isn't paired with Studio, or its pairing ended. Open /pair to pair it.")
		return
	}
	if r.URL.Path == "/api/auth/passkey/options" {
		ds.passkeyOptionsLocked(w, d, in.Use, rpID, origin)
		return
	}
	ds.passkeyFinishLocked(w, r, ip, d, in, rpID, origin)
}

func signInProblem() *Problem {
	return &Problem{Type: ProblemSignIn, Status: http.StatusUnauthorized, Title: "Sign in again",
		Detail: "This device's pairing expired. Sign in again with its passkey."}
}

func (ds *Devices) passkeyOptionsLocked(w http.ResponseWriter, d *device, use, rpID, origin string) {
	rp, err := newRelyingParty(rpID, origin)
	if err != nil {
		writeProblem(w, http.StatusInternalServerError, "Passkeys aren't available", err.Error())
		return
	}
	user := passkeyUser{d, rpID}
	now := ds.clock()
	var options any
	var session *webauthn.SessionData
	switch use {
	case UseRegister:
		// A device with a passkey adds another right after a check with it, in this browser:
		// the check gave it a new cookie. One without needs the window after pairing or the
		// host's Allow.
		switch {
		case d.usable(rpID) && !now.Before(d.addUntil):
			writeTyped(w, &Problem{Type: ProblemPasskeyCheck, Status: http.StatusForbidden, Title: "Check your passkey first",
				Detail: "Adding another passkey needs a check with one this device has, just before."})
			return
		case !d.usable(rpID) && !now.Before(d.passkeyUntil):
			writeTyped(w, &Problem{Type: ProblemPasskeyWindow, Status: http.StatusForbidden, Title: "Ask the host first",
				Detail: "Adding a passkey needs an OK on the computer running Studio, as pairing did. There, open Settings → Remote access and choose Allow a passkey next to this device."})
			return
		}
		if len(d.passkeys) >= maxPasskeys {
			writeProblem(w, http.StatusConflict, "Too many passkeys", "This device has 8 passkeys. Remove one first.")
			return
		}
		var c *protocol.CredentialCreation
		c, session, err = rp.BeginRegistration(user, webauthn.WithResidentKeyRequirement(protocol.ResidentKeyRequirementPreferred),
			webauthn.WithExclusions(webauthn.Credentials(user.WebAuthnCredentials()).CredentialDescriptors()))
		options = c
	default:
		if !d.usable(rpID) {
			writeTyped(w, &Problem{Type: ProblemNoPasskey, Status: http.StatusForbidden, Title: "No passkey",
				Detail: "This device has no passkey for " + rpID + "."})
			return
		}
		var a *protocol.CredentialAssertion
		a, session, err = rp.BeginLogin(user, webauthn.WithUserVerification(protocol.VerificationRequired))
		options = a
	}
	if err != nil {
		writeProblem(w, http.StatusInternalServerError, "Passkeys aren't available", err.Error())
		return
	}
	d.ceremony = &ceremony{use: use, session: *session, rpID: rpID, origin: origin, expires: now.Add(ceremonyFor)}
	writeJSON(w, http.StatusOK, options)
}

func (ds *Devices) passkeyFinishLocked(w http.ResponseWriter, r *http.Request, ip string, d *device, in passkeyIn, rpID, origin string) {
	ctx := r.Context()
	now := ds.clock()
	c := d.ceremony
	d.ceremony = nil // used once, whatever happens
	fail := func(detail string, err error) {
		ds.logger().Warn("remote access: a passkey check failed", "device", d.ID, "use", in.Use, "err", err)
		ds.failedLocked(ctx, ip, "a passkey check of "+d.Name+" that failed")
		ds.publish()
		writeProblem(w, http.StatusBadRequest, "The passkey check failed", detail)
	}
	switch {
	case c == nil || c.use != in.Use || c.rpID != rpID || c.origin != origin:
		fail("No passkey check was under way. Try again.", errors.New("no ceremony for this answer"))
		return
	case now.After(c.expires):
		fail("The passkey check took too long. Try again.", errors.New("the challenge expired"))
		return
	}
	rp, err := newRelyingParty(rpID, origin)
	if err != nil {
		writeProblem(w, http.StatusInternalServerError, "Passkeys aren't available", err.Error())
		return
	}
	user := passkeyUser{d, rpID}
	if in.Use == UseRegister {
		parsed, err := protocol.ParseCredentialCreationResponseBytes(in.Credential)
		if err != nil {
			fail("The browser's answer isn't a passkey. Try again.", err)
			return
		}
		cred, err := rp.CreateCredential(user, c.session, parsed)
		if err != nil {
			fail("Studio couldn't check the new passkey. Try again.", err)
			return
		}
		p := store.RemotePasskey{ID: cred.ID, DeviceID: d.ID, RPID: rpID, PublicKey: cred.PublicKey, SignCount: cred.Authenticator.SignCount,
			AAGUID: cred.Authenticator.AAGUID, BackupEligible: cred.Flags.BackupEligible, BackupState: cred.Flags.BackupState, CreatedAt: now}
		for _, t := range cred.Transport {
			p.Transports = append(p.Transports, string(t))
		}
		if err := ds.Store.AddRemotePasskey(ctx, p); err != nil {
			writeProblem(w, http.StatusConflict, "Studio couldn't keep the passkey", err.Error())
			return
		}
		d.passkeys = append(d.passkeys, p)
		d.passkeyUntil, d.addUntil = time.Time{}, time.Time{}
		ds.logLocked(ctx, store.RemoteLogEntry{Kind: LogPasskeyAdded, DeviceID: d.ID, Device: d.Name, IP: ip, Detail: describePasskey(p)})
		// A new secret, so that a copy of the cookie made before gets no step-up, and the
		// browser keeps it as long as it may now: the passkey signs it in again.
		cookie, hash, err := newSecret(d.ID)
		if err == nil {
			err = ds.Store.SetRemoteDeviceSecret(ctx, d.ID, hash)
		}
		if err != nil {
			// The passkey is kept; the device keeps its old secret, without the step-up.
			ds.publish()
			writeProblem(w, http.StatusInternalServerError, "Studio couldn't renew the device's cookie", err.Error())
			return
		}
		d.replaceSecret(hash, now, true)
		d.stepUpUntil = now.Add(stepUpFor)
		setDeviceCookie(w, cookie, cookieMaxAge)
		ds.publish()
		writeJSON(w, http.StatusOK, d.view(now))
		return
	}

	parsed, err := protocol.ParseCredentialRequestResponseBytes(in.Credential)
	if err != nil {
		fail("The browser's answer isn't a passkey check. Try again.", err)
		return
	}
	cred, err := rp.ValidateLogin(user, c.session, parsed)
	if err != nil {
		fail("That passkey didn't pass the check. Try again.", err)
		return
	}
	i := -1
	for j, p := range d.passkeys {
		if string(p.ID) == string(cred.ID) {
			i = j
		}
	}
	if i < 0 {
		fail("That passkey isn't this device's.", errors.New("the passkey went away during the check"))
		return
	}
	p := &d.passkeys[i]
	if cred.Authenticator.CloneWarning {
		// Its counter went back: someone may have copied it. Synced passkeys count 0 always,
		// which go-webauthn allows.
		fail("This passkey's counter went back, which can mean it was copied. Remove it and add a new one.", errors.New("the sign count went back"))
		return
	}
	if err := ds.Store.UseRemotePasskey(ctx, p.ID, cred.Authenticator.SignCount, cred.Flags.BackupState, now); err != nil {
		writeProblem(w, http.StatusInternalServerError, "Studio couldn't record the check", err.Error())
		return
	}
	p.SignCount, p.BackupState, p.LastUsed = cred.Authenticator.SignCount, cred.Flags.BackupState, now
	// A check renews the pairing: a tap instead of pairing again. It also gives the device a
	// new secret, so a copy of its cookie stops working: the step-up window it opens is this
	// browser's alone. The old cookie of a signed-out device gets no grace.
	cookie, hash, err := newSecret(d.ID)
	if err != nil {
		writeProblem(w, http.StatusInternalServerError, "Studio couldn't sign the device in", err.Error())
		return
	}
	if err := ds.Store.SignInRemoteDevice(ctx, d.ID, hash, now); err != nil {
		writeProblem(w, http.StatusInternalServerError, "Studio couldn't sign the device in", err.Error())
		return
	}
	d.replaceSecret(hash, now, !d.signedOut)
	d.LastSeen, d.SignedInAt, d.written, d.signedOut = now, now, now, false
	d.LastIP = ip
	d.stepUpUntil = now.Add(stepUpFor)
	kind, detail := LogStepUp, "with "+describePasskey(*p)
	switch in.Use {
	case UseSignIn:
		kind = LogSignedIn
	case UseRegisterCheck:
		d.addUntil = now.Add(ceremonyFor)
		detail += ", to add a passkey"
	}
	setDeviceCookie(w, cookie, cookieMaxAge)
	ds.logLocked(ctx, store.RemoteLogEntry{Kind: kind, DeviceID: d.ID, Device: d.Name, IP: ip, Detail: detail})
	ds.publish()
	writeJSON(w, http.StatusOK, d.view(now))
}

func setDeviceCookie(w http.ResponseWriter, value string, maxAge time.Duration) {
	http.SetCookie(w, &http.Cookie{
		Name: DeviceCookie, Value: value, Path: "/", MaxAge: int(maxAge.Seconds()),
		Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode,
	})
}

func writeTyped(w http.ResponseWriter, p *Problem) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(p.Status)
	_ = json.NewEncoder(w).Encode(p)
}
