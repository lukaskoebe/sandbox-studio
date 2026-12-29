package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/cli"
	"github.com/lukaskoebe/sandbox-studio/internal/remoteclient"
	"github.com/lukaskoebe/sandbox-studio/internal/tui"
	"github.com/lukaskoebe/sandbox-studio/internal/version"
)

// The pairings with other computers' Studios, and how to reach them. Tests replace both: the
// store with a fake keychain, the dial with a loopback listener's.
var (
	pairings   = remoteclient.DefaultStore
	remoteDial remoteclient.DialFunc
)

// The commands that may name another computer's Studio with -connect: the TUI, unpair and the
// sandbox commands (help and completion ignore it). The rest work on this computer's Studio
// alone.
func takesConnect(name string) bool {
	return name == "tui" || name == "unpair" || cli.Commands(name)
}

// connectTarget is the Studio -connect names, else $STUDIO_CONNECT for the commands that take
// it: "" is this computer's. An explicit -connect on a command that can't take it is an error,
// so that `studio -connect studio-host quit` never stops this computer's Studio.
func connectTarget(flagValue string, explicit bool, command string, getenv func(string) string) (string, error) {
	if !explicit {
		if takesConnect(command) {
			return strings.TrimSpace(getenv("STUDIO_CONNECT")), nil
		}
		return "", nil
	}
	switch {
	case command == "":
		return "", fmt.Errorf("-connect needs a command: studio -connect %s tui, or studio -connect %s ls", flagValue, flagValue)
	case command == "pair":
		return "", errors.New("give the Studio to pair with after the command: studio pair https://studio-host.lan:7881")
	case !takesConnect(command) && command != "version":
		return "", fmt.Errorf("studio %s works on this computer's Studio only; -connect is for tui and the sandbox commands. Do it on the computer running that Studio", command)
	}
	return strings.TrimSpace(flagValue), nil
}

// connectOther opens a session with the Studio on another computer that target names: one this
// computer paired with, else one its own Studio, at addr, connects to over SSH (Settings → Other
// Studios).
func connectOther(ctx context.Context, addr, target string) (*tui.Client, error) {
	if s, err := pairings(); err == nil {
		origin, err := s.Resolve(target)
		list, listErr := s.List()
		paired := err == nil && slices.ContainsFunc(list, func(e remoteclient.Entry) bool { return e.Origin == origin })
		// A name of two pairings, and an index that can't be read, are for the user to know. One that
		// is no address, as with a space in it, may be what this computer's Studio calls another.
		if paired || listErr != nil || errors.Is(err, remoteclient.ErrAmbiguous) || strings.Contains(target, "://") {
			return connectRemote(ctx, target)
		}
	}
	control, err := controlCredential(ctx)
	if err != nil {
		return nil, err
	}
	c, err := tui.ConnectThrough(ctx, addr, control, target)
	if errors.Is(err, tui.ErrNotRunning) || errors.Is(err, tui.ErrNoStudio) {
		return nil, fmt.Errorf("%q is neither paired with this computer (studio pair <address>) nor connected to its Studio: %w", target, err)
	}
	return c, err
}

// connectRemote opens a session with another computer's Studio this one paired with, as its
// paired device: over TLS that trusts the CA pinned at pairing alone, with the device cookie
// from the keychain. A cookie Studio replaces is kept; one it clears drops the pairing's cookie.
func connectRemote(ctx context.Context, target string) (*tui.Client, error) {
	s, err := pairings()
	if err != nil {
		return nil, err
	}
	origin, err := s.Resolve(target)
	if err != nil {
		return nil, err
	}
	saved, err := loadPairing(ctx, s, origin)
	if errors.Is(err, remoteclient.ErrNotPaired) {
		return nil, fmt.Errorf("%w. Pair it first: studio pair %s", err, origin)
	}
	if err != nil {
		return nil, err
	}
	transport, err := remoteclient.Transport(origin, saved.CA, remoteDial)
	if err != nil {
		return nil, err
	}
	client, err := tui.ConnectRemote(ctx, tui.Remote{
		URL: origin, Cookie: saved.Cookie, Transport: transport,
		UserAgent: remoteclient.UserAgent(version.Version),
		Rotated: func(cookie string) {
			if err := s.SetCookie(origin, cookie); err != nil {
				fmt.Fprintf(os.Stderr, "studio: keep the pairing's new cookie: %v\n", err)
			}
		},
	})
	if errors.Is(err, tui.ErrUnpaired) {
		_ = s.SetCookie(origin, "")
		return nil, fmt.Errorf("%w. Pair this computer again: studio pair %s", err, origin)
	}
	return client, err
}

