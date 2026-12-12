package remote

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/events"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/webauth"
)

const (
	// DeviceCookie holds a paired device's ID and secret. The __Host- prefix makes the
	// browser keep it to this exact host, sent over HTTPS only, for every path. The loopback
	// listener refuses requests that carry it.
	DeviceCookie = webauth.DeviceCookie

	// deviceIdle is how long a device may go unseen before it has to pair again, and
	// deviceLifetime how long after pairing it has to anyway. A device with a passkey signs in
	// again instead, until it has been unseen for deviceLifetime.
	deviceIdle     = 14 * 24 * time.Hour
	deviceLifetime = 90 * 24 * time.Hour
	// seenEvery is how often a device's last-seen time is written to the store; the copy in
	// memory is exact.
	seenEvery = time.Minute
	// maxStreams is how many event streams and sockets one device may have open.
	maxStreams = 32
	// failedChecks failed device checks a minute from one address block it for failedBlock.
	failedChecks = 10
	failedBlock  = 10 * time.Minute
	maxNameLen   = 64
	// staleFor is how long the cookie a passkey ceremony replaced still steers. Requests the
	// browser sent before the new cookie arrived mustn't sign the page out.
	staleFor = time.Minute
)

// Log kinds.
const (
	LogPaired  = "paired"
	LogDenied  = "denied"
	LogRevoked = "revoked"
	LogExpired = "expired"
	LogNewIP   = "new-ip"
	LogFailed  = "failed"
	// Stage 2: passkeys.
	LogPasskeyAdded   = "passkey-added"
	LogPasskeyRemoved = "passkey-removed"
	LogSignedIn       = "signed-in"
	LogStepUp         = "step-up"
)

// Device is a paired device, as the API lists it.
type Device struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	UserAgent string    `json:"userAgent"`
	PairedAt  time.Time `json:"pairedAt"`
	LastSeen  time.Time `json:"lastSeen"`
	LastIP    string    `json:"lastIp"`
	Passkeys  []Passkey `json:"passkeys"`
	SignedOut bool      `json:"signedOut,omitempty" doc:"Its pairing expired; its passkey signs it in again"`
	// The windows are open while set.
	StepUpUntil        *time.Time `json:"stepUpUntil,omitempty" doc:"When its step-up window closes: 10 minutes after a passkey check"`
	PasskeyWindowUntil *time.Time `json:"passkeyWindowUntil,omitempty" doc:"Until when it may add a passkey without a check: 10 minutes after pairing, or after the host allowed it"`
}

type deviceKey struct{}

// DeviceFrom returns the paired device a request came from, if it came over the remote
// listener; requests on loopback have none.
func DeviceFrom(ctx context.Context) (Device, bool) {
	d, ok := ctx.Value(deviceKey{}).(Device)
	return d, ok
}

// WithDevice marks ctx as a request from d, for tests.
func WithDevice(ctx context.Context, d Device) context.Context {
	return context.WithValue(ctx, deviceKey{}, d)
}

// Devices are the paired devices: an in-memory copy of the store's, which every request on
// the remote listener is checked against, the requests each has under way, so that a revoke
// ends them at once, and the remote access log.
type Devices struct {
	Store *store.Store
	Bus   *events.Bus
	Log   *slog.Logger

	now func() time.Time

	mu       sync.Mutex
	loaded   bool
	devices  map[string]*device
	failures *limiter
}

type device struct {
	store.RemoteDevice
	written time.Time // the last-seen time the store has
	live    map[*live]struct{}
	streams int

	passkeys []store.RemotePasskey
	// stepUpUntil ends the step-up window a passkey check opened, and passkeyUntil the window
	// in which the device may add a first passkey without one. addUntil ends the time in which
	// a device with a passkey may add another, after a check for that. All live in memory
	// only: a restart closes them.
	stepUpUntil, passkeyUntil, addUntil time.Time
	ceremony                            *ceremony
	signedOut                           bool // its pairing expired, and it waits to sign in again
	// staleHash is the secret a passkey ceremony replaced, which steers until staleUntil.
	staleHash  []byte
	staleUntil time.Time
}

