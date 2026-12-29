package agentcall

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// `studio screen` uses the computer's screen, the one in Studio's Screen tab: it starts graphical
// programs on it, looks at it, clicks and types. The guest agent answers it, without Studio.

var screenHelpLines = [][2]string{
	{"screen run -- <program> [args]", "Start a program with windows on this computer's screen, which the user sees in Studio's Screen tab."},
	{"screen screenshot", "A picture of the screen; click, drag, type, key, scroll and wait act on it (studio screen --help)."},
}

const screenHelp = `studio screen: programs with windows, on this computer's own screen. The user sees it live in
Studio's Screen tab, and may use it at the same time. For web pages use studio browser.

  studio screen run -- <program> [args]     start a program on the screen, and the screen if it is off
  studio screen screenshot [-o file]        take a picture and print its path and size
      [--region left,top,right,bottom]      only that part of the last picture, in full detail
  studio screen click <x> <y>               click; also --right, --middle, --double, --triple, --hold ctrl
  studio screen move <x> <y>                move the pointer there
  studio screen drag <x> <y> <x2> <y2>      drag from the first point to the second
  studio screen type <text>                 type text where the focus is; - reads it from stdin
  studio screen key <keys>                  press a key or keys: Return, Escape, ctrl+s, alt+F4
  studio screen scroll <direction> [n]      up, down, left or right by n notches (3); --at x,y, --hold ctrl
  studio screen wait [seconds]              until the picture changes and holds still (10 seconds at most)
  studio screen start | stop | status       stop also ends the programs on it

x and y are pixels of the last screenshot, from its top left. --shot (or -o file) after any action
waits until the picture holds still and takes a screenshot:
  studio screen click 412 230 --shot

The first start downloads the screen (48 MB, from github.com), which the network rules may hold for
the user. Install programs with sudo apt-get install. A picture may change size when the user opens
the tab: take a new one if clicks miss.

Exit codes: 0 done, 1 failed, 2 a usage mistake.`

// screenStartLimit is how long `studio screen start` waits for the screen, its download included.
const screenStartLimit = 9 * time.Minute

type screenUsage string

func (e screenUsage) Error() string { return string(e) }

func runScreen(ctx context.Context, c Caller, args []string, env CLIEnv) int {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" || args[0] == "help" {
		if len(args) == 0 {
			fmt.Fprintln(env.Stderr, screenHelp)
			return ExitUsage
		}
		fmt.Fprintln(env.Stdout, screenHelp)
		return ExitOK
	}
	err := screenCommand(ctx, c, args[0], args[1:], env)
	var usage screenUsage
	switch {
	case err == nil:
		return ExitOK
	case errors.As(err, &usage):
		fmt.Fprintf(env.Stderr, "studio screen %s: %v (studio screen --help)\n", args[0], err)
		return ExitUsage
	case errors.Is(err, flag.ErrHelp):
		fmt.Fprintln(env.Stdout, screenHelp)
		return ExitOK
	default:
		fmt.Fprintf(env.Stderr, "studio screen %s: %v\n", args[0], err)
		return ExitFailed
	}
}

