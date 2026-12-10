package api

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// TestUnknown: an environment asks unless it is set to deny what nothing has answered, and a
// rule can be made for a time that Studio counts.
func TestUnknown(t *testing.T) {
	ctx := context.Background()
	h, s := newTestServer(t)
	env := newEnvironment(t, s, "work")
	base := testOrigin + "/api/environments/" + env.ID

	if e, _ := s.Store.Environment(ctx, env.ID); e.Unknown != store.UnknownAsk {
		t.Fatalf("a new environment: unknown %q", e.Unknown)
	}
	got := decode[store.Environment](t, do(h, "PUT", base+"/unknown", `{"unknown":"deny"}`))
	if got.Unknown != store.UnknownDeny {
		t.Fatalf("set to deny: %+v", got)
	}
	for _, e := range decode[[]store.Environment](t, do(h, "GET", testOrigin+"/api/environments", "")) {
		if e.ID == env.ID && e.Unknown != store.UnknownDeny {
			t.Errorf("listed: unknown %q", e.Unknown)
		}
	}
	if rec := do(h, "PUT", base+"/unknown", `{"unknown":"allow"}`); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("unknown: allow: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "PUT", testOrigin+"/api/environments/nope/unknown", `{"unknown":"ask"}`); rec.Code != http.StatusNotFound {
		t.Errorf("an unknown environment: %d", rec.Code)
	}

	// A rule for a time: Studio counts it from now.
	before := time.Now()
	rec := do(h, "POST", base+"/rules", `{"host":"api.example.com","ports":[443],"action":"allow","lifetime":"2h"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("a rule for two hours: %d %s", rec.Code, rec.Body)
	}
	r := decode[store.Rule](t, rec)
	if r.ExpiresAt == nil || r.ExpiresAt.Before(before.Add(119*time.Minute)) || r.ExpiresAt.After(before.Add(121*time.Minute)) {
		t.Fatalf("its expiry: %v", r.ExpiresAt)
	}
	if r := decode[store.Rule](t, do(h, "POST", base+"/rules", `{"host":"always.example.com","action":"allow","lifetime":"always"}`)); r.ExpiresAt != nil {
		t.Errorf("a rule for good expires at %v", r.ExpiresAt)
	}
	for body, why := range map[string]string{
		`{"host":"a.example.com","action":"allow","lifetime":"once"}`:                                  "once keeps nothing",
		`{"host":"a.example.com","action":"allow","lifetime":"session"}`:                               "a rule has no session",
		`{"host":"a.example.com","action":"allow","lifetime":"10s"}`:                                   "under a minute",
		`{"host":"a.example.com","action":"allow","lifetime":"1h","expiresAt":"2099-01-01T00:00:00Z"}`: "both ways to say how long",
		`{"host":"a.example.com","action":"allow","lifetime":"soon"}`:                                  "no lifetime",
	} {
		if rec := do(h, "POST", base+"/rules", body); rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d %s", why, rec.Code, rec.Body)
		}
	}
}
