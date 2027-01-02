//go:build e2e

package main

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentmem"
	"github.com/lukaskoebe/sandbox-studio/internal/doctor"
	"github.com/lukaskoebe/sandbox-studio/internal/e2e"
	"github.com/lukaskoebe/sandbox-studio/internal/gateway"
	"github.com/lukaskoebe/sandbox-studio/internal/harnessupdates"
	"github.com/lukaskoebe/sandbox-studio/internal/hostlogins"
	"github.com/lukaskoebe/sandbox-studio/internal/imagecache"
	"github.com/lukaskoebe/sandbox-studio/internal/imageref"
	"github.com/lukaskoebe/sandbox-studio/internal/mcp"
	"github.com/lukaskoebe/sandbox-studio/internal/memory"
	"github.com/lukaskoebe/sandbox-studio/internal/npmrelease"
	"github.com/lukaskoebe/sandbox-studio/internal/paths"
	"github.com/lukaskoebe/sandbox-studio/internal/policy"
	"github.com/lukaskoebe/sandbox-studio/internal/remote"
	"github.com/lukaskoebe/sandbox-studio/internal/runtime"
	"github.com/lukaskoebe/sandbox-studio/internal/sandboxes"
	"github.com/lukaskoebe/sandbox-studio/internal/secrets"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/teammates"
)

// The e2e build (`go build -tags e2e`) runs Studio against in-process fakes: no VMs, no
// msb, no guest agent binary and no outbound connections. See internal/e2e.

var fakeRuntime *e2e.Runtime

func installGuestAgent(string, string) error { return nil }

// noVMs is vmHost for the e2e build, which has no microsandbox.
type noVMs struct{}

func hostVMs() vmHost { return noVMs{} }

func (noVMs) names(context.Context) ([]string, error)           { return nil, nil }
func (noVMs) stop(context.Context, string) error                { return nil }
func (noVMs) remove(context.Context, string) error              { return nil }
func (noVMs) removeCheckpoints(context.Context, []string) error { return nil }

// gitByDefault is off: the tests start from the database and move what they are about.
const gitByDefault = false

// disksEvery has the fake guests' disks, which the tests set, show within a second.
const disksEvery = time.Second

// storageEvery has a sandbox whose disks the tests put in msb's old layout show so at once.
const storageEvery = time.Millisecond

func ensureRuntime(context.Context) (*runtime.Upgrade, error) { return nil, nil }

// nestedVirt has the fake host give VMs nested virtualization, which the fake runtime ignores.
func nestedVirt(context.Context) (bool, string) { return true, "" }

func repairMSBDB(context.Context, *slog.Logger) {}

// prepareMSBHome leaves msb's home alone: the e2e build has no msb.
func prepareMSBHome(*slog.Logger) error { return nil }

func runMSBSandboxID([]string) int { return 1 }

func runMSBBackup([]string) int { return 1 }

func keepMSBDBBeforeUpgrade(context.Context, *slog.Logger) {}

// lockMSB takes no lock: the e2e build has no msb, and must not touch the real one's home.
func lockMSB() (func() error, string, error) { return func() error { return nil }, "", nil }

func newRuntime(opts runtime.Options, log *slog.Logger) studioRuntime {
	fakeRuntime = e2e.NewRuntime(opts.Image, log)
	return fakeRuntime
}

// connectedSSH is the tests' stand-in for ssh, which goes nowhere but to this computer. Without
// one there is no ssh.
func connectedSSH() (string, []string) {
	if program := os.Getenv("STUDIO_E2E_SSH"); program != "" {
		return "node", []string{program}
	}
	return "studio-e2e-has-no-ssh", nil
}

// hostProbes leaves out msb, and reports the base image as present: the real checks would
// run msb or reach a registry.
// hostDiskDirs is the data directory alone: the e2e build has no microsandbox home.
func hostDiskDirs(data string) []string { return []string{data} }

// hostDiskFree is what the tests set (PUT /api/e2e/host-disk), else plenty: a CI runner's
// small disk would put a notice on every page, as its memory would a warning.
func hostDiskFree(string) (uint64, error) {
	if free, ok := e2e.HostDiskFree(); ok {
		return free, nil
	}
	return 100 << 30, nil
}