func screenCommand(ctx context.Context, c Caller, verb string, args []string, env CLIEnv) error {
	fs := flag.NewFlagSet(verb, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	shot := fs.Bool("shot", false, "")
	output := fs.String("o", "", "")
	region := fs.String("region", "", "")
	hold := fs.String("hold", "", "")
	at := fs.String("at", "", "")
	buttons := map[string]*bool{}
	for _, b := range []string{"right", "middle", "double", "triple"} {
		buttons[b] = fs.Bool(b, false, "")
	}
	var rest []string
	if verb == "run" {
		if len(args) > 0 && args[0] == "--" {
			args = args[1:]
		}
		rest = args
	} else {
		var err error
		if rest, err = screenFlags(fs, args); err != nil {
			return err
		}
	}
	call := agentproto.ScreenCall{Action: verb}
	want := 0
	switch verb {
	case "start", "stop", "status", "screenshot", "wait", "run", "scroll":
		want = -1
	case "click", "move":
		want = 2
	case "drag":
		want = 4
	case "type", "key":
		want = 1
	default:
		return screenUsage("no such command")
	}
	if want >= 0 && len(rest) != want {
		return screenUsage(fmt.Sprintf("takes %d argument(s), not %d", want, len(rest)))
	}
	ask := func(call agentproto.ScreenCall) (agentproto.ScreenReply, error) {
		var r agentproto.ScreenReply
		err := c.Call(ctx, agentproto.MethodScreen, call, &r)
		return r, err
	}
	switch verb {
	case "start", "stop", "status":
		if len(rest) > 0 {
			return screenUsage("takes no arguments")
		}
		if verb == "start" {
			if err := startScreen(ctx, ask, env); err != nil {
				return err
			}
		}
		r, err := ask(agentproto.ScreenCall{Action: map[bool]string{true: "stop", false: "status"}[verb == "stop"]})
		if err != nil {
			return err
		}
		fmt.Fprintf(env.Stdout, "The screen is %s.\n", r.State)
		if r.Error != "" {
			fmt.Fprintln(env.Stdout, r.Error)
		}
		return nil
	case "screenshot":
		if len(rest) > 0 {
			return screenUsage("takes no arguments but its flags")
		}
		var part []int
		if *region != "" {
			var err error
			if part, err = screenNumbers(strings.Split(*region, ","), 4); err != nil {
				return err
			}
		}
		return screenShot(ask, part, *output, env)
	case "run":
		if len(rest) == 0 {
			return screenUsage("name a program")
		}
		if err := startScreen(ctx, ask, env); err != nil {
			return err
		}
		call.Args = rest
		if env.Getwd != nil {
			call.Dir, _ = env.Getwd()
		}
	case "wait":
		call.Action, call.Seconds = "wait_for_change", 10
		if len(rest) > 0 {
			s, err := strconv.ParseFloat(rest[0], 64)
			if err != nil || s <= 0 || s > 60 || len(rest) > 1 {
				return screenUsage("wait takes up to 60 seconds")
			}
			call.Seconds = s
		}
	case "click":
		call.Action, call.Text = "left_click", *hold
		for name, on := range buttons {
			if *on {
				call.Action = name + "_click"
			}
		}
	case "move":
		call.Action = "mouse_move"
	case "drag":
		call.Action = "left_click_drag"
	case "type":
		call.Text = rest[0]
		if rest[0] == "-" {
			b, err := io.ReadAll(io.LimitReader(env.Stdin, 64<<10))
			if err != nil {
				return err
			}
			call.Text = string(b)
		}
		if call.Text == "" {
			return screenUsage("no text")
		}
	case "key":
		call.Text = rest[0]
	case "scroll":
		if len(rest) == 0 || len(rest) > 2 {
			return screenUsage("takes a direction and how far")
		}
		call.Direction, call.Amount, call.Text = rest[0], 3, *hold
		if len(rest) == 2 {
			n, err := screenNumbers(rest[1:], 1)
			if err != nil {
				return err
			}
			call.Amount = n[0]
		}
		if *at != "" {
			p, err := screenNumbers(strings.Split(*at, ","), 2)
			if err != nil {
				return err
			}
			call.At = p
		}
	}
	if want == 2 || want == 4 {
		p, err := screenNumbers(rest, want)
		if err != nil {
			return err
		}
		call.At = p[want-2:]
		if want == 4 {
			call.From = p[:2]
		}
	}
	r, err := ask(call)
	if err != nil {
		return err
	}
	switch {
	case verb == "run":
		fmt.Fprintf(env.Stdout, "%s runs on the screen.\n", rest[0])
	case r.Change == "unchanged":
		fmt.Fprintln(env.Stdout, "The picture didn't change.")
	case r.Change == "continuous_change":
		fmt.Fprintln(env.Stdout, "The picture keeps changing.")
	}
	if !*shot && *output == "" {
		return nil
	}
	if verb != "wait" {
		// What an action changes shows within a moment; one that changes nothing doesn't hold it up.
		if _, err := ask(agentproto.ScreenCall{Action: "wait_for_change", Seconds: 1.5}); err != nil {
			return err
		}
	}
	return screenShot(ask, nil, *output, env)
}

// screenFlags parses flags before, between and after the arguments, which it returns. A negative
// number and a lone - are arguments, as is everything after --.
func screenFlags(fs *flag.FlagSet, args []string) ([]string, error) {
	var rest []string
	for len(args) > 0 {
		a := args[0]
		if a == "--" {
			return append(rest, args[1:]...), nil
		}
		if _, err := strconv.Atoi(a); err == nil || a == "-" || !strings.HasPrefix(a, "-") {
			rest, args = append(rest, a), args[1:]
			continue
		}
		if err := fs.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil, err
			}
			return nil, screenUsage(err.Error())
		}
		if left := fs.Args(); len(left) < len(args) {
			args = left
			continue
		}
		return nil, screenUsage("can't read " + a)
	}
	return rest, nil
}

func screenNumbers(args []string, n int) ([]int, error) {
	if len(args) != n {
		return nil, screenUsage(fmt.Sprintf("takes %d numbers, not %d", n, len(args)))
	}
	out := make([]int, n)
	for i, a := range args {
		v, err := strconv.Atoi(strings.TrimSpace(a))
		if err != nil || v < 0 {
			return nil, screenUsage(fmt.Sprintf("%q is not a whole number from 0", a))
		}
		out[i] = v
	}
	return out, nil
}

// startScreen starts the screen unless it is on, and waits for it.
func startScreen(ctx context.Context, ask func(agentproto.ScreenCall) (agentproto.ScreenReply, error), env CLIEnv) error {
	r, err := ask(agentproto.ScreenCall{Action: "start"})
	told := false
	for end := time.Now().Add(screenStartLimit); err == nil; r, err = ask(agentproto.ScreenCall{Action: "status"}) {
		switch r.State {
		case agentproto.ScreenOn:
			return nil
		case agentproto.ScreenFailed:
			return errors.New(r.Error)
		case agentproto.ScreenOff:
			return errors.New("the screen was stopped")
		case agentproto.ScreenInstalling:
			if !told {
				fmt.Fprintln(env.Stderr, "Getting the screen ready; its first start downloads 48 MB from github.com.")
				told = true
			}
		}
		if time.Now().After(end) {
			return errors.New("the screen isn't on yet: look again with studio screen status")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
	return err
}

func screenShot(ask func(agentproto.ScreenCall) (agentproto.ScreenReply, error), region []int, output string, env CLIEnv) error {
	r, err := ask(agentproto.ScreenCall{Action: "screenshot", Region: region})
	if err != nil {
		return err
	}
	if output == "" {
		ext := ".png"
		if r.Type == "image/jpeg" {
			ext = ".jpg"
		}
		output = filepath.Join(env.TempDir, "studio-screen-"+env.Now().Format("20060102-150405.000")+ext)
	}
	if err := env.WriteFile(output, r.Data); err != nil {
		return err
	}
	fmt.Fprintf(env.Stdout, "%s\n%d x %d pixels\n", output, r.Width, r.Height)
	return nil
}
