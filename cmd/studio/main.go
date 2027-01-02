// Command studio is the Sandbox Studio host binary: API, gateway and embedded UI.
//
//	studio            run the server
//	studio openapi    print the API description (used to generate the web client types)
//	studio login-url  print a fresh one-time browser login link
//	studio tui        open the terminal UI of the running Studio
//	studio quit       stop the running Studio
//	studio restart    stop the running Studio and start this binary in its place
//	studio doctor     check that this host can run Studio
//	studio version    print the version and the default base image
//	studio autostart enable|disable|status
//	                  start Studio at login (a user-scope entry; off by default)
//	studio ssh enable|disable|status
//	                  reach sandboxes as <name>.studio from any SSH client (off by default)
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	goruntime "runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/lukaskoebe/sandbox-studio/internal/agentbin"
	"github.com/lukaskoebe/sandbox-studio/internal/agentchan"
	"github.com/lukaskoebe/sandbox-studio/internal/agentmem"
	"github.com/lukaskoebe/sandbox-studio/internal/allowance"
	"github.com/lukaskoebe/sandbox-studio/internal/api"
	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/apps"
	"github.com/lukaskoebe/sandbox-studio/internal/autostart"
	"github.com/lukaskoebe/sandbox-studio/internal/browser"
	"github.com/lukaskoebe/sandbox-studio/internal/budget"
	"github.com/lukaskoebe/sandbox-studio/internal/ca"
	"github.com/lukaskoebe/sandbox-studio/internal/caddyrule"
	"github.com/lukaskoebe/sandbox-studio/internal/chat"
	"github.com/lukaskoebe/sandbox-studio/internal/claudesub"
	"github.com/lukaskoebe/sandbox-studio/internal/cli"
	"github.com/lukaskoebe/sandbox-studio/internal/configrepo"
	"github.com/lukaskoebe/sandbox-studio/internal/connected"
	"github.com/lukaskoebe/sandbox-studio/internal/credentials"
	"github.com/lukaskoebe/sandbox-studio/internal/decisions"
	"github.com/lukaskoebe/sandbox-studio/internal/diagnostics"
	"github.com/lukaskoebe/sandbox-studio/internal/dnsproxy"
	"github.com/lukaskoebe/sandbox-studio/internal/doctor"
	"github.com/lukaskoebe/sandbox-studio/internal/envrepo"
	"github.com/lukaskoebe/sandbox-studio/internal/events"
	"github.com/lukaskoebe/sandbox-studio/internal/fallback"
	"github.com/lukaskoebe/sandbox-studio/internal/gateway"
	"github.com/lukaskoebe/sandbox-studio/internal/gitdefault"
	"github.com/lukaskoebe/sandbox-studio/internal/gitreview"
	"github.com/lukaskoebe/sandbox-studio/internal/harnessupdates"
	"github.com/lukaskoebe/sandbox-studio/internal/heartbeat"
	"github.com/lukaskoebe/sandbox-studio/internal/hostdisk"
	"github.com/lukaskoebe/sandbox-studio/internal/hostsleep"
	"github.com/lukaskoebe/sandbox-studio/internal/imagecache"
	"github.com/lukaskoebe/sandbox-studio/internal/inner"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/jobs"
	"github.com/lukaskoebe/sandbox-studio/internal/lead"
	"github.com/lukaskoebe/sandbox-studio/internal/login"
	"github.com/lukaskoebe/sandbox-studio/internal/logring"
	"github.com/lukaskoebe/sandbox-studio/internal/mcp"
	"github.com/lukaskoebe/sandbox-studio/internal/memory"
	"github.com/lukaskoebe/sandbox-studio/internal/memrepo"
	"github.com/lukaskoebe/sandbox-studio/internal/msbdb"
	"github.com/lukaskoebe/sandbox-studio/internal/netreview"
	"github.com/lukaskoebe/sandbox-studio/internal/nextstep"
	"github.com/lukaskoebe/sandbox-studio/internal/notify"
	"github.com/lukaskoebe/sandbox-studio/internal/oomkill"
	"github.com/lukaskoebe/sandbox-studio/internal/paths"
	"github.com/lukaskoebe/sandbox-studio/internal/peers"
	"github.com/lukaskoebe/sandbox-studio/internal/policy"
	"github.com/lukaskoebe/sandbox-studio/internal/preview"
	"github.com/lukaskoebe/sandbox-studio/internal/reminders"
	"github.com/lukaskoebe/sandbox-studio/internal/reports"
	"github.com/lukaskoebe/sandbox-studio/internal/retry"
	"github.com/lukaskoebe/sandbox-studio/internal/runtime"
	"github.com/lukaskoebe/sandbox-studio/internal/sandboxes"
	"github.com/lukaskoebe/sandbox-studio/internal/sandboxinfo"
	"github.com/lukaskoebe/sandbox-studio/internal/secretcheck"
	"github.com/lukaskoebe/sandbox-studio/internal/souls"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/suggest"
	"github.com/lukaskoebe/sandbox-studio/internal/tasks"
	"github.com/lukaskoebe/sandbox-studio/internal/teammates"
	"github.com/lukaskoebe/sandbox-studio/internal/templatebuild"
	"github.com/lukaskoebe/sandbox-studio/internal/templateregistry"
	"github.com/lukaskoebe/sandbox-studio/internal/updates"
	"github.com/lukaskoebe/sandbox-studio/internal/version"
	"github.com/lukaskoebe/sandbox-studio/internal/webauth"
	"github.com/lukaskoebe/sandbox-studio/internal/webui"
	"golang.org/x/term"
)

// serverCommands are the commands main runs itself, for the help.
var serverCommands = []cli.ServerCommand{
	{Name: "tui", Summary: "Open the terminal UI of the running Studio.",
		Detail: "It signs in as the local owner, like the web UI's login link. q quits. With -connect before\nthe command, it opens another computer's Studio this one paired with: studio -connect studio-host tui."},
	{Name: "pair", Args: "[-name <name>] [<address>]", Summary: "Pair this computer with another computer's Studio, for -connect.",
		Detail: "Give the address Settings → Remote access shows on that computer, such as\nhttps://studio-host.lan:7881. It shows the six words of that Studio's certificate to compare\nwith the ones Settings shows, asks for the code Add a device shows there, and waits for Allow.\nThe pairing is kept in the OS keychain. Then `studio -connect studio-host tui` and the computer\ncommands reach that Studio. A paired terminal follows, chats, approves and starts and stops\ncomputers; what needs a passkey or the host stays on that computer. Without an address it\nlists the pairings."},
	{Name: "unpair", Args: "<address or name>", Summary: "End this computer's pairing with another computer's Studio.",
		Detail: "It signs out at that Studio, which removes this computer from its devices, and forgets the\npairing here. When that Studio doesn't answer, remove the device under Settings → Remote access there."},
	{Name: "quit", Summary: "Stop the running Studio, as Ctrl-C in its window does.",
		Detail: "It waits until Studio has shut down. Computers keep running, and their agents reconnect\nwhen Studio starts again."},
	{Name: "restart", Summary: "Stop the running Studio and start this binary in its place.",
		Detail: "It does nothing when Studio isn't running. Studio starts again as a service when it starts at\nlogin, and in the background otherwise, logging to logs/studio.log in its data directory.\nComputers keep running; chats in the middle of a turn stop. It refuses a database from a\nnewer Studio than this binary, which couldn't open it. The installer runs it, so that a new version takes over at once."},
	{Name: "uninstall", Args: "[-keep-data] [-keep-microsandbox] [-yes]", Summary: "Remove Sandbox Studio from this computer, with its data and computers.",
		Detail: "It lists what goes, and asks you to type uninstall. It stops Studio and removes its programs,\nthe start at login entry, the SSH Include line, the data directory and Studio's VMs, and\nmicrosandbox too unless it has sandboxes that aren't Studio's. -keep-data keeps the data, the\ncomputers, stopped, and microsandbox, so that installing Studio again brings them back.\n-keep-microsandbox keeps microsandbox and its images."},
	{Name: "doctor", Summary: "Check that this machine can run Studio, and say how to fix what can't.",
		Detail: "It checks the microsandbox runtime, KVM or the hypervisor, the base image, the data\ndirectory, free disk space and the -addr ports. It exits 1 if a check fails."},
	{Name: "diagnostics", Args: "[-o <file>]", Summary: "Save an archive of Studio's diagnostics to attach to a bug report.",
		Detail: "It holds the versions, the host checks, every computer with its status, the database's schema\nversion, and the end of Studio's logs and crash files, with names, hosts, paths, addresses\nand secrets replaced; README.txt in it says what was left out. It asks the Studio running on\n-addr, or reads the data directory when none runs. Look through it before you share it."},
	{Name: "autostart", Args: "enable|disable|status", Summary: "Start Studio when you log in, or stop doing so.",
		Detail: "status is the default. It writes a systemd user unit on Linux, a LaunchAgent on macOS\nand a Run key value on Windows, which take effect at the next login."},
	{Name: "ssh", Args: "enable|disable|status", Summary: "Reach the computers from any SSH client, as <name>.studio.",
		Detail: "status is the default. enable adds an Include line for Studio's SSH config, which names a\nhost per computer, at the top of ~/.ssh/config; disable removes it. Then `ssh my-app.studio`,\nscp, sftp, VS Code Remote-SSH, JetBrains Gateway and Zed reach computer my-app, and Studio\nstarts or resumes it first. Settings → General has the same switch."},
	{Name: "ssh-proxy", Args: "<computer>.studio", Summary: "Serve one SSH connection to a computer over stdin and stdout.",
		Detail: "It is the ProxyCommand of Studio's SSH config, which `studio ssh enable` includes; you don't\nrun it yourself. It asks the running Studio for the computer, by name or ID, and starts or\nresumes it if it doesn't run."},
	{Name: "restore-msb-db", Args: "[-replace] [file]", Summary: "Rebuild microsandbox's database from one a repair moved aside.",
		Detail: "When Studio finds microsandbox's database damaged, it moves it aside to\nmsb.db.broken-<time> and rebuilds it from the rows it can read. If it could read none,\nmicrosandbox starts empty and Studio's computers can't start. This rebuilds the database from\nfile, by default the newest one moved aside, and keeps the one in place aside in turn.\nQuit Studio first. It refuses while the database in place knows computers, unless -replace."},
	{Name: "restore-data", Args: "[copy]", Summary: "Put Studio's data back as one of its own copies has it.",
		Detail: "Studio copies its database and its git repositories before an update changes the database,\nbefore an update in the app, and before it first moves teammates into git. Without a copy it lists\nthem, newest first. With one, by its name in the list or its path, it puts both back and keeps\nwhat was there aside, in a folder it names. Quit Studio first. Computers and their disks aren't touched."},
	{Name: "app", Summary: "Open Studio in its app window, or in the browser without the app.",
		Detail: "It starts studio-app from next to studio, which starts Studio if it isn't running. Without\nthe app, or when it can't start, such as without WebKitGTK on Linux, Studio opens in the\nbrowser instead. The app's log is logs/studio-app.log in the data directory."},
	{Name: "login-url", Summary: "Print a one-time login link for the running Studio."},
	{Name: "version", Summary: "Print Studio's version and its base image."},
	{Name: "openapi", Summary: "Print the OpenAPI document of Studio's HTTP API."},
}