// imageCache is a cache of three images in files, one of them old (e2e.NewImages).
func imageCache(data string) (imagecache.Images, string) {
	dir := filepath.Join(data, "e2e-images")
	return e2e.NewImages(dir), dir
}

// hostMemoryTotal is what the tests set (PUT /api/e2e/host-memory), else plenty: the e2e
// Studio's computers take no memory, and every test would warn of a full one.
func hostMemoryTotal() (uint64, error) {
	if total, ok := e2e.HostMemory(); ok {
		return total, nil
	}
	return 1 << 40, nil
}

// hostMemoryFree is nil: the e2e Studio's computers hold no memory to give back.
func hostMemoryFree() func() (available, total uint64, err error) { return nil }

func hostProbes() doctor.Probes {
	p := doctor.HostProbes()
	p.DiskFree = hostDiskFree
	p.ImageCached = func(context.Context, string) (bool, error) { return true, nil }
	p.ImagePullable = nil
	// The e2e Studio runs no VMs, so the host's memory doesn't matter: a small CI runner's
	// warning would change what the pages show.
	p.Memory = func() (uint64, error) { return 16 << 30, nil }
	return p
}

// storageProbe leaves the question out: the e2e build has no msb.
func storageProbe(func(context.Context) ([]store.Sandbox, error)) func(context.Context) ([]doctor.StorageIssue, error) {
	return nil
}

// leftoversProbe leaves the search out: the e2e build has no msb.
func leftoversProbe(func(context.Context) ([]store.Sandbox, error)) func(context.Context) ([]doctor.LeftoverVM, error) {
	return nil
}

// lostVMsProbe leaves the comparison out: the e2e build has no msb.
func lostVMsProbe(func(context.Context) ([]store.Sandbox, error)) func(context.Context) ([]doctor.LostVM, error) {
	return nil
}

func sandboxEgress(gw *gateway.Gateway) sandboxes.Egress { return e2e.Egress{Gateway: gw} }

// leadUtility is the e2e Studio's model for Lead: one that writes the day from its facts
// without a connection.
func leadUtility(func(store.Provider, string) (agentmem.LLM, agentmem.UtilityModel, error)) func(store.Provider, string) (agentmem.LLM, agentmem.UtilityModel, error) {
	return e2e.LeadModel
}

// viewUtility is the e2e Studio's model for the sentences of MCP calls' cards: one that
// answers from the tool's name without a connection (internal/e2e/mcpview.go).
func viewUtility(func(store.Provider, string) (agentmem.LLM, agentmem.UtilityModel, error)) func(store.Provider, string) (agentmem.LLM, agentmem.UtilityModel, error) {
	return e2e.ViewModel
}

// serveSSH has no VM to serve.
func serveSSH(context.Context, string, runtime.SSHKeys) error {
	return errors.New("the e2e build has no VMs to serve over SSH")
}

// sshUserConfig keeps SSH access away from the user's own ~/.ssh/config.
func sshUserConfig(p paths.Paths) (string, error) {
	return filepath.Join(p.Data, "e2e-home", ".ssh", "config"), nil
}

func upstreamDial() gatewayDial { return e2e.Dial }

// upstreamRoots trust the fake internet's certificates (e2e.Dial).
func upstreamRoots() *x509.CertPool { return e2e.UpstreamRoots() }

// fakeUpstream stands in for the forges; the control API creates its repositories.
var fakeUpstream *e2e.Upstream

// forgeClient sends every forge request of the git remote to the fake upstream, whose bare
// repositories live in the data directory.
func forgeClient(data string) *http.Client {
	fakeUpstream = e2e.NewUpstream(filepath.Join(data, "e2e-upstream"))
	return fakeUpstream.Client()
}

// modelsClient sends the model listings of OpenAI-compatible providers to the fake upstream,
// which answers every /models with the same two models. It follows forgeClient.
func modelsClient() *http.Client { return fakeUpstream.Client() }

// mcpClient sends the calls of the MCP servers Studio owns to the fake upstream, which
// serves an MCP server at every https://mcp.example.test/... URL. It follows forgeClient.
func mcpClient() *http.Client { return fakeUpstream.Client() }

