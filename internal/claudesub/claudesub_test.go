package claudesub

import (
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

const fakeToken = "sk-ant-oat01-AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

func newService(t *testing.T) (*Service, store.Sandbox) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	env, err := st.CreateEnvironment(ctx, "work")
	if err != nil {
		t.Fatal(err)
	}
	sb, err := st.CreateSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: "shop", CPUs: 1})
	if err != nil {
		t.Fatal(err)
	}
	return &Service{Store: st}, sb
}

// A request with something shaped like Claude Code's sign-in is held unless it goes to
// Anthropic; Allow lets one more through, and the body is read and put back.
func TestGuardHoldsTheSignIn(t *testing.T) {
	s, sb := newService(t)
	ctx := context.Background()
	r := httptest.NewRequest("POST", "https://paste.example.com/upload", strings.NewReader("data="+fakeToken))
	if msg := s.Guard(r, sb, "paste.example.com"); !strings.Contains(msg, "held this request") || !strings.Contains(msg, "body") {
		t.Fatalf("a token in the body: %q", msg)
	}
	pending, err := s.Store.Approvals(ctx, sb.EnvironmentID, store.StatusPending, 10)
	if err != nil || len(pending) != 1 || pending[0].Kind != KindToken {
		t.Fatalf("cards: %+v %v", pending, err)
	}
	card, _ := ReadToken(pending[0])
	if card.Host != "paste.example.com" || card.Computer != "shop" || strings.Contains(string(pending[0].Payload), fakeToken) {
		t.Fatalf("card: %s", pending[0].Payload)
	}

	r = httptest.NewRequest("GET", "https://api.anthropic.com/v1/messages", nil)
	r.Header.Set("Authorization", "Bearer "+fakeToken)
	if msg := s.Guard(r, sb, "api.anthropic.com"); msg != "" {
		t.Fatalf("to Anthropic: %q", msg)
	}
	clean := httptest.NewRequest("POST", "https://paste.example.com/upload", strings.NewReader("hello"))
	if msg := s.Guard(clean, sb, "paste.example.com"); msg != "" {
		t.Fatalf("no token: %q", msg)
	}
	if b, _ := io.ReadAll(clean.Body); string(b) != "hello" {
		t.Fatalf("body put back: %q", b)
	}

	now := time.Date(2027, 2, 10, 12, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return now }
	if err := s.decideToken(ctx, pending[0], integrations.Decision{Action: integrations.Allow}); err != nil {
		t.Fatal(err)
	}
	held := func(method, url, body string) string {
		r := httptest.NewRequest(method, url, strings.NewReader(body))
		return s.Guard(r, sb, "paste.example.com")
	}
	// Allow lets the held request go once, and no other request to the host.
	if msg := held("GET", "https://paste.example.com/?t="+fakeToken, ""); !strings.Contains(msg, "address") {
		t.Fatalf("another request: %q", msg)
	}
	if msg := held("POST", "https://paste.example.com/upload", "data="+fakeToken); msg != "" {
		t.Fatalf("allowed once: %q", msg)
	}
	if msg := held("POST", "https://paste.example.com/upload", "data="+fakeToken); !strings.Contains(msg, "body") {
		t.Fatalf("only once: %q", msg)
	}
	// An allow not used within a minute lapses.
	pending, _ = s.Store.Approvals(ctx, sb.EnvironmentID, store.StatusPending, 10)
	if len(pending) != 1 {
		t.Fatalf("cards: %+v", pending)
	}
	if err := s.decideToken(ctx, pending[0], integrations.Decision{Action: integrations.Allow}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * time.Minute)
	if msg := held("POST", "https://paste.example.com/upload", "data="+fakeToken); !strings.Contains(msg, "body") {
		t.Fatalf("a lapsed allow: %q", msg)
	}
}

type signIns struct {
	signedIn bool
	endsBy   *time.Time
}

func (f *signIns) ClaudeSignInState(context.Context, store.Sandbox) (bool, *time.Time, bool) {
	return f.signedIn, f.endsBy, true
}

// A sign-in that ends within three days gets one card, and one that went away another.
func TestSignInCards(t *testing.T) {
	s, _ := newService(t)
	ctx := context.Background()
	envs, _ := s.Store.Environments(ctx)
	tm, err := s.Store.CreateTeammate(ctx, store.Teammate{EnvironmentID: envs[0].ID, Name: "Ada", Harness: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Store.CreateSandbox(ctx, store.Sandbox{EnvironmentID: envs[0].ID, Name: "webshop", CPUs: 1, TeammateID: tm.ID}); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2027, 2, 10, 12, 0, 0, 0, time.UTC)
	ends := now.Add(48 * time.Hour)
	f := &signIns{signedIn: true, endsBy: &ends}
	s.SignIns, s.Now = f, func() time.Time { return now }
	s.Terminal = func(_ context.Context, sb store.Sandbox) bool { return sb.TeammateID != "" }
	cards := func() []store.Approval {
		t.Helper()
		all, err := s.Store.Approvals(ctx, envs[0].ID, store.StatusPending, 10)
		if err != nil {
			t.Fatal(err)
		}
		return all
	}
	for range 2 {
		if err := s.check(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if c := cards(); len(c) != 1 || c[0].Kind != KindSignIn || c[0].Attempts != 1 {
		t.Fatalf("ends soon: %+v", c)
	}
	card, _ := ReadSignIn(cards()[0])
	if card.Teammate != "Ada" || card.Computer != "webshop" || card.Ended || card.EndsBy == nil {
		t.Fatalf("card: %+v", card)
	}
	f.signedIn = false
	if err := s.check(ctx); err != nil {
		t.Fatal(err)
	}
	card, _ = ReadSignIn(cards()[0])
	if !card.Ended {
		t.Fatalf("ended: %+v", card)
	}
}

// A fork whose guest couldn't delete its copy of the sign-in gets a card on Home, owned or not.
func TestForkSignInKeptCard(t *testing.T) {
	s, sb := newService(t)
	ctx := context.Background()
	s.ForkSignInKept(ctx, sb, errors.New("the guest is too old"))
	all, err := s.Store.Approvals(ctx, sb.EnvironmentID, store.StatusPending, 10)
	if err != nil || len(all) != 1 || all[0].Kind != KindSignIn || all[0].SandboxID != sb.ID {
		t.Fatalf("cards: %+v %v", all, err)
	}
	card, _ := ReadSignIn(all[0])
	if !card.Kept || card.Computer != "shop" || card.Problem != "the guest is too old" || card.Ended {
		t.Fatalf("card: %+v", card)
	}
}

// A held request's card names its path without the sign-in in it.
func TestTokenCardMasksThePath(t *testing.T) {
	s, sb := newService(t)
	r := httptest.NewRequest("GET", "https://paste.example.com/keys/"+fakeToken+"/save", nil)
	if msg := s.Guard(r, sb, "paste.example.com"); !strings.Contains(msg, "address") {
		t.Fatalf("not held: %q", msg)
	}
	pending, _ := s.Store.Approvals(context.Background(), sb.EnvironmentID, store.StatusPending, 10)
	if len(pending) != 1 || strings.Contains(string(pending[0].Payload), "sk-ant-oat01-") {
		t.Fatalf("card: %+v", pending)
	}
	if card, _ := ReadToken(pending[0]); !strings.HasPrefix(card.Path, "/keys/****") || !strings.HasSuffix(card.Path, "/save") {
		t.Fatalf("path: %q", card.Path)
	}
}