func main() {
	// A watch's --select and --until run in a process of this binary, before anything else
	// (internal/mcp/watchjqchild.go).
	if len(os.Args) > 1 && os.Args[1] == mcp.JQChildCommand {
		os.Exit(mcp.RunJQChild(os.Stdin, os.Stdout))
	}
	// The embedding model runs in a process of this binary too (internal/memory/embedchild.go).
	if len(os.Args) > 1 && os.Args[1] == memory.EmbedChildCommand {
		os.Exit(memory.RunEmbedChild(os.Stdin, os.Stdout, os.Args[2:]))
	}
	addr := flag.String("addr", "127.0.0.1:7878", "listen address (loopback only)")
	image := flag.String("image", defaultImage(), "base image for new computers")
	noBrowser := flag.Bool("no-browser", false, "don't open the login link in the browser on start")
	remoteMode := flag.String("remote", "on", "remote access: on follows Settings → Remote access; off keeps it closed for this run")
	connectTo := flag.String("connect", "", "for tui and the computer commands: another computer's Studio, by the name it has in Settings → Other Studios, or one this computer paired with (studio pair), by address or name (default $STUDIO_CONNECT)")
	flag.Usage = func() { cli.Help(flag.CommandLine.Output(), "", serverCommands, flag.CommandLine) }
	if len(os.Args) > 1 && cli.IsHelp(os.Args[1]) {
		cli.Help(os.Stdout, "", serverCommands, flag.CommandLine)
		return
	}
	flag.Parse()
	connectSet := false
	flag.Visit(func(f *flag.Flag) { connectSet = connectSet || f.Name == "connect" })
	remoteTarget, err := connectTarget(*connectTo, connectSet, flag.Arg(0), os.Getenv)
	if err != nil {
		fmt.Fprintf(os.Stderr, "studio: %v\n", err)
		os.Exit(cli.ExitUsage)
	}

	// "studio help …" and "studio <command> -h" print the help instead of running anything.
	if name := flag.Arg(0); name == "help" || (name != "" && slices.ContainsFunc(flag.Args()[1:], cli.IsHelp)) {
		topic := name
		if name == "help" {
			topic = flag.Arg(1)
		}
		if !cli.Help(os.Stdout, topic, serverCommands, flag.CommandLine) {
			fmt.Fprintf(os.Stderr, "studio: unknown command %q. Run `studio help` for the commands.\n", topic)
			os.Exit(cli.ExitUsage)
		}
		return
	}

	if flag.Arg(0) == "openapi" {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(api.OpenAPI()); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	switch flag.Arg(0) {
	case "version":
		fmt.Printf("studio %s\nbase image: %s\n", version.Version, *image)
		return
	case "doctor":
		os.Exit(runDoctor(os.Stdout, *addr, *image))
	case "diagnostics":
		os.Exit(runDiagnostics(context.Background(), os.Stdout, *addr, *image, flag.Args()[1:]))
	case "quit":
		os.Exit(runQuit(context.Background(), os.Stdout, *addr))
	case "restart":
		os.Exit(runRestart(context.Background(), os.Stdout, *addr))
	case "uninstall":
		interactive := term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd()))
		os.Exit(runUninstall(context.Background(), os.Stdin, os.Stdout, *addr, interactive, flag.Args()[1:]))
	case "app":
		os.Exit(runApp(context.Background(), os.Stdout, *addr))
	case "autostart":
		os.Exit(runAutostart(os.Stdout, flag.Args()[1:]))
	case "ssh":
		os.Exit(runSSH(os.Stdout, *addr, flag.Args()[1:]))
	case "ssh-proxy":
		os.Exit(runSSHProxy(context.Background(), *addr, flag.Args()[1:]))
	case "restore-msb-db":
		os.Exit(runRestoreMSBDB(os.Stdout, *addr, flag.Args()[1:]))
	case "restore-data":
		os.Exit(runRestoreData(context.Background(), os.Stdout, os.Stderr, *addr, flag.Args()[1:]))
	case "msb-sandbox-id": // for Repair, which can't read msb's database in Studio's process
		os.Exit(runMSBSandboxID(flag.Args()[1:]))
	case "msb-backup": // for the backups of msb's database, which Studio's process can't read either
		os.Exit(runMSBBackup(flag.Args()[1:]))
	case "git-credential": // the credential helper of the user's clone of an environment's repository
		os.Exit(runGitCredential(flag.Args()[1:]))
	case "pair":
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		status := runPair(ctx, os.Stdin, os.Stdout, os.Stderr, flag.Args()[1:])
		stop()
		os.Exit(status)
	case "unpair":
		os.Exit(runUnpair(context.Background(), os.Stdout, os.Stderr, remoteTarget, flag.Args()[1:]))
	}
	if flag.Arg(0) == "login-url" {
		link, err := requestLoginURL(context.Background(), *addr)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println(link)
		return
	}
	if cli.Commands(flag.Arg(0)) {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		opts := cli.DefaultOptions(*addr, remoteTarget, connectCLI)
		opts.Server, opts.Flags = serverCommands, flag.CommandLine
		status := cli.Run(ctx, opts, flag.Args())
		stop()
		os.Exit(status)
	}
	if flag.Arg(0) == "tui" {
		if extra := flag.Args()[1:]; len(extra) > 0 {
			fmt.Fprintf(os.Stderr, "studio tui takes no arguments, and studio's flags go before the command, as in `studio -connect studio-host tui` (got %q)\n", strings.Join(extra, " "))
			os.Exit(cli.ExitUsage)
		}
		if err := runTUI(context.Background(), *addr, remoteTarget); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	// A double-clicked studio.exe hands off to the app or the tray, which need no console.
	if len(os.Args) == 1 && handOffConsole(*addr) {
		return
	}
	prepareConsole()
	log, logPath := serverLogger()
	// Studio opens itself when it runs in a terminal, as when studio.exe is double-clicked
	// without the app or the tray beside it; not under a service manager or in tests.
	open := !*noBrowser && term.IsTerminal(int(os.Stderr.Fd()))
	if *remoteMode != "on" && *remoteMode != "off" {
		fmt.Fprintf(os.Stderr, "studio: -remote must be on or off, not %q\n", *remoteMode)
		os.Exit(cli.ExitUsage)
	}
	err = run(*addr, *image, open, *remoteMode == "off", logPath, log)
	var restart *updateRestart
	if errors.As(err, &restart) {
		os.Exit(restartForUpdate(restart.resume, log))
	}
	if errors.Is(err, errRestart) {
		os.Exit(startAgain(log))
	}
	if err != nil {
		log.Error("studio stopped", "err", err)
		os.Exit(1)
	}
}