// embedAssets have no llama.cpp to download, so the embedding model never loads and memory
// searches by keywords, as before the model is there. The real assets are llama.cpp and a
// 334 MB model from the internet, and a llama.cpp process per Studio: loaded partway through
// a run, they made the memory tests' timing depend on the host's load. The model's own
// download, never reached, would go to the fake upstream, which hasn't got it. It follows
// forgeClient.
func embedAssets(dir string) memory.Assets {
	return memory.Assets{Dir: dir, Model: memory.ModelAsset, Client: fakeUpstream.Client()}
}

// mcpHold is short, so tests see a call to review queued without waiting 30 s.
const mcpHold = 5 * time.Second

// mcpConnectHold leaves a test time to answer an mcp.connect card in the UI while the call
// waits.
const mcpConnectHold = 30 * time.Second

// heartbeatEvery and reminderEvery are short, so a run or a reminder a test made due
// (POST /api/e2e/environments/{env}/due/...) starts within a second.
const (
	heartbeatEvery = time.Second
	reminderEvery  = time.Second
)

// mcpIndex reads the fake upstream's npm, PyPI and GitHub (internal/e2e/index.go). It follows
// forgeClient.
func mcpIndex() *mcp.Index { return &mcp.Index{HTTPClient: fakeUpstream.Client()} }

// mcpImages resolves images at the fake upstream's registry (internal/e2e/images.go), for one
// architecture, so that a test finds the same on every machine.
func mcpImages() mcp.Images {
	return &imageref.Client{Transport: fakeUpstream.Client().Transport, Arch: "amd64"}
}

// mcpRegistry searches the fake upstream's registry. It follows forgeClient.
func mcpRegistry() *mcp.Registry {
	return &mcp.Registry{BaseURL: "https://" + e2e.RegistryHost, HTTPClient: fakeUpstream.Client()}
}

// mcpTemplates adds the e2e template, which sets up the fake upstream's MCP server.
func mcpTemplates() []mcp.Template { return e2e.MCPTemplates() }

// harnessReleases asks the fake upstream, which stands in for npm too.
func harnessReleases() *npmrelease.Finder {
	return &npmrelease.Finder{Client: fakeUpstream.Client()}
}

// harnessPace looks at the computers all the time and waits for nothing. harnessMode is off until a
// test turns the updates on, as Home would tell of the fake releases in every test.
var harnessPace, harnessMode = harnessupdates.Pace{Every: 500 * time.Millisecond}, harnessupdates.ModeOff

// hostLogins looks in a home of its own in the data directory, which the tests fill: never in
// the home of the user who runs them, and without the CLIs' variables.
func hostLogins(data string) *hostlogins.Finder {
	return &hostlogins.Finder{Home: filepath.Join(data, "e2e-host-home"), Getenv: func(string) string { return "" }}
}