// loadPairing reads a pairing from the keychain, but no longer than ctx allows: the keychain
// may ask the user to unlock it, and completion waits a second and a half at most.
func loadPairing(ctx context.Context, s *remoteclient.Store, origin string) (remoteclient.Saved, error) {
	type result struct {
		saved remoteclient.Saved
		err   error
	}
	done := make(chan result, 1)
	go func() {
		saved, err := s.Load(origin)
		done <- result{saved, err}
	}()
	select {
	case r := <-done:
		return r.saved, r.err
	case <-ctx.Done():
		return remoteclient.Saved{}, ctx.Err()
	}
}

// runPair is `studio pair [-name <name>] <address>`: it pairs this computer with another
// computer's Studio, after which -connect reaches it. Without an address it lists the pairings.
func runPair(ctx context.Context, in io.Reader, out, errOut io.Writer, args []string) int {
	fs := flag.NewFlagSet("studio pair", flag.ContinueOnError)
	fs.SetOutput(errOut)
	name := fs.String("name", "", "this computer's name on the host (default \"Terminal on <its name>\")")
	address, err := oneArg(fs, args)
	if errors.Is(err, flag.ErrHelp) {
		return cli.ExitOK
	}
	if err != nil {
		fmt.Fprintf(errOut, "studio pair: %v\n", err)
		return cli.ExitUsage
	}
	s, err := pairings()
	if err != nil {
		fmt.Fprintf(errOut, "studio pair: %v\n", err)
		return cli.ExitFailed
	}
	if address == "" {
		return listPairings(out, errOut, s)
	}
	origin, err := remoteclient.Origin(address)
	if err != nil {
		fmt.Fprintf(errOut, "studio pair: %v\n", err)
		return cli.ExitUsage
	}
	p, err := remoteclient.Pair(ctx, remoteclient.PairOptions{
		Origin: origin, Name: strings.TrimSpace(*name), UserAgent: remoteclient.UserAgent(version.Version),
		In: in, Out: out, Dial: remoteDial,
	})
	if err != nil {
		if ctx.Err() != nil {
			fmt.Fprintln(errOut, "\nstudio pair: stopped; not paired")
			return cli.ExitInterrupted
		}
		fmt.Fprintf(errOut, "studio pair: %v\n", err)
		return cli.ExitFailed
	}
	if err := s.Save(p, time.Now()); err != nil {
		fmt.Fprintf(errOut, "studio pair: paired, but %v\n", err)
		return cli.ExitFailed
	}
	short := shortName(origin)
	fmt.Fprintf(out, "\nPaired as %q. Now:\n\n    studio -connect %s tui\n    studio -connect %s ls\n\n", p.Name, short, short)
	fmt.Fprintln(out, "or set STUDIO_CONNECT="+short+". A terminal follows, chats, approves and starts and stops computers;")
	fmt.Fprintln(out, "deleting, restoring, settings and secrets stay on the computer running Studio.")
	return cli.ExitOK
}