// live is a request under way: revoking its device cancels it and closes its connection.
type live struct {
	cancel context.CancelFunc
	conn   net.Conn
}

func (ds *Devices) clock() time.Time {
	if ds.now != nil {
		return ds.now()
	}
	return time.Now()
}

func (ds *Devices) logger() *slog.Logger {
	if ds.Log != nil {
		return ds.Log
	}
	return slog.Default()
}

// load reads the devices from the store once.
func (ds *Devices) loadLocked(ctx context.Context) error {
	if ds.loaded {
		return nil
	}
	if ds.Store == nil {
		return errors.New("remote access has no store")
	}
	list, err := ds.Store.RemoteDevices(ctx)
	if err != nil {
		return err
	}
	passkeys, err := ds.Store.RemotePasskeys(ctx)
	if err != nil {
		return err
	}
	ds.devices = map[string]*device{}
	for _, d := range list {
		ds.devices[d.ID] = &device{RemoteDevice: d, written: d.LastSeen, live: map[*live]struct{}{}}
	}
	for _, p := range passkeys {
		if d, ok := ds.devices[p.DeviceID]; ok {
			d.passkeys = append(d.passkeys, p)
		}
	}
	ds.failures = newLimiter(time.Minute, failedChecks, failedBlock)
	ds.loaded = true
	return nil
}

// List returns the paired devices, oldest first.
func (ds *Devices) List(ctx context.Context) ([]Device, error) {
	ds.mu.Lock()
	defer ds.mu.Unlock()
	if err := ds.loadLocked(ctx); err != nil {
		return nil, err
	}
	out := []Device{}
	now := ds.clock()
	for _, d := range ds.devices {
		out = append(out, d.view(now))
	}
	slices.SortFunc(out, func(a, b Device) int {
		return cmp.Or(a.PairedAt.Compare(b.PairedAt), strings.Compare(a.ID, b.ID))
	})
	return out, nil
}

// requestView is d as a request with a cookie in state sees it: a stale cookie has no
// step-up window, and may not add a passkey.
func (d *device) requestView(now time.Time, state cookieState) Device {
	v := d.view(now)
	if state == cookieStale {
		v.StepUpUntil, v.PasskeyWindowUntil = nil, nil
	}
	return v
}

func (d *device) view(now time.Time) Device {
	v := Device{ID: d.ID, Name: d.Name, UserAgent: d.UserAgent, PairedAt: d.PairedAt, LastSeen: d.LastSeen, LastIP: d.LastIP, Passkeys: []Passkey{},
		SignedOut: d.signedOut || (d.expired(now) && len(d.passkeys) > 0)}
	for _, p := range d.passkeys {
		v.Passkeys = append(v.Passkeys, passkeyView(p))
	}
	if now.Before(d.stepUpUntil) && !v.SignedOut {
		t := d.stepUpUntil
		v.StepUpUntil = &t
	}
	if now.Before(d.passkeyUntil) && !v.SignedOut {
		t := d.passkeyUntil
		v.PasskeyWindowUntil = &t
	}
	return v
}

// expired reports whether d's pairing has run out: unseen for deviceIdle, or deviceLifetime
// since it paired or last checked a passkey.
func (d *device) expired(now time.Time) bool {
	return now.Sub(d.LastSeen) > deviceIdle || now.Sub(d.SignedInAt) > deviceLifetime
}

// newSecret makes a secret for the device with id: its cookie's value, and the hash the
// store keeps.
func newSecret(id string) (cookie string, hash []byte, err error) {
	secret, err := randomToken(32, base64.RawURLEncoding)
	if err != nil {
		return "", nil, err
	}
	sum := sha256.Sum256([]byte(secret))
	return id + "." + secret, sum[:], nil
}