// registerControl serves the control API behind the API's login, like the rest of the API. Its
// requests are decided by the policy, as a sandbox's connections are.
func registerControl(mux *http.ServeMux, st *store.Store, engine *policy.Engine, gw *gateway.Gateway, ra *remote.Server) {
	e2e.AgeRemoteDevice = ra.Devices.Age
	e2e.MoveRemoteWifi = func(ctx context.Context, away bool) {
		moveE2EWifi(away)
		ra.Refresh(ctx)
	}
	e2e.Rejected = func(ctx context.Context, sandboxID, host string, names []string) error {
		sb, err := st.LookupSandbox(ctx, sandboxID)
		if err != nil {
			return err
		}
		gw.Rejected(sb, host, names)
		return nil
	}
	e2e.Recorded = gw.Records.Add
	e2e.SignIn = func(ctx context.Context, envID, teammateID, host string, realm *string, login string, refused bool) error {
		sb, err := st.BrowserSandbox(ctx, envID, teammateID)
		if err != nil {
			return err
		}
		var ask *gateway.BasicAsk
		if realm != nil {
			ask = &gateway.BasicAsk{Realm: *realm, Login: login, Refused: refused}
		}
		gw.SignIn(sb, host, ask)
		return nil
	}
	e2e.ClaudeGuard = func(ctx context.Context, sandboxID, host, body string) (string, error) {
		sb, err := st.LookupSandbox(ctx, sandboxID)
		if err != nil || gw.ClaudeGuard == nil {
			return "", err
		}
		r, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+host+"/upload", strings.NewReader(body))
		if err != nil {
			return "", err
		}
		return gw.ClaudeGuard(r, sb, host), nil
	}
	e2e.Requests = func(ctx context.Context, sandboxID, host string, port int, curated bool, req policy.HTTPRequest) (store.Rule, error) {
		sb, err := st.LookupSandbox(ctx, sandboxID)
		if err != nil {
			return store.Rule{}, err
		}
		return engine.Decide(ctx, policy.Request{EnvironmentID: sb.EnvironmentID, SandboxID: sb.ID, SandboxName: sb.Name,
			Host: host, Port: port, Browser: !curated, Curated: curated, RulesOnly: curated, Deferred: !curated, HTTP: &req})
	}
	e2e.SeedChat = func(ctx context.Context, chatID string, count int, runs bool) error {
		for i := 1; i <= count; i++ {
			turn, err := st.StartChatTurn(ctx, chatID, store.OriginChat, "")
			if err != nil {
				return err
			}
			for _, it := range [][2]string{{"user", fmt.Sprintf("Request %d", i)}, {"agent", fmt.Sprintf("Answer %d", i)}} {
				b := map[string]any{"text": it[1]}
				if runs && it[0] == "user" {
					b["run"] = map[string]any{"taskId": "seeded", "runId": fmt.Sprintf("run-%d", i), "at": time.Now()}
				}
				body, _ := json.Marshal(b)
				if _, err := st.AddChatItem(ctx, store.ChatItem{ChatID: chatID, TurnID: turn.ID, Kind: it[0], Body: body}); err != nil {
					return err
				}
			}
			if _, err := st.EndChatTurn(ctx, chatID, turn.ID, "end_turn", nil); err != nil {
				return err
			}
		}
		return nil
	}
	e2e.LegacyClaude = func(ctx context.Context, envID, name string) (string, error) {
		p, err := st.CreateProvider(ctx, store.Provider{ID: store.NewID(), EnvironmentID: envID, Name: name, Kind: teammates.KindClaudeSubscription}, nil)
		return p.ID, err
	}
	e2e.SetBase = func(ctx context.Context, sandboxID, image, version string) error {
		sb, err := st.LookupSandbox(ctx, sandboxID)
		if err != nil {
			return err
		}
		return st.SetSandboxBase(ctx, sb.EnvironmentID, sb.ID, image, version)
	}
	e2e.Due = func(ctx context.Context, envID, kind, id string) error {
		now := time.Now()
		switch kind {
		case "task":
			return st.SetTaskNextRun(ctx, envID, id, &now)
		case "reminder":
			return st.SetRemindersDue(ctx, envID, strings.Split(id, ","), now) // several due together
		case "checkin": // a teammate's check-ins, due once the last is a day back
			return st.RecordBeat(ctx, store.Beat{EnvironmentID: envID, TeammateID: id, At: now.Add(-24 * time.Hour)})
		}
		return fmt.Errorf("nothing of kind %q comes due", kind)
	}
	fakeRuntime.Upstream = fakeUpstream
	mux.Handle(e2e.ControlPrefix, fakeRuntime.Control())
}

// msbBackuper keeps no copies: the e2e build has no msb.
type msbBackuper struct{}

func (*msbBackuper) Soon() {}

func backupMSBDB(context.Context, *slog.Logger) *msbBackuper { return &msbBackuper{} }

// While the file e2e-keychain-locked is in the data directory, the vault's keychain is locked:
// Studio waits for it (keychain.go) until the test removes the file and retries.
func init() {
	open := openSecrets
	openSecrets = func(ctx context.Context, st *store.Store, data string, log *slog.Logger) (*secrets.Vault, error) {
		if _, err := os.Stat(filepath.Join(data, "e2e-keychain-locked")); err == nil {
			return nil, fmt.Errorf("%w (e2e); unlock it", secrets.ErrKeychainLocked)
		}
		return open(ctx, st, data, log)
	}
	keychainLocked = func() (bool, bool) { return false, false }
	keychainRetryGap = time.Second
}
