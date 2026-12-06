package remote

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-webauthn/webauthn/protocol/webauthncbor"
)

// syncClock is a clock the test moves while the server reads it.
type syncClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *syncClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *syncClock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// softKey is a software authenticator: an ES256 key that makes and uses a passkey as a phone's
// platform authenticator does, with user verification. The fields after key let a test make it
// misbehave.
type softKey struct {
	id    []byte
	key   *ecdsa.PrivateKey
	user  []byte // the user handle it was made for
	count uint32 // its signature counter; synced passkeys keep it at 0
	step  uint32 // what each use adds to count

	synced bool   // the backup flags: it may sync, and does
	noUV   bool   // it answers without user verification
	rpID   string // signs for this RP ID instead of the options'
	origin string // the page's origin it reports instead of the test origin
}

func newSoftKey(t *testing.T) *softKey {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id := make([]byte, 16)
	_, _ = rand.Read(id)
	return &softKey{id: id, key: key}
}

var b64 = base64.RawURLEncoding

type softOptions struct {
	PublicKey struct {
		Challenge string `json:"challenge"`
		RPID      string `json:"rpId"`
		RP        struct {
			ID string `json:"id"`
		} `json:"rp"`
		User struct {
			ID string `json:"id"`
		} `json:"user"`
		UserVerification       string `json:"userVerification"`
		AuthenticatorSelection struct {
			UserVerification string `json:"userVerification"`
			ResidentKey      string `json:"residentKey"`
		} `json:"authenticatorSelection"`
		Attestation string `json:"attestation"`
	} `json:"publicKey"`
}