// replaceSecret takes d's new secret hash, which the store has. The old cookie stops
// working, except that with grace it still steers for staleFor, for the requests d's own
// browser sent before the new cookie arrived.
func (d *device) replaceSecret(hash []byte, now time.Time, grace bool) {
	d.staleHash, d.staleUntil = nil, time.Time{}
	if grace {
		d.staleHash, d.staleUntil = d.SecretHash, now.Add(staleFor)
	}
	d.SecretHash = hash
}

// add pairs a device and returns the value of its cookie.
func (ds *Devices) add(ctx context.Context, name, userAgent, ip string) (Device, string, error) {
	id, err := randomToken(10, base32NoPad)
	if err != nil {
		return Device{}, "", err
	}
	id = strings.ToLower(id)
	cookie, hash, err := newSecret(id)
	if err != nil {
		return Device{}, "", err
	}
	now := ds.clock()
	d := store.RemoteDevice{ID: id, Name: name, UserAgent: userAgent, SecretHash: hash, PairedAt: now, LastSeen: now, LastIP: ip,
		SignedInAt: now}
	ds.mu.Lock()
	defer ds.mu.Unlock()
	if err := ds.loadLocked(ctx); err != nil {
		return Device{}, "", err
	}
	if err := ds.Store.AddRemoteDevice(ctx, d); err != nil {
		return Device{}, "", err
	}
	// Pairing needed the host's Allow, which covers adding a first passkey right after.
	dev := &device{RemoteDevice: d, written: now, live: map[*live]struct{}{}, passkeyUntil: now.Add(passkeyWindowFor)}
	ds.devices[d.ID] = dev
	ds.publish()
	return dev.view(now), cookie, nil
}

// Rename names a device.
func (ds *Devices) Rename(ctx context.Context, id, name string) error {
	name = cleanName(name)
	if name == "" {
		return errors.New("the name is empty")
	}
	ds.mu.Lock()
	defer ds.mu.Unlock()
	if err := ds.loadLocked(ctx); err != nil {
		return err
	}
	d, ok := ds.devices[id]
	if !ok {
		return store.ErrNotFound
	}
	if err := ds.Store.RenameRemoteDevice(ctx, id, name); err != nil {
		return err
	}
	d.Name = name
	ds.publish()
	return nil
}

// Revoke revokes the devices named, or all of them without ids: their next request is refused,
// and the requests they have under way, event streams and terminals among them, end now.
// by says who revoked them, for the log.
func (ds *Devices) Revoke(ctx context.Context, by string, ids ...string) (int, error) {
	ds.mu.Lock()
	defer ds.mu.Unlock()
	if err := ds.loadLocked(ctx); err != nil {
		return 0, err
	}
	if len(ids) > 0 {
		known := false
		for _, id := range ids {
			_, ok := ds.devices[id]
			known = known || ok
		}
		if !known {
			return 0, store.ErrNotFound
		}
	}
	revoked, err := ds.Store.RevokeRemoteDevices(ctx, ds.clock(), ids...)
	if err != nil {
		return 0, err
	}
	for _, r := range revoked {
		ds.dropLocked(r.ID)
		ds.logLocked(ctx, store.RemoteLogEntry{Kind: LogRevoked, DeviceID: r.ID, Device: r.Name, IP: r.LastIP, Detail: by})
	}
	ds.publish()
	return len(revoked), nil
}

// Paired reports whether the device id is paired and signed in now: what a grant given to one of
// its requests lasts as long as, such as an artifact's address (internal/api/artifacts.go).
func (ds *Devices) Paired(id string) bool {
	ds.mu.Lock()
	defer ds.mu.Unlock()
	d, ok := ds.devices[id]
	return ok && !d.signedOut && !d.expired(ds.clock())
}

// dropLocked forgets a device, its passkeys and step-up window with it, and ends what it has
// under way.
func (ds *Devices) dropLocked(id string) {
	d, ok := ds.devices[id]
	if !ok {
		return
	}
	delete(ds.devices, id)
	d.end()
}

