package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/lukaskoebe/sandbox-studio/internal/gitreview"
	"github.com/lukaskoebe/sandbox-studio/internal/paths"
)

// runGitCredential is git's credential helper for the user's clone of an environment's
// repository: `studio git-credential [<repositories folder>] get`, as the clone command from
// Settings → Environment sets it up. It reads the clone's password from Studio's data folder
// on this computer, and asks no Studio over the network.
func runGitCredential(args []string) int {
	if len(args) == 0 || len(args) > 2 {
		fmt.Fprintln(os.Stderr, "usage: studio git-credential [<repositories folder>] get|store|erase (git runs it as a credential helper)")
		return 2
	}
	op := args[len(args)-1]
	var dir string
	if len(args) == 2 {
		dir = args[0]
	} else {
		p, err := paths.Default()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		dir = filepath.Join(p.Data, "studio-repos")
	}
	if err := gitreview.GitCredential(filepath.FromSlash(dir), op, os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}