// serverLogger logs to stderr, except on Windows, where the console is a window of its own:
// there the log goes to a file in the data directory and the console gets only warnings and
// errors. It returns the file's path, if any.
func serverLogger() (*slog.Logger, string) {
	stderr := withRing(slog.New(slog.NewTextHandler(os.Stderr, nil)))
	if goruntime.GOOS != "windows" {
		return stderr, ""
	}
	p, err := paths.Default()
	if err != nil {
		return stderr, ""
	}
	log, path, _, err := fileLogger(filepath.Join(p.Data, "logs"), os.Stderr)
	if err != nil {
		stderr.Warn("logging to the console: can't open the log file", "err", err)
		return stderr, ""
	}
	return withRing(log), path
}

// logLines are the last lines of the server's log, for a diagnostics report (Settings →
// Diagnostics): the log goes to stderr, which a service manager keeps in its journal.
var logLines = logring.New(2000)

// withRing logs to log and to logLines.
func withRing(log *slog.Logger) *slog.Logger {
	return slog.New(slog.NewMultiHandler(log.Handler(), slog.NewTextHandler(logLines, nil)))
}

// serviceAddrs derives the loopback addresses of the network gateway (port+1) and the
// template registry (port+2) from the -addr port, so the default is 7878, 7879, 7880. Remote
// access listens on port+3 by default (remotePort), so the port must leave room for it.
// Each VM's configuration stores the gateway address and template image references
// persist the registry address: both follow -addr deterministically and are never
// silently chosen, so keep -addr stable for a data directory.
func serviceAddrs(addr string) (gateway, registry string, err error) {
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", "", err
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65532 {
		return "", "", fmt.Errorf("listen port %q must be between 1 and 65532", port)
	}
	return net.JoinHostPort("127.0.0.1", strconv.Itoa(n+1)), net.JoinHostPort("127.0.0.1", strconv.Itoa(n+2)), nil
}

// remotePort is remote access's default port: -addr's port + 3, so 7881 by default.
func remotePort(addr string) int {
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return 0
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65532 {
		return 0
	}
	return n + 3
}

// defaultImage is the digest-pinned base image set by the release build
// (-X .../version.BaseImage=ghcr.io/...@sha256:...), else the image for this version.
// Local builds stamped by `git describe` have no published image and use the one
// `make image` loads.
func defaultImage() string {
	if version.BaseImage != "" {
		return version.BaseImage
	}
	if !releaseTag.MatchString(version.Version) || strings.HasSuffix(version.Version, "-dirty") {
		return "sandbox-studio-base:dev"
	}
	return "ghcr.io/lukaskoebe/sandbox-studio-base:" + version.Version
}

// releaseTag matches the tags release.yml builds (v1.2.3, v1.2.3-rc.1), but not
// `git describe` output such as v1.2.3-4-gabc1234 or a bare commit hash.
var releaseTag = regexp.MustCompile(`^v\d+\.\d+\.\d+(-[0-9A-Za-z.]+)?$`)