// end ends what d has under way.
func (d *device) end() {
	for l := range d.live {
		l.cancel()
		if l.conn != nil {
			_ = l.conn.Close()
		}
	}
}

// endAll ends what every device has under way, and closes their windows, as when remote access
// is turned off.
func (ds *Devices) endAll() {
	ds.mu.Lock()
	defer ds.mu.Unlock()
	for _, d := range ds.devices {
		d.end()
		d.stepUpUntil, d.passkeyUntil, d.addUntil, d.ceremony = time.Time{}, time.Time{}, time.Time{}, nil
	}
}

// cookieState is what a device cookie says.
type cookieState int

const (
	cookieMissing   cookieState = iota // none, or more than one
	cookieWrong                        // it names no device, or has the wrong secret: a failed check
	cookieOK                           // a paired device
	cookieSignedOut                    // a device whose pairing expired, and whose passkey may sign it in again
	cookieExpired                      // a device whose pairing expired, revoked now
	// cookieStale is a paired device's secret that a passkey ceremony replaced in the last
	// minute. It steers, but has no step-up and starts no passkey ceremony; it is neither
	// counted as a failed check nor cleared, since the browser has the new cookie by then.
	cookieStale
)

// check finds the device a cookie value names, if its secret matches, and says whether its
// pairing holds. An expired device without a passkey is revoked. One with a passkey is signed
// out until the passkey signs it in again, or until it has been unseen for deviceLifetime.
func (ds *Devices) check(ctx context.Context, value string) (*device, cookieState) {
	id, secret, ok := strings.Cut(value, ".")
	if !ok || id == "" || secret == "" || len(value) > 256 {
		return nil, cookieWrong
	}
	d, ok := ds.devices[id]
	if !ok {
		return nil, cookieWrong
	}
	sum := sha256.Sum256([]byte(secret))
	now := ds.clock()
	if subtle.ConstantTimeCompare(sum[:], d.SecretHash) != 1 {
		if d.staleHash != nil && now.Before(d.staleUntil) && subtle.ConstantTimeCompare(sum[:], d.staleHash) == 1 &&
			!d.signedOut && !d.expired(now) {
			return d, cookieStale
		}
		return nil, cookieWrong
	}
	if !d.expired(now) {
		return d, cookieOK
	}
	if len(d.passkeys) > 0 && now.Sub(d.LastSeen) <= deviceLifetime {
		if !d.signedOut {
			d.signedOut = true
			d.stepUpUntil, d.passkeyUntil, d.addUntil, d.ceremony = time.Time{}, time.Time{}, time.Time{}, nil
			d.end()
			ds.logLocked(ctx, store.RemoteLogEntry{Kind: LogExpired, DeviceID: d.ID, Device: d.Name, IP: d.LastIP, Detail: "signed out until its passkey signs it in"})
			ds.publish()
		}
		return d, cookieSignedOut
	}
	if _, err := ds.Store.RevokeRemoteDevices(ctx, now, id); err != nil {
		ds.logger().Warn("remote access: revoke an expired device", "device", id, "err", err)
	}
	ds.dropLocked(id)
	ds.logLocked(ctx, store.RemoteLogEntry{Kind: LogExpired, DeviceID: d.ID, Device: d.Name, IP: d.LastIP})
	ds.publish()
	return nil, cookieExpired
}

// seen records a request of d from ip.
func (ds *Devices) seenLocked(ctx context.Context, d *device, ip string) {
	now := ds.clock()
	d.LastSeen = now
	moved := ip != d.LastIP
	if moved {
		ds.logLocked(ctx, store.RemoteLogEntry{Kind: LogNewIP, DeviceID: d.ID, Device: d.Name, IP: ip, Detail: d.LastIP})
		d.LastIP = ip
	}
	if moved || now.Sub(d.written) >= seenEvery {
		if err := ds.Store.TouchRemoteDevice(ctx, d.ID, now, ip); err != nil {
			ds.logger().Warn("remote access: record a device's last visit", "device", d.ID, "err", err)
		} else {
			d.written = now
		}
	}
}

