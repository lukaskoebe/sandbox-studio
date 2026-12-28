package agentcall

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// `studio preview name` (docs/agent-cli.md#preview-names) names a port for the user, who sees
// the name where they open previews. It writes a file the guest agent reads, tells Studio
// nothing, and opens nothing.

var previewHelpLine = [2]string{"preview name <port> <name>", "Name what runs on a port, such as \"Shop\" or \"API docs\": the user sees it when they open the preview. --clear takes the name away."}

const previewHelp = `studio preview: names for the ports of this computer.

  studio preview name <port> <name>    say what runs on the port, in a few words: "Shop", "API docs"
  studio preview name <port> --clear   take the name away

The user sees the name beside the port when they open a preview. Naming a port opens nothing and
tells nobody. A server started with studio job start --name N --port P has the job's name until
you give it another. Name a port again when something else runs on it.

Exit codes: 0 done, 1 failed, 2 a usage mistake.`

func runPreview(args []string, env CLIEnv) int {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" || args[0] == "help" {
		if len(args) == 0 {
			fmt.Fprintln(env.Stderr, previewHelp)
			return ExitUsage
		}
		fmt.Fprintln(env.Stdout, previewHelp)
		return ExitOK
	}
	usage := func() int {
		fmt.Fprintln(env.Stderr, "usage: studio preview name <port> <name>, or --clear in place of the name")
		return ExitUsage
	}
	if args[0] != "name" || len(args) < 3 {
		return usage()
	}
	port, err := strconv.Atoi(strings.TrimPrefix(args[1], ":"))
	if err != nil || port < 1 || port > 65535 {
		return usage()
	}
	name := agentproto.CleanPortName(strings.Join(args[2:], " "))
	if args[2] == "--clear" && len(args) == 3 {
		name = ""
	} else if name == "" || strings.HasPrefix(args[2], "-") {
		return usage()
	}
	err = changePortNames(env.Home, func(n *agentproto.PortNames) {
		if name == "" {
			delete(n.Names, port)
			delete(n.Jobs, port)
			return
		}
		n.Names[port] = name
	})
	if err != nil {
		fmt.Fprintf(env.Stderr, "studio preview name: %v\n", err)
		return ExitFailed
	}
	if name == "" {
		fmt.Fprintf(env.Stdout, "Port %d has no name now.\n", port)
	} else {
		fmt.Fprintf(env.Stdout, "Port %d is named %q. The user sees it when they open the preview.\n", port, name)
	}
	return ExitOK
}

// changePortNames changes the names in the home's file. Two changes at the same moment may lose
// one of them, which a name can stand.
func changePortNames(home string, change func(*agentproto.PortNames)) error {
	if home == "" {
		return errors.New("no home directory")
	}
	path := filepath.Join(home, filepath.FromSlash(agentproto.PortNamesFile))
	var n agentproto.PortNames
	b, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if json.Unmarshal(b, &n) != nil {
		n = agentproto.PortNames{} // broken: it starts over
	}
	if n.Names == nil {
		n.Names = map[int]string{}
	}
	if n.Jobs == nil {
		n.Jobs = map[int]string{}
	}
	change(&n)
	if b, err = json.Marshal(n); err != nil {
		return err
	}
	if len(b) > agentproto.MaxPortNamesFile {
		return errors.New("too many ports have a name: --clear some")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "ports-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(b)
	if err = errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
