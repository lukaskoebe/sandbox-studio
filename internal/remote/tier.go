package remote

import (
	"encoding/json"
	"net/http"
)

// Tier says who may call an API operation (docs/design/remote-access.md, "What a paired device may
// do"). Every operation has one; one without is Local, so a new route fails closed.
type Tier string

const (
	// Read is everything the UI shows, except secret values: any paired device.
	Read Tier = "read"
	// Steer is chats, answers, comments, approvals of network requests and browser clicks,
	// starting and stopping computers, terminals, tasks and Lead plans: any paired device.
	Steer Tier = "steer"
	// StepUp is what a device may do after a passkey check, which comes later; until then it
	// is the host's only. Pushes, credential fills, wide rules, settings, deletes.
	StepUp Tier = "step-up"
	// Local is the host's only, always: a session of the host's own browser or app.
	Local Tier = "local"
)

// Device reports whether a paired device may call an operation of tier t.
func (t Tier) Device() bool { return t == Read || t == Steer }

// HostOnly is what a device is told when it calls an operation it may not.
const HostOnly = "Do this on the computer running Studio. A paired device can follow, chat and approve, but not change settings, push, or read secrets."

// Tiers refuses a device the routes its tier doesn't allow. tier returns the tier of the
// route a request goes to; it is Local for a route without one.
func Tiers(tier func(*http.Request) Tier, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !tier(r).Device() {
			Forbidden(w, HostOnly)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Forbidden answers 403 with a problem the web UI shows as it is.
func Forbidden(w http.ResponseWriter, detail string) {
	writeProblem(w, http.StatusForbidden, "Only on the host", detail)
}

func writeProblem(w http.ResponseWriter, status int, title, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(struct {
		Status int    `json:"status"`
		Title  string `json:"title"`
		Detail string `json:"detail"`
	}{status, title, detail})
}
