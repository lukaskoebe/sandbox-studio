package remote

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func fakeAdd(added *int) func(ctx context.Context, name, ua, ip string) (Device, string, error) {
	return func(context.Context, string, string, string) (Device, string, error) {
		*added++
		return Device{ID: "dev1"}, "dev1.secret", nil
	}
}

func TestPairingCodeAndAllow(t *testing.T) {
	c := &clock{time.Now()}
	ps := &Pairings{now: c.now}
	p, err := ps.Open()
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Code) != 9 || p.Code[4] != '-' || strings.ContainsAny(p.Code, "ILOU") {
		t.Fatalf("code %q, want XXXX-XXXX in Crockford base32", p.Code)
	}
	// Typed in lower case, without the hyphen.
	claim, token, err := ps.Claim("", strings.ToLower(strings.ReplaceAll(p.Code, "-", "")), "  Lukas's   iPhone ", "Mozilla/5.0 (iPhone)", "192.168.178.31")
	if err != nil {
		t.Fatal(err)
	}
	if claim.Name != "Lukas's iPhone" || len(claim.Words) != 2 || token == "" {
		t.Fatalf("claim %+v", claim)
	}
	// No device, and no cookie, before the host allows it.
	if state, cookie := ps.Status(token); state != PairingClaimed || cookie != "" {
		t.Fatalf("before Allow: %s %q", state, cookie)
	}
	if state, cookie := ps.Status("wrong"); state != PairingClosed || cookie != "" {
		t.Fatalf("a wrong claim token: %s %q", state, cookie)
	}
	// A second phone with the same code: the pairing is taken.
	if _, _, err := ps.Claim("", p.Code, "other", "", "192.168.178.40"); !errors.Is(err, ErrClaimed) {
		t.Fatalf("a second claim: %v, want ErrClaimed", err)
	}
	added := 0
	if _, err := ps.Allow(context.Background(), p.ID, fakeAdd(&added)); err != nil || added != 1 {
		t.Fatalf("allow: %v, added %d", err, added)
	}
	state, cookie := ps.Status(token)
	if state != PairingAllowed || cookie != "dev1.secret" {
		t.Fatalf("after Allow: %s %q", state, cookie)
	}
	// The cookie is handed out once.
	if state, cookie := ps.Status(token); state != PairingClosed || cookie != "" {
		t.Fatalf("a second look: %s %q", state, cookie)
	}
	if _, err := ps.Allow(context.Background(), p.ID, fakeAdd(&added)); !errors.Is(err, ErrPairingGone) || added != 1 {
		t.Fatalf("a second Allow: %v, added %d", err, added)
	}
}

func TestPairingSecret(t *testing.T) {
	ps := &Pairings{}
	p, err := ps.Open()
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Secret) < 26 {
		t.Fatalf("secret %q is shorter than 128 bits", p.Secret)
	}
	if _, _, err := ps.Claim(strings.ToUpper(p.Secret), "", "Pixel", "", "10.0.0.2"); err != nil {
		t.Fatal(err)
	}
}

func TestPairingDeny(t *testing.T) {
	ps := &Pairings{}
	p, _ := ps.Open()
	_, token, err := ps.Claim(p.Secret, "", "Phone", "", "10.0.0.2")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ps.Deny(p.ID); err != nil {
		t.Fatal(err)
	}
	added := 0
	if _, err := ps.Allow(context.Background(), p.ID, fakeAdd(&added)); err == nil || added != 0 {
		t.Fatalf("Allow after Deny: %v, added %d", err, added)
	}
	if state, cookie := ps.Status(token); state != PairingClosed || cookie != "" {
		t.Fatalf("after Deny: %s %q", state, cookie)
	}
}

func TestPairingExpires(t *testing.T) {
	c := &clock{time.Now()}
	ps := &Pairings{now: c.now}
	p, _ := ps.Open()
	c.t = c.t.Add(codeLifetime)
	if _, _, err := ps.Claim("", p.Code, "Phone", "", "10.0.0.2"); !errors.Is(err, ErrNoPairing) {
		t.Fatalf("a claim after 5 minutes: %v, want ErrNoPairing", err)
	}
	if got, ok := ps.Current(p.ID); !ok || got.State != PairingClosed {
		t.Fatalf("after 5 minutes: %+v %v", got, ok)
	}

	// Claimed, the host has 2 minutes to allow.
	p, _ = ps.Open()
	if _, _, err := ps.Claim("", p.Code, "Phone", "", "10.0.0.2"); err != nil {
		t.Fatal(err)
	}
	c.t = c.t.Add(allowWithin)
	added := 0
	if _, err := ps.Allow(context.Background(), p.ID, fakeAdd(&added)); err == nil || added != 0 {
		t.Fatalf("Allow after 2 minutes: %v, added %d", err, added)
	}
}

func TestPairingWrongCodes(t *testing.T) {
	ps := &Pairings{}
	p, _ := ps.Open()
	for i := range maxWrongCodes {
		if _, _, err := ps.Claim("", "0000-0000", "Phone", "", "10.0.0.9"); !errors.Is(err, ErrWrongCode) {
			t.Fatalf("wrong code %d: %v", i+1, err)
		}
	}
	// The pairing is closed now: the right code doesn't work either.
	if _, _, err := ps.Claim("", p.Code, "Phone", "", "10.0.0.2"); !errors.Is(err, ErrNoPairing) {
		t.Fatalf("the right code after 5 wrong ones: %v, want ErrNoPairing", err)
	}
	if got, _ := ps.Current(p.ID); got.State != PairingClosed || got.WrongCodes != maxWrongCodes {
		t.Fatalf("pairing %+v", got)
	}
	// A wrong secret counts too.
	p, _ = ps.Open()
	if _, _, err := ps.Claim("aaaaaaaaaaaaaaaaaaaaaaaaaa", "", "Phone", "", "10.0.0.9"); !errors.Is(err, ErrWrongCode) {
		t.Fatalf("wrong secret: %v", err)
	}
	if _, _, err := ps.Claim("", "", "Phone", "", "10.0.0.9"); !errors.Is(err, ErrWrongCode) {
		t.Fatalf("nothing: %v", err)
	}
}

func TestOnePairingAtATime(t *testing.T) {
	ps := &Pairings{}
	first, _ := ps.Open()
	second, _ := ps.Open()
	if first.Code == second.Code && first.Secret == second.Secret {
		t.Fatal("two pairings share their code and secret")
	}
	if _, ok := ps.Current(first.ID); ok {
		t.Fatal("the first pairing is still there")
	}
	if _, _, err := ps.Claim(first.Secret, "", "Phone", "", "10.0.0.2"); !errors.Is(err, ErrWrongCode) {
		t.Fatalf("the first pairing's secret: %v, want ErrWrongCode", err)
	}
	if _, _, err := ps.Claim(second.Secret, "", "Phone", "", "10.0.0.2"); err != nil {
		t.Fatal(err)
	}
}

func TestNormalizeCode(t *testing.T) {
	if got := normalizeCode("abcd-ef1o"); got != "ABCDEF10" {
		t.Errorf("normalizeCode = %q", got)
	}
	if got := normalizeCode(" il "); got != "11" {
		t.Errorf("normalizeCode = %q", got)
	}
}