func (k *softKey) clientData(t *testing.T, typ, challenge string) []byte {
	t.Helper()
	origin := testOrigin
	if k.origin != "" {
		origin = k.origin
	}
	b, err := json.Marshal(map[string]any{"type": typ, "challenge": challenge, "origin": origin, "crossOrigin": false})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (k *softKey) authData(rpID string, attested []byte) []byte {
	if k.rpID != "" {
		rpID = k.rpID
	}
	hash := sha256.Sum256([]byte(rpID))
	flags := byte(0x01) // user present
	if !k.noUV {
		flags |= 0x04
	}
	if k.synced {
		flags |= 0x08 | 0x10
	}
	if attested != nil {
		flags |= 0x40
	}
	out := append(hash[:], flags)
	out = binary.BigEndian.AppendUint32(out, k.count)
	return append(out, attested...)
}

// create answers navigator.credentials.create's options with a new passkey.
func (k *softKey) create(t *testing.T, options []byte) string {
	t.Helper()
	var o softOptions
	if err := json.Unmarshal(options, &o); err != nil {
		t.Fatalf("creation options %s: %v", options, err)
	}
	user, err := b64.DecodeString(o.PublicKey.User.ID)
	if err != nil {
		t.Fatal(err)
	}
	k.user = user
	cose, err := webauthncbor.Marshal(map[int]any{1: 2, 3: -7, -1: 1, -2: k.key.X.FillBytes(make([]byte, 32)), -3: k.key.Y.FillBytes(make([]byte, 32))})
	if err != nil {
		t.Fatal(err)
	}
	attested := make([]byte, 16) // the AAGUID: none
	attested = binary.BigEndian.AppendUint16(attested, uint16(len(k.id)))
	attested = append(append(attested, k.id...), cose...)
	att, err := webauthncbor.Marshal(struct {
		Fmt      string         `cbor:"fmt"`
		AttStmt  map[string]any `cbor:"attStmt"`
		AuthData []byte         `cbor:"authData"`
	}{"none", map[string]any{}, k.authData(o.PublicKey.RP.ID, attested)})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(map[string]any{
		"id": b64.EncodeToString(k.id), "rawId": b64.EncodeToString(k.id), "type": "public-key", "authenticatorAttachment": "platform",
		"response": map[string]any{
			"clientDataJSON":    b64.EncodeToString(k.clientData(t, "webauthn.create", o.PublicKey.Challenge)),
			"attestationObject": b64.EncodeToString(att),
			"transports":        []string{"internal", "hybrid"},
		},
		"clientExtensionResults": map[string]any{},
	})
	return string(b)
}

// get answers navigator.credentials.get's options with a check by this passkey.
func (k *softKey) get(t *testing.T, options []byte) string {
	t.Helper()
	var o softOptions
	if err := json.Unmarshal(options, &o); err != nil {
		t.Fatalf("request options %s: %v", options, err)
	}
	k.count += k.step
	cd := k.clientData(t, "webauthn.get", o.PublicKey.Challenge)
	ad := k.authData(o.PublicKey.RPID, nil)
	cdHash := sha256.Sum256(cd)
	digest := sha256.Sum256(append(append([]byte{}, ad...), cdHash[:]...))
	sig, err := ecdsa.SignASN1(rand.Reader, k.key, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(map[string]any{
		"id": b64.EncodeToString(k.id), "rawId": b64.EncodeToString(k.id), "type": "public-key", "authenticatorAttachment": "platform",
		"response": map[string]any{
			"clientDataJSON":    b64.EncodeToString(cd),
			"authenticatorData": b64.EncodeToString(ad),
			"signature":         b64.EncodeToString(sig),
			"userHandle":        b64.EncodeToString(k.user),
		},
		"clientExtensionResults": map[string]any{},
	})
	return string(b)
}

// passkeyApp is testApp with a step-up route.
func passkeyApp() (http.Handler, func(*http.Request) Tier) {
	app, tier := testApp()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/push", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "pushed") })
	mux.Handle("/", app)
	return mux, func(r *http.Request) Tier {
		if r.Method == http.MethodPost && r.URL.Path == "/api/push" {
			return StepUp
		}
		return tier(r)
	}
}

type passkeyTest struct {
	*testServer
	t     *testing.T
	c     *http.Client
	clock *syncClock
}

func newPasskeyTest(t *testing.T) *passkeyTest {
	app, tier := passkeyApp()
	ts := newTestServer(t, app, tier)
	clk := &syncClock{t: time.Now()}
	ts.Devices.mu.Lock()
	ts.Devices.now = clk.now
	ts.Devices.mu.Unlock()
	ts.turnOn(t)
	return &passkeyTest{testServer: ts, t: t, c: ts.client(t), clock: clk}
}

// call makes a request and returns its status, body and cookies.
func (p *passkeyTest) call(method, path, cookie, body string) (int, []byte, []*http.Cookie) {
	p.t.Helper()
	resp := request(p.t, p.c, method, path, cookie, body)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b, resp.Cookies()
}

// problem returns the type of a problem answer.
func problem(body []byte) string {
	var p Problem
	_ = json.Unmarshal(body, &p)
	return p.Type
}

// options asks for a ceremony's options.
func (p *passkeyTest) options(cookie, use string) (int, []byte) {
	p.t.Helper()
	code, body, _ := p.call("POST", "/api/auth/passkey/options", cookie, fmt.Sprintf(`{"use":%q}`, use))
	return code, body
}

// finish hands the browser's answer to the server.
func (p *passkeyTest) finish(cookie, use, credential string) (int, []byte, []*http.Cookie) {
	p.t.Helper()
	return p.call("POST", "/api/auth/passkey", cookie, fmt.Sprintf(`{"use":%q,"credential":%s}`, use, credential))
}

// next is the device's cookie after an answer: the new one the answer set, or the old one.
func next(cookie string, cookies []*http.Cookie) string {
	for _, c := range cookies {
		if c.Name == DeviceCookie && c.Value != "" && c.MaxAge > 0 {
			return c.Name + "=" + c.Value
		}
	}
	return cookie
}

// register adds k as a passkey of the device with cookie, and returns the device's new cookie.
func (p *passkeyTest) register(cookie string, k *softKey) string {
	p.t.Helper()
	code, opts := p.options(cookie, UseRegister)
	if code != 200 {
		p.t.Fatalf("register options: %d %s", code, opts)
	}
	code, body, cookies := p.finish(cookie, UseRegister, k.create(p.t, opts))
	if code != 200 {
		p.t.Fatalf("register: %d %s", code, body)
	}
	fresh := next(cookie, cookies)
	if fresh == cookie {
		p.t.Fatalf("adding a passkey kept the old cookie: %v", cookies)
	}
	return fresh
}

// stepUp runs a step-up check with k, and returns the device's new cookie.
func (p *passkeyTest) stepUp(cookie string, k *softKey) string {
	p.t.Helper()
	code, body, cookies := p.check(cookie, UseStepUp, k)
	if code != 200 {
		p.t.Fatalf("step-up: %d %s", code, body)
	}
	fresh := next(cookie, cookies)
	if fresh == cookie {
		p.t.Fatalf("a passkey check kept the old cookie: %v", cookies)
	}
	return fresh
}

// check runs a passkey check of use with k, and returns the answer's status and body.
func (p *passkeyTest) check(cookie, use string, k *softKey) (int, []byte, []*http.Cookie) {
	p.t.Helper()
	code, opts := p.options(cookie, use)
	if code != 200 {
		p.t.Fatalf("%s options: %d %s", use, code, opts)
	}
	return p.finish(cookie, use, k.get(p.t, opts))
}

func (p *passkeyTest) push(cookie string) (int, string) {
	p.t.Helper()
	code, body, _ := p.call("POST", "/api/push", cookie, "")
	return code, problem(body)
}

func (p *passkeyTest) logKinds() []string {
	log, _ := p.st.RemoteLog(context.Background(), 100)
	var kinds []string
	for _, e := range log {
		kinds = append(kinds, e.Kind)
	}
	return kinds
}

func TestPasskeyRegisterAndStepUp(t *testing.T) {
	p := newPasskeyTest(t)
	cookie := pair(t, p.testServer, p.c)

	// No passkey yet: a step-up route says how to get one; a local one stays the host's.
	if code, typ := p.push(cookie); code != 403 || typ != ProblemNoPasskey {
		t.Fatalf("push without a passkey: %d %q", code, typ)
	}
	code, opts := p.options(cookie, UseRegister)
	if code != 200 {
		t.Fatalf("register options: %d %s", code, opts)
	}
	var o softOptions
	_ = json.Unmarshal(opts, &o)
	if o.PublicKey.RP.ID != "testhost.fritz.box" || o.PublicKey.AuthenticatorSelection.UserVerification != "required" ||
		o.PublicKey.AuthenticatorSelection.ResidentKey != "preferred" || (o.PublicKey.Attestation != "none" && o.PublicKey.Attestation != "") {
		t.Fatalf("creation options: %s", opts)
	}
	k := newSoftKey(t)
	k.step = 1
	code, body, cookies := p.finish(cookie, UseRegister, k.create(t, opts))
	if code != 200 {
		t.Fatalf("register: %d %s", code, body)
	}
	if len(cookies) != 1 || cookies[0].MaxAge < int((300*24*time.Hour).Seconds()) || !cookies[0].Secure || !cookies[0].HttpOnly ||
		next(cookie, cookies) == cookie {
		t.Fatalf("the cookie after adding a passkey: %+v", cookies)
	}
	cookie = next(cookie, cookies)
	var d Device
	_ = json.Unmarshal(body, &d)
	if len(d.Passkeys) != 1 || d.Passkeys[0].Name != "testhost.fritz.box" || d.StepUpUntil == nil || d.PasskeyWindowUntil != nil {
		t.Fatalf("the device after adding a passkey: %s", body)
	}

	// Adding it opened the step-up window; a local route stays closed in it.
	if code, _ := p.push(cookie); code != 200 {
		t.Fatalf("push right after adding the passkey: %d", code)
	}
	if code, _, _ := p.call("GET", "/api/secret", cookie, ""); code != 403 {
		t.Fatalf("a local route in the step-up window: %d, want 403", code)
	}
	code, body, _ = p.call("GET", "/api/auth/status", cookie, "")
	var st statusView
	_ = json.Unmarshal(body, &st)
	if code != 200 || st.Tier != StepUp || st.PasskeyName != "testhost.fritz.box" || st.Device == nil || st.Device.StepUpUntil == nil {
		t.Fatalf("status: %d %s", code, body)
	}

	// 10 minutes later the window has closed; a check opens it again.
	p.clock.add(stepUpFor + time.Second)
	if code, typ := p.push(cookie); code != 403 || typ != ProblemStepUp {
		t.Fatalf("push after the window: %d %q", code, typ)
	}
	cookie = p.stepUp(cookie, k)
	if code, _ := p.push(cookie); code != 200 {
		t.Fatalf("push after the check: %d", code)
	}
	list, _ := p.Devices.List(context.Background())
	if len(list) != 1 || list[0].Passkeys[0].LastUsed == nil || list[0].StepUpUntil == nil {
		t.Fatalf("devices: %+v", list)
	}
	kinds := p.logKinds()
	if !slices.Contains(kinds, LogPasskeyAdded) || !slices.Contains(kinds, LogStepUp) {
		t.Fatalf("log kinds: %v", kinds)
	}
	stored, _ := p.st.RemotePasskeys(context.Background())
	if len(stored) != 1 || stored[0].SignCount != 1 || stored[0].RPID != "testhost.fritz.box" || len(stored[0].Transports) != 2 {
		t.Fatalf("stored passkeys: %+v", stored)
	}
}

// TestPasskeyNeedsTheHostsOK: a device may add a first passkey only in the 10 minutes after
// pairing, or after the host allowed it, and another only right after a check with one it
// has, so a stolen cookie can't add one of its own.
func TestPasskeyNeedsTheHostsOK(t *testing.T) {
	p := newPasskeyTest(t)
	cookie := pair(t, p.testServer, p.c)
	p.clock.add(passkeyWindowFor + time.Second)
	if code, body := p.options(cookie, UseRegister); code != 403 || problem(body) != ProblemPasskeyWindow {
		t.Fatalf("register after the window: %d %s", code, body)
	}
	list, _ := p.Devices.List(context.Background())
	if _, err := p.Devices.AllowPasskey(context.Background(), list[0].ID); err != nil {
		t.Fatal(err)
	}
	k := newSoftKey(t)
	cookie = p.register(cookie, k)

	// A second passkey needs a check with the first, for that: not the step-up window, which
	// adding the first opened, nor the host's OK.
	if code, body := p.options(cookie, UseRegister); code != 403 || problem(body) != ProblemPasskeyCheck {
		t.Fatalf("a second passkey in the step-up window: %d %s", code, body)
	}
	if _, err := p.Devices.AllowPasskey(context.Background(), list[0].ID); err != nil {
		t.Fatal(err)
	}
	if code, body := p.options(cookie, UseRegister); code != 403 || problem(body) != ProblemPasskeyCheck {
		t.Fatalf("a second passkey after the host's OK: %d %s", code, body)
	}
	p.clock.add(stepUpFor + time.Second)
	cookie = p.stepUp(cookie, k)
	if code, body := p.options(cookie, UseRegister); code != 403 || problem(body) != ProblemPasskeyCheck {
		t.Fatalf("a second passkey after a step-up check: %d %s", code, body)
	}
	code, body, cookies := p.check(cookie, UseRegisterCheck, k)
	if code != 200 || next(cookie, cookies) == cookie {
		t.Fatalf("a check to add a passkey: %d %s, cookies %v", code, body, cookies)
	}
	cookie = p.register(next(cookie, cookies), newSoftKey(t))
	list, _ = p.Devices.List(context.Background())
	if len(list[0].Passkeys) != 2 {
		t.Fatalf("passkeys: %+v", list[0].Passkeys)
	}
	// The check lets it add one passkey, within 2 minutes.
	if code, body := p.options(cookie, UseRegister); code != 403 || problem(body) != ProblemPasskeyCheck {
		t.Fatalf("a third passkey on the same check: %d %s", code, body)
	}
	code, _, cookies = p.check(cookie, UseRegisterCheck, k)
	cookie = next(cookie, cookies)
	p.clock.add(ceremonyFor + time.Second)
	if code != 200 {
		t.Fatalf("a check to add a passkey: %d", code)
	}
	if code, body := p.options(cookie, UseRegister); code != 403 || problem(body) != ProblemPasskeyCheck {
		t.Fatalf("a passkey 2 minutes after the check: %d %s", code, body)
	}

	// Removing them all closes the step-up window.
	for _, pk := range list[0].Passkeys {
		if err := p.Devices.RemovePasskey(context.Background(), "on the host", list[0].ID, pk.ID); err != nil {
			t.Fatal(err)
		}
	}
	if code, typ := p.push(cookie); code != 403 || typ != ProblemNoPasskey {
		t.Fatalf("push with no passkey left: %d %q", code, typ)
	}
	if !slices.Contains(p.logKinds(), LogPasskeyRemoved) {
		t.Fatalf("log kinds: %v", p.logKinds())
	}
}

// TestPasskeyChecksThatFail: each bad answer is refused, counted as a failed attempt, and
// opens no step-up window.
func TestPasskeyChecksThatFail(t *testing.T) {
	p := newPasskeyTest(t)
	cookie := pair(t, p.testServer, p.c)
	k := newSoftKey(t)
	k.step = 5
	cookie = p.register(cookie, k)
	cookie = p.stepUp(cookie, k)
	other := pair(t, p.testServer, p.c)
	theirs := newSoftKey(t)
	other = p.register(other, theirs)

	refused := func(name string, answer func(opts []byte) string) {
		t.Helper()
		// Past the window and the last minute's failures.
		p.clock.add(stepUpFor + time.Minute)
		code, opts := p.options(cookie, UseStepUp)
		if code != 200 {
			t.Fatalf("%s: options %d %s", name, code, opts)
		}
		a := answer(opts)
		if code, body, cookies := p.finish(cookie, UseStepUp, a); code != 400 || len(cookies) != 0 {
			t.Fatalf("%s: %d %s, cookies %v; want 400 and no cookie", name, code, body, cookies)
		}
		if code, typ := p.push(cookie); code != 403 || typ != ProblemStepUp {
			t.Fatalf("%s: push after it %d %q, want 403 step-up", name, code, typ)
		}
	}
	refused("an RP ID mismatch", func(opts []byte) string {
		k.rpID = "evil.fritz.box"
		defer func() { k.rpID = "" }()
		return k.get(t, opts)
	})
	refused("an origin mismatch", func(opts []byte) string {
		k.origin = "https://evil.example"
		defer func() { k.origin = "" }()
		return k.get(t, opts)
	})
	refused("no user verification", func(opts []byte) string {
		k.noUV = true
		defer func() { k.noUV = false }()
		return k.get(t, opts)
	})
	refused("a sign count that went back", func(opts []byte) string {
		// The server holds 5, from the good check; this answer says 2.
		k.count, k.step = 0, 2
		defer func() { k.step = 5 }()
		return k.get(t, opts)
	})
	k.count += 10 * k.step
	refused("another device's passkey", func(opts []byte) string {
		return theirs.get(t, opts)
	})
	refused("an answer handed in for another use", func(opts []byte) string {
		// The answer is good, but the server began a step-up, not a registration. That uses
		// the challenge up, so the step-up fails too.
		answer := k.get(t, opts)
		if code, body, _ := p.finish(cookie, UseRegister, answer); code != 400 {
			t.Fatalf("finishing a step-up as a registration: %d %s, want 400", code, body)
		}
		return answer
	})
	refused("an expired challenge", func(opts []byte) string {
		p.clock.add(ceremonyFor + time.Second)
		return k.get(t, opts)
	})
	refused("a reused challenge", func(opts []byte) string {
		answer := k.get(t, opts)
		code, body, cookies := p.finish(cookie, UseStepUp, answer)
		if code != 200 {
			t.Fatalf("the first use: %d %s", code, body)
		}
		cookie = next(cookie, cookies)
		p.clock.add(stepUpFor + time.Second)
		return answer
	})
	refused("an answer to a challenge Studio never gave", func([]byte) string {
		code, body, _ := p.finish(cookie, UseStepUp, k.get(t, []byte(`{"publicKey":{"challenge":"AAAAAAAAAAAAAAAAAAAAAA","rpId":"testhost.fritz.box"}}`)))
		if code != 400 {
			t.Fatalf("an answer to a made-up challenge: %d %s", code, body)
		}
		return k.get(t, []byte(`{"publicKey":{"challenge":"AAAAAAAAAAAAAAAAAAAAAA","rpId":"testhost.fritz.box"}}`))
	})
	var failed int
	log, _ := p.st.RemoteLog(context.Background(), 100)
	for _, e := range log {
		if e.Kind == LogFailed {
			failed += e.Count
		}
	}
	if failed < 9 {
		t.Fatalf("failed attempts in the log: %d, want at least 9", failed)
	}
	// The other device's passkey still works for the other device.
	if code, body, _ := p.check(other, UseStepUp, theirs); code != 200 {
		t.Fatalf("the other device's own check: %d %s", code, body)
	}
}

// TestPasskeySignsInAgain: an expired device with a passkey is signed out, not revoked, and
// its passkey signs it in with a new secret. One without a passkey is revoked.
func TestPasskeySignsInAgain(t *testing.T) {
	p := newPasskeyTest(t)
	cookie := pair(t, p.testServer, p.c)
	k := newSoftKey(t)
	cookie = p.register(cookie, k)
	plain := pair(t, p.testServer, p.c)

	p.clock.add(deviceIdle + time.Hour)
	code, body, _ := p.call("GET", "/api/whoami", cookie, "")
	if code != 401 || problem(body) != ProblemSignIn {
		t.Fatalf("after 14 idle days: %d %s", code, body)
	}
	if code, body := p.options(cookie, UseStepUp); code != 401 || problem(body) != ProblemSignIn {
		t.Fatalf("a step-up while signed out: %d %s", code, body)
	}
	code, body, _ = p.call("GET", "/api/auth/status", cookie, "")
	var st statusView
	_ = json.Unmarshal(body, &st)
	if code != 200 || st.Authenticated || !st.SignIn || st.Device == nil || !st.Device.SignedOut {
		t.Fatalf("status while signed out: %d %s", code, body)
	}
	if code, _, _ := p.call("GET", "/api/whoami", plain, ""); code != 401 {
		t.Fatalf("the device without a passkey: %d", code)
	}
	list, _ := p.Devices.List(context.Background())
	if len(list) != 1 || !list[0].SignedOut {
		t.Fatalf("devices: %+v; want the signed-out one alone", list)
	}

	code, body, cookies := p.check(cookie, UseSignIn, k)
	if code != 200 || len(cookies) != 1 || cookies[0].Name != DeviceCookie {
		t.Fatalf("sign in: %d %s, cookies %v", code, body, cookies)
	}
	fresh := cookies[0].Name + "=" + cookies[0].Value
	if fresh == cookie || cookies[0].MaxAge < int((300*24*time.Hour).Seconds()) {
		t.Fatalf("the new cookie: %+v", cookies[0])
	}
	if code, _, _ := p.call("GET", "/api/whoami", cookie, ""); code != 401 {
		t.Fatalf("the old cookie after signing in: %d, want 401", code)
	}
	if code, _, _ := p.call("GET", "/api/whoami", fresh, ""); code != 200 {
		t.Fatalf("the new cookie: %d", code)
	}
	if code, _ := p.push(fresh); code != 200 {
		t.Fatalf("push right after signing in: %d", code)
	}
	if code, body := p.options(fresh, UseSignIn); code != 409 {
		t.Fatalf("signing in a signed-in device: %d %s", code, body)
	}
	if !slices.Contains(p.logKinds(), LogSignedIn) {
		t.Fatalf("log kinds: %v", p.logKinds())
	}

	// A check renews the 90 days: used every 10 days, the device lasts past them.
	for range 10 {
		p.clock.add(10 * 24 * time.Hour)
		fresh = p.stepUp(fresh, k)
	}
	// Unseen for 90 days, it is revoked even with its passkey.
	p.clock.add(deviceLifetime + time.Hour)
	if code, body, _ := p.call("GET", "/api/whoami", fresh, ""); code != 401 || problem(body) == ProblemSignIn {
		t.Fatalf("after 90 unseen days: %d %s", code, body)
	}
	if left, _ := p.st.RemotePasskeys(context.Background()); len(left) != 0 {
		t.Fatalf("passkeys of the revoked device: %v", left)
	}
}

// TestPasskeyRevoke: revoking a device deletes its passkeys and ends its step-up window.
func TestPasskeyRevoke(t *testing.T) {
	p := newPasskeyTest(t)
	cookie := pair(t, p.testServer, p.c)
	k := newSoftKey(t)
	cookie = p.register(cookie, k)
	if code, _ := p.push(cookie); code != 200 {
		t.Fatalf("push in the window: %d", code)
	}
	list, _ := p.Devices.List(context.Background())
	if _, err := p.Devices.Revoke(context.Background(), "on the host", list[0].ID); err != nil {
		t.Fatal(err)
	}
	if code, _ := p.push(cookie); code != 401 {
		t.Fatalf("push after the revoke: %d, want 401", code)
	}
	if code, body := p.options(cookie, UseSignIn); code != 401 || problem(body) == ProblemSignIn {
		t.Fatalf("signing in a revoked device: %d %s", code, body)
	}
	if left, _ := p.st.RemotePasskeys(context.Background()); len(left) != 0 {
		t.Fatalf("passkeys after the revoke: %v", left)
	}
}

// TestPasskeyNeedsAName: a device that opens Studio by its address can't have a passkey.
func TestPasskeyNeedsAName(t *testing.T) {
	p := newPasskeyTest(t)
	cookie := pair(t, p.testServer, p.c)
	origin := "https://10.1.2.3:17881"
	req, _ := http.NewRequest("POST", origin+"/api/auth/passkey/options", strings.NewReader(`{"use":"register"}`))
	req.Header.Set("Origin", origin)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Cookie", cookie)
	resp, err := p.c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 409 || problem(body) != ProblemAddress {
		t.Fatalf("options by address: %d %s", resp.StatusCode, body)
	}
}

func TestStepUpProblem(t *testing.T) {
	until := time.Now().Add(time.Minute)
	for _, tc := range []struct {
		name string
		ctx  context.Context
		want string
	}{
		{"the host", context.Background(), ""},
		{"no passkey", WithDevice(context.Background(), Device{}), ProblemNoPasskey},
		{"no check", WithDevice(context.Background(), Device{Passkeys: []Passkey{{}}}), ProblemStepUp},
		{"a recent check", WithDevice(context.Background(), Device{Passkeys: []Passkey{{}}, StepUpUntil: &until}), ""},
	} {
		got := ""
		if p := StepUpProblem(tc.ctx); p != nil {
			got = p.Type
		}
		if got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

// TestCookieCopyLosesStepUp: a copy of a device's cookie can't add a passkey of its own, and
// stops working at the owner's next passkey check. Requests the owner's browser sent before
// the new cookie arrived still steer for a minute, without step-up.
func TestCookieCopyLosesStepUp(t *testing.T) {
	p := newPasskeyTest(t)
	owner := pair(t, p.testServer, p.c)
	k := newSoftKey(t)
	owner = p.register(owner, k)
	p.clock.add(time.Hour) // the pairing's window and the first passkey's step-up are long closed
	stolen := owner

	// No check at all, then the owner's step-up window: neither lets the copy add a passkey.
	if code, body := p.options(stolen, UseRegister); code != 403 || problem(body) != ProblemPasskeyCheck {
		t.Fatalf("the copy adding a passkey: %d %s", code, body)
	}
	owner = p.stepUp(owner, k)
	if code, body := p.options(stolen, UseRegister); code != 409 {
		t.Fatalf("the copy adding a passkey after the owner's check: %d %s, want 409", code, body)
	}
	if code, body := p.options(stolen, UseRegisterCheck); code != 409 {
		t.Fatalf("the copy starting a check after the owner's: %d %s, want 409", code, body)
	}
	// In its last minute the old cookie steers, without step-up, and isn't cleared.
	code, body, cookies := p.call("GET", "/api/whoami", stolen, "")
	if code != 200 || len(cookies) != 0 {
		t.Fatalf("the old cookie right after the check: %d %s, cookies %v", code, body, cookies)
	}
	if code, typ := p.push(stolen); code != 403 || typ != ProblemStepUp {
		t.Fatalf("the old cookie pushing right after the check: %d %q", code, typ)
	}
	if code, _ := p.push(owner); code != 200 {
		t.Fatalf("the owner pushing: %d", code)
	}
	code, body, _ = p.call("GET", "/api/auth/status", stolen, "")
	var st statusView
	_ = json.Unmarshal(body, &st)
	if code != 200 || !st.Authenticated || st.Device == nil || st.Device.StepUpUntil != nil {
		t.Fatalf("status with the old cookie: %d %s", code, body)
	}
	if kinds := p.logKinds(); slices.Contains(kinds, LogFailed) {
		t.Fatalf("the old cookie counted as a failed check in its last minute: %v", kinds)
	}
	// Then it stops working, and is cleared.
	p.clock.add(staleFor + time.Second)
	code, _, cookies = p.call("GET", "/api/whoami", stolen, "")
	if code != 401 || len(cookies) != 1 || cookies[0].MaxAge >= 0 {
		t.Fatalf("the old cookie a minute on: %d, cookies %v", code, cookies)
	}
	if code, _, _ := p.call("GET", "/api/whoami", owner, ""); code != 200 {
		t.Fatalf("the owner a minute on: %d", code)
	}

	// A copy made after the owner's check rides its step-up window, but can't keep it: adding
	// a passkey needs a check of its own.
	stolen = owner
	if code, _ := p.push(stolen); code != 200 {
		t.Fatalf("a fresh copy in the window: %d", code)
	}
	if code, body := p.options(stolen, UseRegister); code != 403 || problem(body) != ProblemPasskeyCheck {
		t.Fatalf("a fresh copy adding a passkey: %d %s", code, body)
	}
}

// TestRemovePasskeyNeedsACheck: the host removes any passkey. A device removes its own last
// passkey without a check, and any other passkey only after one.
func TestRemovePasskeyNeedsACheck(t *testing.T) {
	p := newPasskeyTest(t)
	ctx := context.Background()
	a := pair(t, p.testServer, p.c)
	ka := newSoftKey(t)
	a = p.register(a, ka)
	code, _, cookies := p.check(a, UseRegisterCheck, ka)
	if code != 200 {
		t.Fatalf("a check to add a passkey: %d", code)
	}
	a = p.register(next(a, cookies), newSoftKey(t))
	b := pair(t, p.testServer, p.c)
	b = p.register(b, newSoftKey(t))
	_, _ = a, b
	list, _ := p.Devices.List(ctx)
	if len(list) != 2 {
		t.Fatalf("devices: %+v", list)
	}
	devA, devB := list[0], list[1]
	if len(devA.Passkeys) == 1 {
		devA, devB = devB, devA
	}
	if len(devA.Passkeys) != 2 || len(devB.Passkeys) != 1 {
		t.Fatalf("devices: %+v", list)
	}
	until := p.clock.now().Add(time.Minute)
	steer := func(d Device) context.Context { d.StepUpUntil = nil; return WithDevice(ctx, d) }
	checked := func(d Device) context.Context { d.StepUpUntil = &until; return WithDevice(ctx, d) }
	stepUp := func(err error) bool {
		var pr *Problem
		return errors.As(err, &pr) && pr.Type == ProblemStepUp && pr.Status == 403
	}
	if err := p.Devices.RemovePasskey(steer(devA), "by A", devA.ID, devA.Passkeys[0].ID); !stepUp(err) {
		t.Fatalf("A removing one of its two passkeys without a check: %v", err)
	}
	if err := p.Devices.RemovePasskey(steer(devA), "by A", devB.ID, devB.Passkeys[0].ID); !stepUp(err) {
		t.Fatalf("A removing B's passkey without a check: %v", err)
	}
	if err := p.Devices.RemovePasskey(checked(devA), "by A", devA.ID, devA.Passkeys[0].ID); err != nil {
		t.Fatalf("A removing one of its two passkeys after a check: %v", err)
	}
	if err := p.Devices.RemovePasskey(steer(devA), "by A", devA.ID, devA.Passkeys[1].ID); err != nil {
		t.Fatalf("A removing its last passkey: %v", err)
	}
	if err := p.Devices.RemovePasskey(ctx, "on the host", devB.ID, devB.Passkeys[0].ID); err != nil {
		t.Fatalf("the host removing B's passkey: %v", err)
	}
	if left, _ := p.st.RemotePasskeys(ctx); len(left) != 0 {
		t.Fatalf("passkeys left: %v", left)
	}
}
