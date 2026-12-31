package configrepo

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/memrepo"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
)

// Browser rules that hold for good are browser/rules.yaml's: rows older than the file go into it
// once, an edit commits, and a rule removed in the file is gone for good.
func TestBrowserRules(t *testing.T) {
	f := newFixture(t)
	f.svc.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	f.move()
	if y, _ := f.main(studiorepo.BrowserRulesFile); y != "" {
		t.Fatalf("a file without a rule:\n%s", y)
	}
	add := func(p store.BrowserPattern) {
		t.Helper()
		p.EnvironmentID, p.TeammateID = f.env, "iris"
		if _, err := f.st.AddBrowserPattern(f.ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	sites := func() []string {
		t.Helper()
		list, err := f.st.BrowserPatterns(f.ctx, f.env, "iris")
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, p := range list {
			out = append(out, p.Verdict+" "+p.Action+" "+p.Origin)
		}
		slices.Sort(out)
		return out
	}
	want := func(when string, w ...string) {
		t.Helper()
		if got := sites(); !slices.Equal(got, w) {
			t.Fatalf("%s: %q, want %q", when, got, w)
		}
	}

	// Rows an older Studio left.
	hour := time.Now().Add(time.Hour)
	add(store.BrowserPattern{Action: "click", Origin: "https://shop.example", Verdict: store.BrowserAllow, Source: store.PatternApproval})
	add(store.BrowserPattern{Action: "*", Origin: "*", Label: "*password*", Verdict: store.BrowserSensitive})
	add(store.BrowserPattern{Action: "fill", Origin: "https://hour.example", Verdict: store.BrowserAllow, ExpiresAt: &hour})
	f.svc.CatchUp(f.ctx)
	y, tip := f.main(studiorepo.BrowserRulesFile)
	if !strings.Contains(y, "site: https://shop.example") || !strings.Contains(y, "answer: sensitive") || strings.Contains(y, "hour.example") ||
		tip.Author.Email != studiorepo.Studio.Email {
		t.Fatalf("after catching up, by %s:\n%s", tip.Author.Email, y)
	}
	f.svc.CatchUp(f.ctx)
	if _, again := f.main(studiorepo.BrowserRulesFile); again.Hash != tip.Hash {
		t.Fatalf("moved again: %q", again.Message)
	}

	// The user's edit commits.
	ctx := memrepo.WithCommitter(f.ctx, memrepo.Committer{By: memrepo.ByUser})
	if err := f.svc.Edit(ctx, f.env, "iris", func(ctx context.Context) error {
		add(store.BrowserPattern{Action: "*", Origin: "https://ads.example", Verdict: store.BrowserDeny})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	y, tip = f.main(studiorepo.BrowserRulesFile)
	if !strings.Contains(y, "site: https://ads.example\n    answer: deny") || tip.Author.Email != studiorepo.User.Email {
		t.Fatalf("after the edit, by %s:\n%s", tip.Author.Email, y)
	}

	// Another edit doesn't touch it; removing a rule in the file removes it, the one for an
	// hour stays, and nothing brings it back.
	f.edit(map[string]string{studiorepo.BrowserRulesFile: string(studiorepo.FormatBrowserRules([]studiorepo.BrowserRule{
		{Site: "https://ads.example", Answer: store.BrowserDeny}, {Site: "https://docs.example", Action: "open", Answer: store.BrowserAllow}}))})
	left := []string{"allow fill https://hour.example", "allow open https://docs.example", "deny * https://ads.example"}
	want("after the file's change", left...)
	f.svc.CatchUp(f.ctx)
	want("after catching up again", left...)

	// Without the file, no rule for good.
	f.edit(map[string]string{studiorepo.BrowserRulesFile: "<deleted>"})
	want("without the file", "allow fill https://hour.example")
	f.svc.CatchUp(f.ctx)
	if y, _ := f.main(studiorepo.BrowserRulesFile); y != "" {
		t.Fatalf("the file came back:\n%s", y)
	}
}

// Before the rows are put back after a write that failed to commit, the rules from before stay
// and the write's own goes.
func TestBrowserRulesPutBack(t *testing.T) {
	f := newFixture(t)
	f.svc.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	f.move()
	ctx := memrepo.WithCommitter(f.ctx, memrepo.Committer{By: memrepo.ByTeammate})
	kept, err := f.st.AddBrowserPattern(f.ctx, store.BrowserPattern{EnvironmentID: f.env, TeammateID: "iris", Action: "click", Origin: "https://shop.example", Verdict: store.BrowserAllow})
	if err != nil {
		t.Fatal(err)
	}
	// The file is gated: a teammate's own write to its rows doesn't stay.
	err = f.svc.Edit(ctx, f.env, "iris", func(ctx context.Context) error {
		_, err := f.st.AddBrowserPattern(ctx, store.BrowserPattern{EnvironmentID: f.env, TeammateID: "iris", Action: "*", Origin: "*", Verdict: store.BrowserAllow})
		return err
	})
	if err != nil && !errors.Is(err, ErrRefused) {
		t.Fatal(err)
	}
	list, err := f.st.BrowserPatterns(f.ctx, f.env, "iris")
	if err != nil || len(list) != 1 || list[0].ID != kept.ID {
		t.Fatalf("after a teammate's write: %+v, %v", list, err)
	}
	if y, _ := f.main(studiorepo.BrowserRulesFile); strings.Contains(y, `"*"`) || !strings.Contains(y, "shop.example") {
		t.Fatalf("the file:\n%s", y)
	}
}
