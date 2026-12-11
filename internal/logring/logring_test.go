package logring

import (
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
)

func TestRingKeepsTheLastLines(t *testing.T) {
	r := New(3)
	fmt.Fprint(r, "one\ntwo\nthr")
	if got := r.Lines(0); !slices.Equal(got, []string{"one", "two"}) {
		t.Fatalf("before the line ends: %q", got)
	}
	fmt.Fprint(r, "ee\nfour\nfive\n")
	if got := r.Lines(0); !slices.Equal(got, []string{"three", "four", "five"}) {
		t.Fatalf("full: %q", got)
	}
	if got := r.Lines(2); !slices.Equal(got, []string{"four", "five"}) {
		t.Fatalf("last 2: %q", got)
	}
	fmt.Fprintln(r, strings.Repeat("x", maxLine+10))
	if got := r.Lines(1)[0]; len(got) != maxLine {
		t.Fatalf("a long line is cut: %d", len(got))
	}
}

func TestRingUnderSlog(t *testing.T) {
	r := New(10)
	log := slog.New(slog.NewTextHandler(r, nil))
	log.Info("sandbox started", "id", "sb1")
	log.Warn("disk low")
	got := r.Lines(0)
	if len(got) != 2 || !strings.Contains(got[0], `msg="sandbox started" id=sb1`) || !strings.Contains(got[1], "level=WARN") {
		t.Fatalf("lines: %q", got)
	}
}