func run(addr, image string, open, remoteOff bool, logPath string, log *slog.Logger) (err error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return errors.New("refusing to listen on a non-loopback address")
	}
	gatewayAddr, templateRegistryAddr, err := serviceAddrs(addr)
	if err != nil {
		return err
	}
	// Closing the terminal Studio runs in sends SIGHUP, and a service manager SIGTERM: both
	// shut it down like Ctrl-C does, closing its databases, instead of killing it mid-write.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGHUP, syscall.SIGTERM)
	defer stop()

	p, err := paths.Default()
	if err != nil {
		return err
	}
	if err := p.Ensure(); err != nil {
		return err
	}
	// One Studio per data directory: a second start, such as a double-click on studio.exe
	// while it runs, opens the running one instead of migrating and serving the same data.
	release, err := store.TryLock(filepath.Join(p.Data, "studio.lock"))
	if errors.Is(err, store.ErrLocked) {
		return openRunning(ctx, addr, p.Data, open, logPath, log, func() bool {
			release, err := store.TryLock(filepath.Join(p.Data, "studio.lock"))
			if err == nil {
				_ = release()
			}
			return errors.Is(err, store.ErrLocked)
		})
	}
	if err != nil {
		return err
	}
	defer func() { _ = release() }()
	startCrashFile(p.Data, log)
	// One Studio per microsandbox home too: Studios with different data directories otherwise
	// share it, and one repairing msb's database while another uses it damages the database.
	releaseMSB, msbDir, err := lockMSB()
	if errors.Is(err, store.ErrLocked) {
		return fmt.Errorf("another Studio uses microsandbox's home %s, with its data in another directory; "+
			"two Studios on one microsandbox can damage its database. Quit the other Studio, or give this one a home of its own with MSB_HOME", filepath.Dir(msbDir))
	}
	if err != nil {
		log.Warn("could not lock microsandbox's home", "err", err)
	} else {
		defer func() { _ = releaseMSB() }()
	}
	// The install record of an update, before the database opens: a rollback restores it.
	resume, err := updates.ResumeInstall(updatesDir(p), version.Version, log)
	if err != nil {
		log.Warn("read the update's install record", "err", err)
	}
	if resume.Exit {
		return &updateRestart{resume}
	}
	// The old binaries an update moved aside while a tray or app still ran from them.
	if exe, err := os.Executable(); err == nil {
		updates.RemoveAside(exe)
	}
	// A new binary that took the old one's place in this process and stops before serving
	// rolls back, and the old binary takes its place again, unless it was stopped or its
	// address was taken (rollsBack).
	defer func() {
		var restart *updateRestart
		if err != nil && !errors.As(err, &restart) && rollsBack(ctx, err) {
			if back, ok := resume.StoppedBeforeServing(err, log); ok {
				err = &updateRestart{back}
			}
		}
	}()
	served := make(chan struct{})
	pauseWatchdog := resume.Watchdog(served, log)
	// msb refuses a home that other accounts could tamper with. Stop before msb or its
	// database changes, so that an update rolls back to the Studio that still works.
	if err := prepareMSBHome(log); err != nil {
		return err
	}
	keepMSBDBBeforeUpgrade(ctx, log)
	repairMSBDB(ctx, log)
	msbBackups := backupMSBDB(ctx, log)
	go watchLogs(ctx, p.Data, log)
	logDoctor(log, doctorCheck(ctx, p.Data, image, addr, false, 0, nil, nil))
	// From here on this process's msb library has msb's catalog open, so Studio's own SQLite
	// leaves the catalog's files alone in it: see msbdb.ErrSealed.
	msbdb.Seal()
	agentStale := false
	if err := installGuestAgent(p.Guest(), goruntime.GOARCH); errors.Is(err, agentbin.ErrInUse) {
		// Stopping here would leave no Studio to stop the sandboxes with, on Windows after every
		// update made while they run. They keep the agent they have, which Studio still talks to,
		// and it is updated before a sandbox starts once none runs (agentCatchUp).
		log.Warn("the guest agent wasn't updated: a running sandbox holds it open. It is, once every sandbox has stopped", "err", err)
		agentStale = true
	} else if err != nil {
		return err
	}
	// A database an older Studio made is copied before its migrations run, so that the older
	// Studio can run again on the copy.
	st, err := store.OpenBackedUp(ctx, p.DB(), store.Backups{Dir: p.Backups(), Reuse: resume.Backup(), Repos: p.Repos(), Log: log})
	if err != nil {
		return err
	}
	defer st.Close()
	authKey, err := st.Secret(ctx, "web-auth-key", 32)
	if err != nil {
		return err
	}
	auth, err := webauth.New(authKey, func(host string) bool {
		_, _, ok := preview.Parse(host)
		return ok
	})
	if err != nil {
		return err
	}
	// Browser sessions are rows, so that logging out and Sign out everywhere end them.
	if err := auth.UseSessions(ctx, st); err != nil {
		return fmt.Errorf("browser sessions: %w", err)
	}
	// A quit, unlike a restart or a signal, tells the pages so, and the Studio app closes.
	var quitting atomic.Bool
	quit := func() { quitting.Store(true); stop() }
	auth.Quit = quit // `studio quit`, and the Windows tray's Quit
	refreshAutostart(addr, log)
	// Studio must not run without its vault: without the key the stored secrets are lost.
	// While the keychain holding the key is locked, Studio waits for it (keychain.go).
	vault, opened, err := openVault(ctx, st, p.Data, addr, auth, open, pauseWatchdog, log)
	if err != nil {
		return err
	}
	if vault == nil {
		return nil // stopped while it waited
	}
	open = open && !opened
	if err := ensureEnvironment(ctx, st); err != nil {
		return err
	}
	rl, err := net.Listen("tcp4", templateRegistryAddr)
	if err != nil {
		return fmt.Errorf("template registry: %w", err)
	}
	defer rl.Close()
	registry, err := templateregistry.Open(ctx, st, filepath.Join(p.Data, "templates"), templateRegistryAddr, vault)
	if err != nil {
		return fmt.Errorf("open template registry: %w", err)
	}
	defer registry.Close()
	for _, p := range registry.Problems() {
		log.Warn("template registry", "problem", p)
	}
	registryServer := &http.Server{Handler: registry.Handler(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10}
	defer registryServer.Close()
	go func() {
		if err := registryServer.Serve(rl); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("template registry stopped", "err", err)
			stop()
		}
	}()
	log.Info("checking the microsandbox runtime")
	upgrade, err := ensureRuntime(ctx)
	var upErr *runtime.UpgradeError
	switch {
	case errors.As(err, &upErr):
		// Studio still serves; sandboxes can't start until msb is upgraded, which the doctor shows.
		log.Warn("could not upgrade msb; sandboxes won't start until it is, at the next start of Studio", "err", err)
	case err != nil:
		return fmt.Errorf("microsandbox runtime: %w", err)
	}
	if upgrade != nil {
		log.Info("upgraded msb; running sandboxes stay on the old one until they restart", "from", upgrade.From, "to", upgrade.To)
	}

	// Every sandbox connection goes through the gateway. Its address is stored in each VM's
	// configuration, so it only changes with -addr.
	key, err := st.Secret(ctx, "gateway-key", 32)
	if err != nil {
		return err
	}
	bus := &events.Bus{}
	// Remote access (docs/design/remote-access.md) needs the vault, which seals its CA's key. It starts
	// listening once the handlers exist, below.
	remoteAccess := newRemote(st, vault, bus, log, addr, remoteOff)
	engine := &policy.Engine{Store: st, Bus: bus, Hold: 60 * time.Second, Log: log, Reviewer: &netreview.Reviewer{Store: st, Keys: vault}}
	policyDone := make(chan struct{})
	go func() { defer close(policyDone); engine.Run(ctx) }()
	defer func() {
		stop()
		select {
		case <-policyDone:
		case <-time.After(5 * time.Second):
		}
	}()
	hostResolvers := &dnsproxy.System{}
	resolvers := &gateway.Resolvers{Upstreams: hostResolvers.List(), Follow: hostResolvers.List, Log: log}
	defer resolvers.Close()
	conns := &gateway.ConnLog{}
	records := &gateway.Recorder{} // recordings of intercepted traffic, in memory only
	authority := &ca.Authority{Store: st, Sealer: vault}
	caddy := &caddyrule.Engine{Dir: filepath.Join(p.Data, "caddy"), Dial: gateway.DialGuest}
	gitRemote := &gitreview.Service{Store: st, Secrets: vault, Bus: bus, Dir: filepath.Join(p.Data, "git-staging"), Log: log,
		RepoDir: p.Repos(), DataDir: p.Data, Client: forgeClient(p.Data), PictureDir: filepath.Join(p.Data, "pr-pictures"),
		HostEmail: func(ctx context.Context) string { return api.HostGitIdentity(ctx).Email }}
	integs := integrations.Set{gitRemote}
	brw := newBrowser(st, vault, bus, p.Data, image, log) // settles browser.action, browser.credential and browser.control approvals
	integs = append(integs, brw)
	engine.Browsers = brw                                              // a browser's requests are attributed to its page
	secretCheck := &secretcheck.Service{Store: st, Bus: bus, Log: log} // settles secret.rejected approvals
	integs = append(integs, secretCheck)
	// One place where held actions wait for their approval, so an answer from anywhere wakes
	// them (docs/design/gates-and-grants.md).
	waits := &approvals.Waiters{}
	engine.Waiters = waits
	brw.Waiters = waits
	// live/approvals says what is held.
	gitRemote.Waiters = waits
	var installs atomic.Pointer[sandboxes.Manager] // the manager, which comes later
	// Whether the user is there, for what no rule allows while a teammate works on its own:
	// every gate asks the same way (docs/approvals.md#nobody-to-ask).
	presence := &approvals.Presence{Drives: brw.Drives, Agent: func(ctx context.Context, sandboxID string) (bool, error) {
		if m := installs.Load(); m != nil {
			return m.Attended(ctx, sandboxID)
		}
		return false, errors.New("Studio is still starting")
	}}
	engine.Presence, brw.Presence = presence, presence
	creds := &credentials.Service{Store: st, Secrets: vault, Bus: bus, Log: log, Waiters: waits, Presence: presence} // settles credential.issue approvals
	integs = append(integs, creds)
	integs = append(integs, &reports.Service{Store: st, Bus: bus, Log: log, Host: func() []reports.Name { // settles studio.report approvals
		id := api.HostGitIdentity(ctx)
		return append(reports.SystemNames(), reports.Name{Text: id.Name, Label: "user"}, reports.Name{Text: id.Email, Label: "email"})
	}})
	// Settles teammate.soul approvals: an agent's proposed soul, saved only once the user agrees.
	integs = append(integs, &souls.Service{Store: st, Bus: bus, Log: log, Proposer: gitRemote})
	// Serves the MCP servers Studio owns at mcp.studio.internal; settles mcp.call, mcp.tools and mcp.connect approvals.
	mcpServers := &mcp.Service{Store: st, Vault: vault, Bus: bus, Log: log, HTTPClient: mcpClient(), Hold: mcpHold,
		ConnectHold: mcpConnectHold, Waiters: waits, Presence: presence, Registry: mcpRegistry(), Index: mcpIndex(), Images: mcpImages(), ExtraTemplates: mcpTemplates()}
	defer mcpServers.Close()
	if err := mcp.UseOwnJQChild(); err != nil {
		log.Warn("MCP watches can't run --select or --until", "err", err)
	}
	integs = append(integs, mcpServers)
	answers := &fallback.Watch{}                   // which AI providers are at a limit or down, by what they answer
	weeks := &allowance.Watch{Store: st, Log: log} // how much of their week the subscriptions used
	var chatting atomic.Pointer[chat.Service]      // the chats, which come later
	weeks.Running = func(sandboxID string) []string {
		if chats := chatting.Load(); chats != nil {
			return chats.Providers(sandboxID)
		}
		return nil
	}
	transfers := &sandboxes.Transfers{} // archives source VMs upload when a copy moves their disks
	gw := &gateway.Gateway{
		Addr: gatewayAddr, Key: key, Policy: engine, Sandbox: st.LookupSandbox,
		Resolvers: resolvers, Conns: conns, Records: records, Log: log, CA: authority, Secrets: vault, Caddy: caddy,
		Virtual: append(integs.Routes(), transfers.VirtualHost()), Dial: upstreamDial(), UpstreamRoots: upstreamRoots(),
		PrivateHosts: st.PrivateHosts, HostPorts: st.HostPorts, Own: []string{addr, gatewayAddr, templateRegistryAddr},
		Listening: remoteAccess.Ports, // remote access's port, which Settings can change
		Rejected:  secretCheck.Rejected,
		Answered: func(sb store.Sandbox, host, path string, status int, h http.Header) {
			answers.Answered(sb.EnvironmentID, sb.ID, host, path, status, h)
			weeks.Answered(sb, host, h)
		},
		// An MCP broker VM's cards name its server, and it reaches the registry during its install.
		Broker: mcpServers.BrokerInfo,
	}
	mcpServers.DialHost = gw.DialHost
	gl, err := net.Listen("tcp", gatewayAddr)
	if err != nil {
		return fmt.Errorf("network gateway: %w", err)
	}
	defer gl.Close()
	gw.Driver = brw.Driver // a browser VM's connections follow the rules of the agent driving it
	gw.Turns = brw.Turns
	// Claude Code's install and a terminal-only teammate's sign-in (docs/network.md, Claude Code).
	claudeKinds := &sandboxes.ClaudeKinds{Store: st}
	gw.ClaudeCode = claudeKinds.Of
	// npm's registry while Claude Code's install runs, for its chat adapter.
	gw.ClaudeInstalling = func(id string) bool {
		m := installs.Load()
		return m != nil && m.ClaudeInstalling(id)
	}
	// A coding agent's download hosts while Studio updates it by itself, when nobody is asked.
	gw.Updating = func(id string) string {
		if m := installs.Load(); m != nil {
			return m.HarnessUpdating(id)
		}
		return ""
	}
	// The format guard and the sign-in cards of Claude subscriptions that sign in on the computer.
	claudeSub := &claudesub.Service{Store: st, Bus: bus, Log: log, Terminal: func(ctx context.Context, sb store.Sandbox) bool {
		_, terminal := claudeKinds.Of(ctx, sb)
		return terminal
	}}
	gw.ClaudeGuard = claudeSub.Guard
	integs = append(integs, claudeSub) // settles claude.token and claude.signin cards
	// A teammate's browser logins go to the pages asking for Basic credentials.
	gw.BrowserLogins, gw.SignIn = vault.BrowserLogins, brw.SignInSeen
	// An MCP login window reaches only the sites of its sign-in (docs/mcp.md#the-login-window).
	gw.Login = mcpServers.LoginSites
	go func() {
		if err := gw.Serve(gl); err != nil {
			log.Error("network gateway stopped", "err", err)
		}
	}()

	// Memory embeds in the background, with the model in a child process. The model is
	// downloaded on the first memory write, never at startup.
	embedder := &memory.Llama{Assets: embedAssets(filepath.Join(p.Data, "memory")), Log: log}
	mem := memory.New(st.DB(), embedder, log)
	memDone := make(chan struct{})
	go func() { defer close(memDone); mem.Run(ctx) }()
	defer func() {
		stop()
		select {
		case <-memDone:
			embedder.Close()
		case <-time.After(5 * time.Second): // a download that ignores cancellation; the process ends anyway
		}
	}()

	// Memory in agent sessions: guests' hooks and memory tools arrive as calls on their
	// channel; extraction runs in the background.
	agentMem := agentmem.New(st, mem, vault, log)
	// A teammate's memory can live in its Studio repository: the files are the memory, the rows
	// of its scope their index (internal/memrepo).
	memRepo := &memrepo.Service{Store: st, Mem: mem, Repos: gitRemote, Embedder: embedder, Log: log,
		HostIdentity: func(ctx context.Context) (string, string) { id := api.HostGitIdentity(ctx); return id.Name, id.Email }}
	mem.SetRepoHook(memRepo)
	gitRemote.Landed = memRepo.Landed
	agentMem.Repo = memRepo
	agentMem.Notify = func(envID string) { bus.Publish(events.Event{Topic: events.TopicApprovals, EnvironmentID: envID}) }
	integs = append(integs, agentMem) // settles memory.share and memory.conflict approvals; it serves no hosts

	hub := agentchan.NewHub(log)
	go agentMem.RunBrowse(ctx, hub) // ~/memory copies in the connected sandboxes, rewritten as memory changes
	catchUp := &agentCatchUp{
		install: func() error { return installGuestAgent(p.Guest(), goruntime.GOARCH) },
		log:     log,
		stale:   agentStale,
	}
	rt := newRuntime(runtime.Options{Image: image, GuestDir: p.Guest(), BeforeBoot: catchUp.catchUp}, log)
	catchUp.vms = rt
	mgr := &sandboxes.Manager{
		Store:      st,
		Runtime:    rt,
		Templates:  registry,
		Hub:        hub,
		Egress:     sandboxEgress(gw),
		CA:         authority,
		Transfers:  transfers,
		Secrets:    vault,
		Paths:      p,
		Log:        log,
		Forget:     gitRemote.ForgetSandbox,
		VMsChanged: msbBackups.Soon,
		Bus:        bus,
		// New sandboxes record the base they're made from; one on another base is outdated.
		BaseImage:   image,
		BaseVersion: version.Version,
		NestedVirt:  nestedVirt,
	}
	// The disks of the data and of msb's home: Home warns when they fill, and no new computer
	// is made when they are nearly full (docs/sandboxes.md#host-disk).
	hostDisk := &hostdisk.Watch{Dirs: hostDiskDirs(p.Data), Free: hostDiskFree, Log: log, WarnOnly: hostdisk.Purgeable()}
	mgr.RoomForNew, mgr.LowDisk = hostDisk.RoomForNew, hostDisk.Warn
	mgr.HostMemory = hostMemoryTotal
	mgr.FreeHostMemory = hostMemoryFree()
	mgr.KilledForMemory = oomkill.Killed
	liveComputersMemory = func(ctx context.Context) (uint64, int, uint64, error) {
		used, n, err := mgr.RunningMemory(ctx, "")
		total, _ := hostMemoryTotal()
		return used, n, total, err
	}
	go hostDisk.Run(ctx)
	// Jobs agents start with `studio job start` (docs/agent-cli.md#jobs): each computer's guest
	// lists them once it connects, and on each change.
	claudeSub.SignIns = mgr
	mgr.ForkSignInKept = claudeSub.ForkSignInKept
	installs.Store(mgr)
	jobSvc := &jobs.Service{Store: st, Guest: hub, Bus: bus, Log: log, Stopped: sandboxStopped(mgr)}
	integs = append(integs, jobSvc) // serves the job tools and settles job.ended cards
	// The small tools teammates keep for the user (docs/design/apps.md): a page, or a job of a
	// computer. It starts none before it runs, with the jobs.
	appSvc := &apps.Service{Store: st, Bus: bus, Log: log, Repos: gitRemote, Proposer: gitRemote, Programs: jobSvc}
	appSvc.Devices, remoteAccess.Apps = remoteAccess, appSvc
	remoteAccess.DialPreview, remoteAccess.CountPreview = mgr.DialPreviewTCP, mgr.CountPreview
	integs = append(integs, appSvc) // serves the app tools and settles app.publish approvals
	gitRemote.Studio = hub
	// A guest that goes without a stop from Studio is looked into: a computer that stopped
	// unexpectedly, or because the host ran out of memory, is logged, and its jobs say so.
	hub.OnDisconnect = mgr.GuestDisconnected
	jobSvc.StopCause = mgr.StopCause
	// The teammates' coding agents are kept up to date (docs/harnesses.md#updating-by-itself).
	harnessUpdater := &harnessupdates.Service{Store: st, Releases: harnessReleases(), Computers: mgr, Bus: bus,
		Log: log.With("component", "harnessupdates"), Pace: harnessPace, Unset: harnessMode}
	hub.OnConnect = func(id string) {
		harnessUpdater.Connected(id)
		mgr.GuestConnected(ctx, id)
		mgr.Configure(id)
		jobSvc.Connected(id)
		appSvc.Connected(id)
		gitRemote.StudioConnected(id) // ~/studio, once git trusts the CA Configure sent
	}
	// Package MCP servers install and run in broker VMs (docs/mcp.md#local-servers).
	mcpServers.Brokers, mcpServers.Guest = mgr, hub
	if err := mcpServers.Recover(ctx); err != nil {
		log.Warn("checking MCP servers' installs", "err", err)
	}
	// Kinds reads integs when called, by when every integration is in it.
	// What the user answers once nothing of the agent's waits for it, its chat's next prompt says.
	answered := &decisions.Service{Store: st, Waiters: waits, Log: log.With("component", "decisions"),
		Kinds: func(kind string) (integrations.ApprovalKind, bool) { return integs.Kind(kind) }}
	answered.NoteAfter, gitRemote.Told = decisions.NoteAfter, answered.Told
	integs = append(integs, &sandboxinfo.Service{Store: st, Ports: hub.Ports, Level: engine.Level, Kinds: answered.Kinds, Told: answered.Told})
	// A teammate's chats see each other's work, and teammates ask each other; settles teammate.ask.
	mates := &peers.Service{Store: st, Bus: bus, Log: log, Waiters: waits, Presence: presence, Level: engine.Level}
	integs = append(integs, mates)
	// Every integration that serves MCP tools is in integs by now; the chat service serves none.
	tsk := &tasks.Service{Store: st, Bus: bus, Log: log}
	integs = append(integs, tsk) // serves task_schedule and settles task.schedule approvals
	// Turn budgets: what wakes a teammate's agent without the user spends its turns of the day
	// (docs/design/scheduled-tasks.md#turn-budget). Jobs call turns.Spend with budget.Job.
	turns := &budget.Service{Store: st, Bus: bus, Log: log}
	integs = append(integs, turns) // settles teammate.budget approvals
	// Reminders agents set with `studio remind` wake their chats once, at their time.
	rem := &reminders.Service{Store: st, Bus: bus, Log: log, Budget: turns, Every: reminderEvery,
		// A guest of a release before several reminders per chat; development builds aren't.
		OldGuest: func(id string) bool {
			hello, ok := hub.Connected(id)
			return ok && updates.Newer(reminders.OldGuestsBefore, hello.Version)
		}}
	integs = append(integs, rem) // serves remind
	// Changes to settings agents suggest with `studio suggest`, which the user applies or declines.
	sug := &suggest.Service{Store: st, Bus: bus, Log: log, Proposer: gitRemote}
	integs = append(integs, sug) // serves the suggest calls and settles suggest.* cards
	// The next steps agents set with `studio next`: proposed, or started at acts.
	nexts := &nextstep.Service{Store: st, Bus: bus, Log: log, Budget: turns}
	integs = append(integs, nexts) // serves next_step and settles chat.next cards
	// A teammate's settings can live in its Studio repository too: the files on main are the
	// truth, the rows what Studio applies when they land, and an edit in Studio a commit
	// (internal/configrepo). A propose/ branch is a proposal the user merges (gitreview).
	settingsRepo := &configrepo.Service{Store: st, Repos: gitRemote, Tasks: tsk, Sign: memRepo.Signature, Settle: engine.Settle, Log: log,
		Changed: func(envID string) {
			for _, topic := range []string{events.TopicTeammates, events.TopicTasks, events.TopicRules, events.TopicApps} {
				bus.Publish(events.Event{Topic: topic, EnvironmentID: envID})
			}
			go nexts.ChangedIn(context.WithoutCancel(ctx), envID) // teammate.yaml may have changed on-its-own
		}}
	settingsRepo.Apps = appSvc
	gitRemote.Signature = memRepo.Signature
	gitRemote.Landed = func(ctx context.Context, tm store.Teammate, repo *git.Repository) {
		memRepo.Landed(ctx, tm, repo)
		settingsRepo.Landed(ctx, tm, repo)
		bus.Publish(events.Event{Topic: events.TopicApps, EnvironmentID: tm.EnvironmentID}) // the pages its apps show
	}
	tsk.Repo, tsk.Proposer = settingsRepo, gitRemote
	tsk.NoteFiles = settingsRepo // task notes as files in the teammates' Studio repositories
	agentMem.TaskNotes = tsk     // a task's thread hears at session start where its notes are
	memRepo.SettingsLanded = settingsRepo.Landed
	// What landed but wasn't applied (a crash between, a file that didn't take) is applied now.
	go settingsRepo.CatchUp(ctx)
	// The host's sleeps, told to an agent whose tool call ran across one (a timeout after
	// the wake is the sleep's, not the command's).
	hostSleeps := &hostsleep.Watcher{Log: log}
	go hostSleeps.Run(ctx)
	sleepNotes := &hostsleep.Notes{Sleeps: hostSleeps.Sleeps, Log: log}
	route := routeCalls(st, integs, brw, tsk, mcpServers.OpenURL, log, mgr.RoutePictures(sleepNotes.Route(agentMem.HandleCall)))
	mcpServers.PlainDashes = mgr.PlainDashes
	hub.OnCall = func(ctx context.Context, id, method string, params json.RawMessage) (any, error) {
		gitRemote.NoteCall(id, method, params) // a session runs: ~/forge stays current
		params = mgr.PlainDashesIn(ctx, method, params)
		return route(callerChat(ctx, st, id), id, method, params)
	}
	go gitRemote.RunForgeFiles(ctx, forgeHub{hub}) // ~/forge in the sandboxes that run a session, cleaned
	// Studio repositories: live/approvals in the computers' checkouts, and the activity log
	// committed once a day, and what waits of it as Studio stops.
	go gitRemote.RunStudioLive(ctx)
	activityDone := make(chan struct{})
	go func() { defer close(activityDone); gitRemote.RunStudioActivity(ctx) }()
	defer func() {
		stop()
		select {
		case <-activityDone:
		case <-time.After(12 * time.Second):
		}
	}()
	hub.OnForward = brw.DialForward
	brw.Runner, brw.VMs, brw.Conns = hub, mgr, conns
	// An MCP login window runs a browser VM of its own, whose localhost reaches the program
	// that waits for the sign-in's answer.
	brw.LoginVMs, brw.LoginForward = mgr, mcpServers.DialWindowForward
	mcpServers.Windows = brw
	go brw.Run(ctx)
	go brw.FollowOwners(ctx, bus, sandboxStopped(mgr))
	go brw.RecordSessions(ctx, bus)
	go mgr.FollowEnvironments(ctx, bus)
	go mgr.RunCheckpointSchedules(ctx)
	go mgr.WatchTerminals(ctx)
	mgr.DisksEvery = disksEvery
	mgr.StorageEvery = storageEvery
	go mgr.WatchDisks(ctx)
	go mgr.WatchMemory(ctx)
	if err := mgr.Reconcile(ctx); err != nil {
		return err
	}
	// Chats drive the teammates' harnesses over ACP. Turns that ran when Studio stopped
	// end interrupted before anything new starts.
	// Heartbeats mark the quiet runs of scheduled tasks as their turns end (TurnEnded uses only the
	// store, bus and log); the rest of the service is set up below.
	beats := &heartbeat.Service{Store: st, Bus: bus, Log: log, Budget: turns, Every: heartbeatEvery, Notes: tsk}
	// Studio tells the user elsewhere what needs them, through an MCP server's tool they picked
	// (docs/notifications.md#also-tell-me-in); it is told of finished turns as they end, and the
	// rest is set up with the API below.
	notifier := &notify.Service{Store: st, Bus: bus, Log: log.With("component", "notify")}
	retries := &retry.Service{Store: st, Log: log.With("component", "retry")}
	chats := &chat.Service{Store: st, Guest: hub, Bus: bus, Log: log, Waiters: waits, Presence: presence, PromptNote: decisions.Notes(gitRemote.PromptNote, answered.PromptNote), OnIdle: agentMem.ChatIdled, StopCause: mgr.StopCause,
		OnTaskDone: mgr.TaskDone, OnAgent: mcpServers.ChatAgent,
		OnTurnEnd: func(c store.Chat, t store.ChatTurn, changed bool) {
			mates.TurnEnded(c) // it may have answered another teammate's question
			nexts.TurnEnded(c, t)
			retries.TurnEnded(c, t)
			// A quiet scheduled run, and Studio's /compact in a task's thread, aren't news.
			if beats.TurnEnded(c, t, changed) {
				notifier.TurnEnded(c, t, changed)
			}
		}, OnOwnTurn: turns.OwnTurn,
		OnTerminal: mcpServers.SessionStarted, Images: filepath.Join(p.Data, "chat-images")}
	if err := chats.Recover(ctx); err != nil {
		return fmt.Errorf("chats: %w", err)
	}
	if err := retries.Recover(ctx); err != nil {
		log.Warn("retry: go on with the tries of the last run", "err", err)
	}
	defer chats.Close()
	integs = append(integs, chats)         // settles chat.permission approvals; it serves no hosts
	jobSvc.Chats = chats                   // a job's end leaves a line in its chat
	gitRemote.Pictures = chats.ReadPicture // the pictures a teammate shows in what it posts on a forge
	// Before a decision can be under way: a push or post Studio stopped in the middle of fails.
	if err := gitRemote.Recover(ctx); err != nil {
		log.Warn("git remote: recover", "err", err)
	}
	go integs.RunJobs(ctx, log)
	if err := gitRemote.Sweep(ctx); err != nil {
		log.Warn("git staging cleanup", "err", err)
	}
	if err := gitRemote.SweepPictures(ctx); err != nil {
		log.Warn("pull request pictures cleanup", "err", err)
	}
	builds, err := templatebuild.New(templatebuild.Options{Store: st, Runtime: rt, Guests: mgr, Registry: registry, Bus: bus, Log: log})
	if err != nil {
		return err
	}
	mgr.Builds = builds
	buildCtx, cancelBuilds := context.WithCancel(ctx)
	buildsDone := make(chan struct{})
	go func() {
		defer close(buildsDone)
		if err := builds.Run(buildCtx); err != nil && buildCtx.Err() == nil {
			log.Error("template build worker stopped", "err", err)
			stop()
		}
	}()
	defer func() {
		cancelBuilds()
		select {
		case <-buildsDone:
		case <-time.After(45 * time.Second):
			log.Warn("template build cleanup remains recorded for the next start")
		}
	}()

	checker := &updates.Checker{Settings: st, Current: version.Version, Log: log}
	// Restart in the Studio menu: run ends, and main starts Studio again.
	var restartAgain atomic.Bool
	system := api.System{Shutdown: quit, Restart: func() { restartAgain.Store(true); stop() }, Updates: checker,
		MSBVersion: runtime.MSBVersion(), Log: logLines.Lines, DataDir: p.Data,
		ArchiveFiles: func() []diagnostics.File { return archiveFiles(p.Data) }, HostDisk: hostDisk, Doctor: func(ctx context.Context) doctor.Report {
			agentForges, err := st.AgentForges(ctx)
			if err != nil {
				log.Warn("doctor: count SSH agent forges", "err", err)
			}
			r := doctorCheck(ctx, p.Data, image, addr, true, agentForges, embedder, st.AllSandboxes)
			return r.With(remoteAccess.Checks(ctx)...).With(gitRemote.CopyChecks(ctx)...)
		}}
	// The old base images the user can remove (docs/sandboxes.md#freeing-space): never what new
	// computers and browsers are made from.
	images, imageDir := imageCache(p.Data)
	system.Images = &imagecache.Cleaner{Images: images, Store: st, Dir: imageDir, Keep: []string{image, browserImage(image)}, Log: log}
	if system.Autostart, err = autostart.Default(); err != nil {
		log.Warn("autostart is unavailable", "err", err)
	}
	// Studio's SSH config names a host per sandbox; ~/.ssh/config includes it while SSH
	// access is on (docs/sandboxes.md#ssh-access).
	if system.SSH, err = sshService(p, addr); err != nil {
		log.Warn("SSH access is unavailable", "err", err)
	} else {
		system.SSHSandboxes = func(ctx context.Context) ([]store.Sandbox, error) {
			all, err := st.AllSandboxes(ctx)
			return slices.DeleteFunc(all, func(sb store.Sandbox) bool { return !sandboxes.Public(sb) }), err
		}
		go system.SSH.Follow(ctx, bus, system.SSHSandboxes, log)
	}

	// Subscription sign-ins run in system VMs, and the CLI calls of subscription providers' memory
	// work run in their utility VMs (docs/teammates.md, subscription logins). The service also
	// removes the login VMs an earlier run left, and refreshes ChatGPT logins.
	logins := login.New(st, vault, mgr, hub, log)
	logins.Notify = func(envID string) {
		bus.Publish(events.Event{Topic: events.TopicTeammates, EnvironmentID: envID})
		bus.Publish(events.Event{Topic: events.TopicSecrets, EnvironmentID: envID})
	}
	logins.Running = chats.Providers
	chatting.Store(chats)
	// Automatic updates restart Studio: run ends, and main starts the new binary.
	var restarting atomic.Bool
	if checker.Installer, checker.CannotInstall = newInstaller(ctx, p, st, logins, mgr, func() { restarting.Store(true); stop() }, log); checker.Installer != nil {
		checker.Installer.SetProgress(resume.Progress)
	}
	go checker.Run(ctx)
	agentMem.Utility = func(p store.Provider, key string) (agentmem.LLM, agentmem.UtilityModel, error) {
		if k, _ := teammates.LookupKind(p.Kind); k.Login {
			return logins.Utility(p)
		}
		return agentmem.DefaultUtility(p, key)
	}
	// The utility model writes the sentences of MCP calls' cards too, within memory's daily budget.
	mcpServers.ViewModel = func(ctx context.Context, envID, system, user string, maxTokens int) (string, string, error) {
		resp, m, err := agentMem.Call(ctx, envID, viewUtility(agentMem.Utility), agentmem.Request{System: system, User: user, MaxTokens: maxTokens})
		if errors.Is(err, agentmem.ErrNoUtility) || errors.Is(err, agentmem.ErrOverBudget) || errors.Is(err, agentmem.ErrLowMemory) {
			err = fmt.Errorf("%w: %w", mcp.ErrViewNotAsked, err) // no call, nothing charged: the next review asks again
		}
		return resp.Text, m.Model, err
	}
	// Extraction and dreams start once they know the utility models.
	go agentMem.Run(ctx)
	go agentMem.RunDreams(ctx) // nightly, after enough new facts, and interrupted runs

	mux := http.NewServeMux()
	previewLogins := preview.NewLogins()
	apiServer := &api.Server{PreviewLogins: previewLogins, Store: st, Waiters: waits, Sandboxes: mgr, Builds: builds, Templates: registry, Policy: engine, Vault: vault, Bus: bus, Conns: conns, Records: records, Caddy: caddy, Auth: auth, Memory: mem, AgentMem: agentMem, MemRepo: memRepo, SettingsRepo: settingsRepo, Log: log, Addr: addr,
		Integrations: integs, Git: gitRemote, System: system, Browser: brw, Chats: chats, Login: logins, Reach: gw, HostGit: api.HostGitIdentity,
		HostLogins: hostLogins(p.Data), ModelsClient: modelsClient(), HarnessReleases: harnessReleases(), HarnessUpdates: harnessUpdater, MCP: mcpServers, Remote: remoteAccess,
		Budget: turns, Reminders: rem, NextSteps: nexts, Notify: notifier, Decisions: answered}
	answered.SendNote = apiServer.WatchMessenger().SendDeclinedNote
	notifier.Call, notifier.Describe, notifier.Who = apiServer.NotifyCaller(), apiServer.NotifyApproval, apiServer.NotifyWho
	// An environment's settings can live in a repository of its own, which the user clones on
	// this computer: the files on main are the truth, applied as they land (internal/envrepo).
	gitRemote.CopySetup = apiServer.CopySetup
	go gitRemote.RunRepositoryCopies(ctx) // the copies off this computer, where the user has one
	envRepo := &envrepo.Service{Store: st, Repos: gitRemote, Files: api.EnvFiles{S: apiServer}, Log: log.With("component", "envrepo"),
		User: func(ctx context.Context) object.Signature {
			return memRepo.Signature(ctx, store.Teammate{}, memrepo.ByUser)
		},
		Changed: func(envID string) {
			for _, topic := range []string{events.TopicRules, events.TopicSecrets, events.TopicMCP, events.TopicNotify, events.TopicBuilds} {
				bus.Publish(events.Event{Topic: topic, EnvironmentID: envID})
			}
		}}
	apiServer.EnvRepo = envRepo
	// Tool policies a proposal's server sets once it lists its tools are the user's edit too.
	mcpServers.EditSettings = func(ctx context.Context, envID string, write func(context.Context) error) error {
		return envRepo.Edit(ctx, envID, nil, write)
	}
	// A provider signed in to has its secret in the environment's files too.
	logins.EditSettings = mcpServers.EditSettings
	go logins.Run(ctx)
	gitRemote.EnvLanded, gitRemote.EnvProposal = envRepo.Landed, envRepo.Proposal
	go envRepo.CatchUp(ctx)
	if gitByDefault {
		apiServer.GitDefault = gitdefault.New(gitdefault.Service{Store: st, TurnOn: gitRemote.StudioTurnedOn, Settings: settingsRepo.Move,
			BackUp: func(ctx context.Context) error {
				name, err := st.BackUpBeforeGit(ctx, store.Backups{Dir: p.Backups(), Repos: p.Repos()})
				if err == nil {
					log.Info("backed up the database and the repositories before moving into git", "copy", name)
				}
				return err
			},
			Memory: memRepo.Move, LastCheck: memRepo.LastCheck, Environment: envRepo.Move, Log: log.With("component", "gitdefault"),
			Changed: func(envID string) { bus.Publish(events.Event{Topic: events.TopicTeammates, EnvironmentID: envID}) }})
		go apiServer.GitDefault.Run(ctx)
	}
	notifier.Origin = func() string {
		if u := remoteAccess.URL(); u != "" {
			return u
		}
		return "http://" + addr
	}
	go notifier.Run(ctx)
	// Heartbeats give teammates with open tasks their check-ins, and run scheduled tasks at their
	// times, until ctx ends (docs/teammates.md).
	beats.Sandboxes, beats.Chats, beats.Plan, beats.Waiters = mgr, chats, apiServer.ChatLaunch, waits
	apiServer.TaskRuns = beats
	apiServer.Answers, answers.Stalled = answers, apiServer.Stalled
	chats.Fallback, chats.Relaunch = apiServer.FallBack, apiServer.ChatRelaunch
	go beats.Run(ctx)
	harnessUpdater.Chats = chats
	harnessUpdater.Launch = apiServer.HarnessLaunch
	go harnessUpdater.Run(ctx)
	// Lead writes each environment's day at its time, from what Studio records (docs/lead.md).
	apiServer.Lead = &lead.Service{Store: st, AgentMem: agentMem, Keys: vault, Utility: leadUtility(agentMem.Utility), Bus: bus,
		Log: log.With("component", "lead"), LowDisks: mgr.LowDisks, Send: apiServer.LeadMessenger(),
		PRs: func(ctx context.Context, env, approvalID string) (lead.PRState, error) { // open PRs and their checks in a plan's roster
			pr, err := gitRemote.PushPullRequest(ctx, env, approvalID)
			return lead.PRState{Found: pr.Found, Number: pr.Number, State: pr.State, Checks: pr.Checks}, err
		}}
	integs = append(integs, apiServer.Lead) // settles lead.plan approvals; it serves no hosts
	// A fired MCP watch writes into the chat that started it, as Lead's plans do.
	mcpServers.SetMessenger(apiServer.WatchMessenger())
	// A job that exits writes into its chat the same way.
	apiServer.Jobs = jobSvc
	jobSvc.SetMessenger(apiServer.JobMessenger())
	jobSvc.Start(ctx)
	apiServer.Apps = appSvc
	appSvc.Run(ctx, api.AppComputers{S: apiServer})
	for _, id := range hub.ConnectedIDs() { // the guests that connected before it started
		jobSvc.Connected(id)
		appSvc.Connected(id)
	}
	rem.SetMessenger(apiServer.ReminderMessenger())
	nexts.SetMessenger(apiServer.StepMessenger())
	// A turn nobody is behind goes again after its model's limit or outage.
	retries.Use(chats, apiServer.WhyFailed, apiServer.SendRetry)
	retriesDone := make(chan struct{})
	go func() { defer close(retriesDone); retries.Run(ctx) }()
	defer func() {
		select {
		case <-retriesDone:
		case <-time.After(5 * time.Second):
		}
	}()
	mates.SetMessenger(apiServer.PeerMessenger())
	// A network scan the gateway refused is told to the computer's running chat, once.
	engine.SetScanNews(apiServer.ScanNews)
	// Applying a suggestion takes the settings pages' own steps.
	sug.SetSettings(apiServer.SuggestionSettings())
	apiServer.Integrations = integs
	go apiServer.Lead.Run(ctx)
	mgr.SetHarnessConfig(apiServer.HarnessConfig)
	mgr.SetCredentialConfig(creds.Config)
	mgr.SetSystemConfig(mcpServers.SystemFiles)
	apiDoc := apiServer.Register(mux).OpenAPI()
	mux.Handle("/", webui.Handler())
	registerControl(mux, st, engine, gw, remoteAccess)
	// DevTools hosts carry their grant and pass auth to the broker's route (internal/browser/devtools.go).
	// An app's redirects to localhost or the computer's own name land on its previews (internal/preview/redirect.go).
	redirects := &preview.Redirects{Auth: auth, Hostname: func(id string) string {
		hello, _ := mgr.Hub.Connected(id)
		return hello.Hostname
	}}
	handler := api.Guard(auth.Middleware(browser.DevToolsRoute(brw, appSvc.Route(preview.Route(mgr.DialPreviewTCP, mgr.CountPreview, previewLogins, redirects, mux)))))
	known := func(ctx context.Context, computer string) bool {
		_, err := st.LookupSandbox(ctx, computer)
		return !errors.Is(err, store.ErrNotFound)
	}
	// The Studios on other computers, each at an address of its own (docs/design/connected-studios.md).
	studios := &connected.Service{Store: st, Auth: auth, Bus: bus, Log: log.With("component", "connected"), Addr: addr, Known: known}
	studios.SSH, studios.SSHArgs = connectedSSH()
	connections, disconnect := context.WithCancel(ctx)
	defer func() { disconnect(); studios.Wait() }() // also when this Studio can't listen
	if err := studios.Start(connections); err != nil {
		return fmt.Errorf("the other Studios: %w", err)
	}
	apiServer.Studios = studios
	handler = studios.Handler(handler)
	if inner.Detect() {
		// This Studio runs in a computer of another one, whose preview shows it.
		log.Info("running in a computer of another Studio: its preview of this port shows this one")
		handler = inner.Handler(addr, known, handler)
	}

	// Long-lived reads (event streams, terminals) end with the server instead of holding up
	// the shutdown, while a write runs to its end: run returns, and closes the databases, only
	// once the shutdown is done, up to 5 seconds after it began.
	streams, endStreams := context.WithCancel(context.Background())
	defer endStreams()
	srv := &http.Server{Addr: addr, Handler: endWithShutdown(streams, handler), ReadHeaderTimeout: 10 * time.Second}
	// The remote listener serves the same mux with its own chain (internal/remote): no preview,
	// DevTools, launch, quit or exchange routes, and no session cookie or control token, only a
	// paired device's cookie. Each request is checked against its route's tier.
	go func() {
		if err := remoteAccess.Run(ctx, endWithShutdown(streams, mux), api.RouteTiers(mux, apiDoc)); err != nil {
			log.Error("remote access stopped", "err", err)
		}
	}()
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-ctx.Done()
		if quitting.Load() {
			bus.Publish(events.Event{Topic: events.TopicStudio, ID: events.StudioQuit})
			time.Sleep(quitNotice) // for the event streams to send it
		}
		endStreams()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdown); err != nil {
			log.Warn("requests still running when Studio stopped", "err", err)
		}
	}()

	// Sandboxes are detached VMs: they keep running when Studio stops, and their agents
	// reconnect when it comes back.
	log.Info("sandbox studio listening", "url", "http://"+addr, "version", version.Version, "data", p.Data, "image", image)
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	markServed(addr, resume, checker.Installer, served, log)
	link := loginURL(addr, auth.IssueLogin())
	log.Info("open Studio with this one-time login link", "url", link)
	printLoginBanner(link, logPath)
	if open {
		// A link of its own, so the banner's still works once the browser used this one. The
		// app, which signs in by itself, starts beside the server rather than before it.
		link := loginURL(addr, auth.IssueLogin())
		go openStudio(addr, link, log)
	}
	if err := srv.Serve(l); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	<-shutdownDone
	if restarting.Load() {
		return &updateRestart{resume}
	}
	if restartAgain.Load() {
		return errRestart
	}
	return nil
}

