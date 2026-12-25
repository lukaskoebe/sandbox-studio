package store

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestTerminalPictures(t *testing.T) {
	st, env, _ := openTeammateStore(t)
	ctx := context.Background()
	sb, err := st.CreateSandbox(ctx, Sandbox{EnvironmentID: env.ID, Name: "shop"})
	if err != nil {
		t.Fatal(err)
	}
	start := time.UnixMilli(1_800_000_000_000)
	n := 0
	add := func(terminal string, list ...TerminalPicture) {
		t.Helper()
		n++
		if err := st.AddTerminalPictures(ctx, sb.ID, terminal, list, start.Add(time.Duration(n)*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	see := func(terminal string, since time.Time, want ...string) {
		t.Helper()
		list, err := st.TerminalPictures(ctx, sb.ID, terminal, since)
		if err != nil {
			t.Fatal(err)
		}
		got := []string{}
		for _, p := range list {
			got = append(got, fmt.Sprintf("%s %s %d", p.Path, p.How, p.N))
		}
		if strings.Join(got, ", ") != strings.Join(want, ", ") {
			t.Fatalf("%q\nwant %q", got, want)
		}
	}
	pasted := func(path string, n int) TerminalPicture { return TerminalPicture{Path: path, How: "pasted", N: n} }

	// Two pasted, then the prompt they are in numbers them, whatever Claude Code calls its copies.
	add("main", pasted("/tmp/a.png", 0))
	add("main", pasted("/tmp/b.png", 0))
	add("main", pasted("/home/x/1.png", 1), pasted("/home/x/2.png", 2))
	see("main", time.Time{}, "/tmp/b.png pasted 2", "/tmp/a.png pasted 1")
	// One Studio didn't paste has only Claude Code's copy, or nothing to show.
	add("main", pasted("/home/x/3.png", 3), pasted("", 4))
	see("main", time.Time{}, "/home/x/3.png pasted 3", "/tmp/b.png pasted 2", "/tmp/a.png pasted 1")
	// A prompt that mentions an earlier one beside a new one numbers only the new one.
	add("3", pasted("/tmp/c.png", 0))
	add("3", pasted("", 1))
	add("3", pasted("/tmp/d.png", 0))
	add("3", pasted("/home/x/1.png", 1), pasted("/home/x/2.png", 2))
	see("3", time.Time{}, "/tmp/d.png pasted 2", "/tmp/c.png pasted 1")
	n = 4
	// Read again it comes first, and stays the user's.
	add("main", TerminalPicture{Path: "/tmp/a.png", How: "read"})
	see("main", start.Add(5*time.Minute), "/tmp/a.png pasted 1")

	// A picture read, then made anew.
	add("2", TerminalPicture{Path: "/w/s.png", How: "read"})
	add("2", TerminalPicture{Path: "/w/s.png", How: "made"})
	see("2", time.Time{}, "/w/s.png made 0")
	for i := range maxTerminalPictures + 5 {
		add("2", TerminalPicture{Path: fmt.Sprintf("/w/%d.png", i), How: "made"})
	}
	list, err := st.TerminalPictures(ctx, sb.ID, "2", time.Time{})
	if err != nil || len(list) != maxTerminalPictures || list[0].Path != fmt.Sprintf("/w/%d.png", maxTerminalPictures+4) {
		t.Fatal(len(list), err)
	}
}
