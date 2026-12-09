package integrations

import (
	"errors"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
)

func TestKindTakesItsLifetimes(t *testing.T) {
	once, session := approvals.Lifetime{Kind: approvals.Once}, approvals.Lifetime{Kind: approvals.Session}
	always, hour := approvals.Lifetime{Kind: approvals.Always}, approvals.Lifetime{For: time.Hour}
	for _, c := range []struct {
		name  string
		kind  ApprovalKind
		takes []approvals.Lifetime
		not   []approvals.Lifetime
	}{
		{"a kind that keeps nothing", ApprovalKind{}, []approvals.Lifetime{{}, once}, []approvals.Lifetime{session, always, hour}},
		{"once or always", ApprovalKind{Lifetimes: []string{approvals.Once, approvals.Always}}, []approvals.Lifetime{{}, once, always}, []approvals.Lifetime{session, hour}},
		{"the session or always", ApprovalKind{Lifetimes: []string{approvals.Session, approvals.Always}}, []approvals.Lifetime{{}, session, always}, []approvals.Lifetime{once, hour}},
		{"a time too", ApprovalKind{Lifetimes: []string{approvals.Once, approvals.Timed, approvals.Always}}, []approvals.Lifetime{{}, once, hour, always}, []approvals.Lifetime{session}},
	} {
		for _, l := range c.takes {
			if !c.kind.Takes(l) {
				t.Errorf("%s: doesn't take %q", c.name, l)
			}
		}
		for _, l := range c.not {
			if c.kind.Takes(l) {
				t.Errorf("%s: takes %q", c.name, l)
			}
		}
	}
}

func TestDecisionReadsItsKindsOptions(t *testing.T) {
	type options struct {
		Title string `json:"title,omitempty"`
		Force bool   `json:"force,omitempty"`
	}
	o := options{Title: "as proposed"}
	if err := (Decision{}).Read(&o); err != nil || o.Title != "as proposed" {
		t.Fatalf("no options: %+v, %v", o, err)
	}
	d := Decision{Options: Options(options{Title: "Better", Force: true})}
	if err := d.Read(&o); err != nil || o != (options{Title: "Better", Force: true}) {
		t.Fatalf("options: %+v, %v", o, err)
	}
	if err := (Decision{Options: []byte(`{"title":5}`)}).Read(&o); !errors.Is(err, ErrAction) {
		t.Fatalf("options of the wrong shape: %v", err)
	}
	if !(Decision{Lifetime: approvals.Lifetime{Kind: approvals.Always}}).Always() || (Decision{Lifetime: approvals.Lifetime{For: time.Hour}}).Always() {
		t.Fatal("Always")
	}
}
