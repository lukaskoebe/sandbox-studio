package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/lukaskoebe/sandbox-studio/internal/cli"
	"github.com/lukaskoebe/sandbox-studio/internal/paths"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// runRestoreData is `studio restore-data`: without a copy it lists those Studio made of its
// database and repositories, with one it puts that back (store.RestoreData).
func runRestoreData(ctx context.Context, w, stderr io.Writer, addr string, args []string) int {
	fail := func(format string, a ...any) int {
		fmt.Fprintf(stderr, "studio restore-data: "+format+"\n", a...)
		return 1
	}
	if len(args) > 1 || len(args) == 1 && strings.HasPrefix(args[0], "-") {
		fail("usage: studio restore-data [copy]")
		return cli.ExitUsage
	}
	p, err := paths.Default()
	if err != nil {
		return fail("%v", err)
	}
	// The updater's copies lie in a folder per update.
	dirs := []string{p.Backups()}
	updates, _ := filepath.Glob(filepath.Join(updatesDir(p), "*"))
	copies := store.DataCopies(ctx, append(dirs, updates...)...)
	if len(args) == 0 {
		if len(copies) == 0 {
			fmt.Fprintf(w, "Studio made no copies in %s yet.\n", p.Backups())
			return 0
		}
		for _, c := range copies {
			with := "database and repositories"
			if c.Repos == "" {
				with = "database only"
			}
			fmt.Fprintf(w, "%s  %s, schema %d\n  %s\n", c.At.Local().Format("2006-01-02 15:04"), with, c.Schema, c.Path)
		}
		fmt.Fprintln(w, "Quit Studio and run `studio restore-data <copy>` to go back to one.")
		return 0
	}
	from := args[0]
	if filepath.Base(from) == from {
		for _, c := range copies {
			if filepath.Base(c.Path) == from {
				from = c.Path
				break
			}
		}
	}
	if studioRunning(ctx, addr) {
		return fail("Studio is running on %s. Quit it first, then run this again.", addr)
	}
	// Studio may run on another address; holding its lock keeps one from starting meanwhile.
	release, err := store.TryLock(filepath.Join(p.Data, "studio.lock"))
	if errors.Is(err, store.ErrLocked) {
		return fail("Studio is running with its data in %s. Quit it first, then run this again.", p.Data)
	}
	if err != nil {
		return fail("%v", err)
	}
	defer func() { _ = release() }()
	if abs, err := filepath.Abs(from); err == nil {
		from = abs
	}
	c, aside, err := store.RestoreData(ctx, from, p.DB(), p.Repos(), p.Backups())
	if errors.Is(err, os.ErrNotExist) && aside == "" {
		return fail("there is no copy %s; `studio restore-data` lists them", args[0])
	}
	if err != nil {
		return fail("%v", err)
	}
	fmt.Fprintf(w, "Studio's data is as it was on %s.\nWhat was there is kept in %s.\n", c.At.Local().Format("2006-01-02 15:04"), aside)
	if c.Repos == "" {
		fmt.Fprintln(w, "This copy has no repositories, so they stay as they are.")
	}
	fmt.Fprintln(w, "Start Studio again.")
	return 0
}
