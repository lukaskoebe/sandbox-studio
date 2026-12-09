package main

import (
	"slices"
	"testing"
)

// TestNoBrowser: a restarted Studio gets -no-browser once, however often it restarts.
func TestNoBrowser(t *testing.T) {
	for _, c := range []struct{ in, want []string }{
		{nil, []string{"-no-browser"}},
		{[]string{"-addr", "127.0.0.1:7878"}, []string{"-no-browser", "-addr", "127.0.0.1:7878"}},
		{[]string{"-no-browser"}, []string{"-no-browser"}},
		{[]string{"-addr", "127.0.0.1:7878", "--no-browser"}, []string{"-addr", "127.0.0.1:7878", "--no-browser"}},
	} {
		if got := noBrowser(c.in); !slices.Equal(got, c.want) {
			t.Errorf("noBrowser(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	args := []string{"-addr", "127.0.0.1:7878"}
	for range 3 {
		args = noBrowser(args)
	}
	if !slices.Equal(args, []string{"-no-browser", "-addr", "127.0.0.1:7878"}) {
		t.Fatalf("after three restarts: %q", args)
	}
}