// quitNotice is how long a quit leaves the event streams to tell the pages before they end.
const quitNotice = 300 * time.Millisecond

// endWithShutdown ends a read's context, a GET's or a HEAD's, once streams ends: event
// streams, terminals and other long reads stop with the server instead of holding up its
// shutdown. Other requests keep theirs, so a write that started finishes, and the shutdown
// waits for it.
func endWithShutdown(streams context.Context, h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			ctx, cancel := context.WithCancel(r.Context())
			defer cancel()
			defer context.AfterFunc(streams, cancel)()
			r = r.WithContext(ctx)
		}
		h.ServeHTTP(w, r)
	})
}

// startingWait is how long a second start waits for the Studio holding the data directory
// to answer: it may be starting still, as when the app is opened again right after it
// started one, and migrations may take a while.
const startingWait = time.Minute

// openRunning is a start while another Studio holds the data directory: it opens that Studio
// in the browser with a fresh login link and exits. While nothing answers on addr yet and
// the other one still holds the data (held), it waits for it to start.
func openRunning(ctx context.Context, addr, data string, open bool, logPath string, log *slog.Logger, held func() bool) error {
	link, err := requestLoginURL(ctx, addr)
	if err != nil && starting(err) && held() {
		log.Info("another Studio is starting with this data; waiting for it", "url", "http://"+addr, "data", data)
		deadline := time.Now().Add(startingWait)
		for err != nil && starting(err) && time.Now().Before(deadline) && held() {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(500 * time.Millisecond):
			}
			link, err = requestLoginURL(ctx, addr)
		}
	}
	if err != nil {
		return fmt.Errorf("Studio is already running with the data in %s, but not on %s (start this one with that Studio's -addr): %w", data, addr, err)
	}
	log.Info("Studio is already running", "url", "http://"+addr, "data", data)
	if open {
		openStudio(addr, link, log)
		return nil
	}
	log.Info("open Studio with this one-time login link", "url", link)
	printLoginBanner(link, logPath)
	return nil
}