// runUnpair is `studio unpair <address or name>`: it ends the pairing at the remote Studio, as
// signing out does there, and forgets it here.
func runUnpair(ctx context.Context, out, errOut io.Writer, target string, args []string) int {
	fs := flag.NewFlagSet("studio unpair", flag.ContinueOnError)
	fs.SetOutput(errOut)
	arg, err := oneArg(fs, args)
	if errors.Is(err, flag.ErrHelp) {
		return cli.ExitOK
	}
	if err != nil {
		fmt.Fprintf(errOut, "studio unpair: %v\n", err)
		return cli.ExitUsage
	}
	if arg != "" {
		target = arg
	}
	if target == "" {
		fmt.Fprintln(errOut, "studio unpair: give the Studio to unpair from, as `studio pair` lists them")
		return cli.ExitUsage
	}
	s, err := pairings()
	if err != nil {
		fmt.Fprintf(errOut, "studio unpair: %v\n", err)
		return cli.ExitFailed
	}
	origin, err := s.Resolve(target)
	if err != nil {
		fmt.Fprintf(errOut, "studio unpair: %v\n", err)
		return cli.ExitUsage
	}
	list, err := s.List()
	if err != nil {
		fmt.Fprintf(errOut, "studio unpair: %v\n", err)
		return cli.ExitFailed
	}
	i := slices.IndexFunc(list, func(e remoteclient.Entry) bool { return e.Origin == origin })
	if _, err := s.Load(origin); errors.Is(err, remoteclient.ErrNotPaired) && i < 0 {
		fmt.Fprintf(errOut, "studio unpair: this computer isn't paired with %s\n", origin)
		return cli.ExitFailed
	}
	ended := false
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if client, err := connectRemote(ctx, origin); err == nil {
		ended = client.SignOut(ctx) == nil
		client.Close(ctx)
	} else if errors.Is(err, tui.ErrUnpaired) || errors.Is(err, remoteclient.ErrNotPaired) {
		ended = true // Studio ended it already
	}
	if err := s.Forget(origin); err != nil {
		fmt.Fprintf(errOut, "studio unpair: %v\n", err)
		return cli.ExitFailed
	}
	if !ended {
		name := "this computer"
		if i >= 0 && list[i].Name != "" {
			name = fmt.Sprintf("%q", list[i].Name)
		}
		fmt.Fprintf(out, "Forgot %s here, but it didn't answer: remove %s under Settings → Remote access on the computer running Studio.\n", origin, name)
		return cli.ExitOK
	}
	fmt.Fprintf(out, "Unpaired from %s.\n", origin)
	return cli.ExitOK
}

// listPairings prints the Studios this computer paired with.
func listPairings(out, errOut io.Writer, s *remoteclient.Store) int {
	list, err := s.List()
	if err != nil {
		fmt.Fprintf(errOut, "studio pair: %v\n", err)
		return cli.ExitFailed
	}
	if len(list) == 0 {
		fmt.Fprintln(out, "This computer isn't paired with another Studio. Pair with one: studio pair https://<its name>:7881")
		return cli.ExitOK
	}
	for _, e := range list {
		fmt.Fprintf(out, "%s\t%s\tas %q, paired %s\n", shortName(e.Origin), e.Origin, e.Name, e.PairedAt.Local().Format("2006-01-02"))
	}
	return cli.ExitOK
}

// shortName is what -connect takes for a pairing: its host name's first label.
func shortName(origin string) string {
	host := strings.TrimPrefix(origin, "https://")
	if i := strings.LastIndex(host, ":"); i >= 0 {
		host = host[:i]
	}
	label, _, _ := strings.Cut(host, ".")
	if label == "" || strings.Trim(label, "0123456789") == "" { // an IP address: the whole origin
		return origin
	}
	return label
}

// oneArg parses fs's flags before and after at most one argument, and returns the argument.
func oneArg(fs *flag.FlagSet, args []string) (string, error) {
	if err := fs.Parse(args); err != nil {
		return "", err
	}
	if fs.NArg() == 0 {
		return "", nil
	}
	arg := fs.Arg(0)
	if err := fs.Parse(fs.Args()[1:]); err != nil {
		return "", err
	}
	if fs.NArg() > 0 {
		return "", fmt.Errorf("one Studio at a time: %q is one too many", fs.Arg(0))
	}
	return arg, nil
}