// failed counts a failed device check from ip in the log and the address's limit.
func (ds *Devices) failedLocked(ctx context.Context, ip, detail string) {
	ds.failures.add(ip, ds.clock())
	ds.logLocked(ctx, failedEntry(ds.clock(), ip, detail))
}

func failedEntry(now time.Time, ip, detail string) store.RemoteLogEntry {
	return store.RemoteLogEntry{Kind: LogFailed, IP: ip, Detail: detail, Bucket: "failed/" + ip + "/" + now.UTC().Format("2006-01-02T15")}
}

func (ds *Devices) logLocked(ctx context.Context, e store.RemoteLogEntry) {
	if e.At.IsZero() {
		e.At = ds.clock()
	}
	if err := ds.Store.AddRemoteLog(context.WithoutCancel(ctx), e); err != nil {
		ds.logger().Warn("remote access: write the log", "kind", e.Kind, "err", err)
	}
	ds.logger().Info("remote access", "event", e.Kind, "device", e.Device, "ip", e.IP, "detail", e.Detail)
}

// Note writes an entry to the log.
func (ds *Devices) Note(ctx context.Context, e store.RemoteLogEntry) {
	ds.mu.Lock()
	defer ds.mu.Unlock()
	ds.logLocked(ctx, e)
	ds.publish()
}

func (ds *Devices) publish() {
	if ds.Bus != nil {
		ds.Bus.Publish(events.Event{Topic: events.TopicRemote})
	}
}

// track registers a request of d under way, and returns the function that ends its tracking.
// It refuses a stream past maxStreams.
func (ds *Devices) trackLocked(d *device, l *live, stream bool) (func(), bool) {
	if stream {
		if d.streams >= maxStreams {
			return nil, false
		}
		d.streams++
	}
	d.live[l] = struct{}{}
	return func() {
		ds.mu.Lock()
		defer ds.mu.Unlock()
		delete(d.live, l)
		if stream {
			d.streams--
		}
	}, true
}

// stream reports whether r opens an event stream or a socket, which stay open.
func stream(r *http.Request) bool {
	return Upgrade(r) || strings.Contains(r.Header.Get("Accept"), "text/event-stream") ||
		strings.HasSuffix(r.URL.Path, "/stream") || r.URL.Path == "/api/events"
}

var base32NoPad = base32.StdEncoding.WithPadding(base32.NoPadding)

type encoding interface{ EncodeToString([]byte) string }

func randomToken(n int, enc encoding) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return enc.EncodeToString(b), nil
}

// cleanName trims a device's name to one line of at most maxNameLen characters.
func cleanName(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > maxNameLen {
		s = string(r[:maxNameLen])
	}
	return s
}

// DescribeAgent names the browser and system in a User-Agent for the log, such as
// "Safari on iPhone"; empty when it can't tell.
func DescribeAgent(ua string) string {
	browser := ""
	switch {
	case strings.Contains(ua, "Firefox/") || strings.Contains(ua, "FxiOS/"):
		browser = "Firefox"
	case strings.Contains(ua, "Edg/") || strings.Contains(ua, "EdgiOS/"):
		browser = "Edge"
	case strings.Contains(ua, "Chrome/") || strings.Contains(ua, "CriOS/"):
		browser = "Chrome"
	case strings.Contains(ua, "Safari/"):
		browser = "Safari"
	}
	system := ""
	switch {
	case strings.Contains(ua, "iPhone"):
		system = "iPhone"
	case strings.Contains(ua, "iPad"):
		system = "iPad"
	case strings.Contains(ua, "Android"):
		system = "Android"
	case strings.Contains(ua, "Mac OS X") || strings.Contains(ua, "Macintosh"):
		system = "macOS"
	case strings.Contains(ua, "Windows"):
		system = "Windows"
	case strings.Contains(ua, "Linux"):
		system = "Linux"
	}
	switch {
	case browser != "" && system != "":
		return browser + " on " + system
	case browser != "":
		return browser
	}
	return system
}