// starting says whether a login link failed as it does while a Studio starts: nothing
// listens on its address yet, or its authentication key isn't written yet.
func starting(err error) bool {
	var op *net.OpError
	return (errors.As(err, &op) && op.Op == "dial") || errors.Is(err, store.ErrNotFound)
}

// openStudio opens Studio in its app when one is installed next to studio and there is a
// display for it, and otherwise, or when the app doesn't start, in the browser with link.
func openStudio(addr, link string, log *slog.Logger) {
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	app := ""
	if err == nil {
		app = appBinary(exe, goruntime.GOOS)
	}
	if _, err := browserCommand(goruntime.GOOS, "", os.Getenv); errors.Is(err, errNoDisplay) {
		app = ""
	}
	if app != "" {
		err := startApp(app, exe, addr)
		if err == nil {
			return
		}
		log.Warn("the Studio app didn't start; opening the browser instead", "err", err)
	}
	openLogin(link, log)
}

func openLogin(link string, log *slog.Logger) {
	if err := openBrowser(link); err != nil && !errors.Is(err, errNoDisplay) {
		log.Warn("could not open the browser; open the login link instead", "err", err)
	}
}

// studioRuntime is what Studio needs from the VM runtime: sandbox lifecycles and template
// builds. newRuntime returns microsandbox's, or the e2e build's fake (runtime_e2e.go).
type studioRuntime interface {
	sandboxes.SandboxRuntime
	templatebuild.Runner
}

type gatewayDial = func(ctx context.Context, network, addr string) (net.Conn, error)

// ensureEnvironment creates the first environment on a fresh install.
func ensureEnvironment(ctx context.Context, st *store.Store) error {
	envs, err := st.Environments(ctx)
	if err != nil || len(envs) > 0 {
		return err
	}
	_, err = st.CreateEnvironment(ctx, "Default")
	return err
}
