//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/gateway"
	"github.com/lukaskoebe/sandbox-studio/internal/policy"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// ControlPrefix is where the control API is served, on Studio's own loopback listener.
const ControlPrefix = "/api/e2e/"

// Requests decides a browser request of a sandbox the way the gateway does (POST
// /api/e2e/requests). Studio sets it: the request needs no browser VM, only the policy.
// ClaudeGuard runs the gateway's format guard on a request of a computer to host with body, as
// if the computer sent it on a connection the gateway terminated: what it was refused with, or "".
var ClaudeGuard func(ctx context.Context, sandboxID, host, body string) (string, error)

var Requests func(ctx context.Context, sandboxID, host string, port int, curated bool, req policy.HTTPRequest) (store.Rule, error)

// Rejected reports a host's 401 to a request of a sandbox's that carried the secrets names, as
// the gateway does (POST /api/e2e/rejected). Studio sets it.
var Rejected func(ctx context.Context, sandboxID, host string, names []string) error

// SignIn reports that a page of a teammate's browser on host asks for Basic credentials, as
// the gateway does, or no longer does when realm is nil (POST /api/e2e/signin). Studio sets it.
var SignIn func(ctx context.Context, envID, teammateID, host string, realm *string, login string, refused bool) error

// Recorded adds a request and its response to a sandbox's recording, as the gateway does for
// one it intercepts (POST /api/e2e/sandboxes/{id}/recorded). It reports false when the
// sandbox's traffic isn't being recorded. Studio sets it.
var Recorded func(sandboxID string, x gateway.Exchange) bool

// SeedChat adds count ended turns to a chat, each a request and its answer, as a long chat
// has (POST /api/e2e/chats/{id}/turns). Studio sets it.
var SeedChat func(ctx context.Context, chatID string, count int, runs bool) error

// Due makes a task's next run (kind "task"), pending reminders ("reminder", IDs joined by
// commas, due at the same moment) or a teammate's check-in ("checkin", inside its window)
// due now (POST /api/e2e/environments/{env}/due/{kind}/{id});
// Studio looks every second in the e2e build.
// Studio sets it.
var Due func(ctx context.Context, envID, kind, id string) error

// LegacyClaude adds a Claude subscription whose sign-in Studio holds, as an older Studio would
// have, straight into the store: the API no longer adds one (POST
// /api/e2e/environments/{env}/legacy-claude). Studio sets it.
var LegacyClaude func(ctx context.Context, envID, name string) (string, error)

// SetBase records the base image a sandbox runs and the release it came with, as an older
// Studio would have (PUT /api/e2e/sandboxes/{id}/base). Studio sets it.
var SetBase func(ctx context.Context, sandboxID, image, version string) error

// AgeRemoteDevice moves a paired device's times back by d, so that its pairing expires (POST
// /api/e2e/remote/devices/{id}/age). Studio sets it.
var AgeRemoteDevice func(ctx context.Context, id string, d time.Duration) error

// MoveRemoteWifi puts remote access's fake Wi-Fi on another network, as a laptop joins a café's
// Wi-Fi, or back home (PUT /api/e2e/remote/wifi). Studio sets it.
var MoveRemoteWifi func(ctx context.Context, away bool)

// hostDiskFree is the free space the tests gave the host's disk (PUT /api/e2e/host-disk); nil
// leaves the real one.
var hostDiskFree atomic.Pointer[uint64]

// hostMemory is the memory the tests gave the host (PUT /api/e2e/host-memory); nil is plenty.
var hostMemory atomic.Pointer[uint64]

// HostMemory is the memory the tests gave the host, for starting computers, if they gave one.
func HostMemory() (uint64, bool) {
	if p := hostMemory.Load(); p != nil {
		return *p, true
	}
	return 0, false
}

// HostDiskFree is the free space the tests gave the host's disk, if they gave one.
func HostDiskFree() (uint64, bool) {
	if p := hostDiskFree.Load(); p != nil {
		return *p, true
	}
	return 0, false
}

// Control returns the control API, which Studio mounts under ControlPrefix on its API mux:
// it gets the same login and Host and Origin checks as the rest of the API. It exists only
// in the e2e build.
//
//	GET  /api/e2e/sandboxes/{id}          the guest's recorded State
//	POST /api/e2e/sandboxes/{id}/connect  {"host": "example.com", "port": 80}: an HTTP request
//	                                    through the gateway, in the background
//	PUT  /api/e2e/sandboxes/{id}/ports    {"ports": [3000], "names": {"3000": "Shop"}}: the listening ports
//	PUT  /api/e2e/sandboxes/{id}/forward  {"port": 7878}: the port is what this machine serves on it
//	PUT  /api/e2e/sandboxes/{id}/disks    {"disks": [{"name": "home", "free": 1, "total": 4}]}: how
//	                                    full its disks are, in bytes; null is plenty of room
//	PUT  /api/e2e/sandboxes/{id}/tools    {"tools": {"harnesses": [...], "mise": [...]}, "old": false}:
//	                                    what it has installed (null is a few tools); old answers
//	                                    as a guest from before the tools streams
//	PUT  /api/e2e/sandboxes/{id}/terminals/{name} {"command": "npm", "foreground": ["npm run dev"],
//	                                    "path", "harness", "paneTitle", "idle": 3}: what runs in a terminal
//	                                    session, which it creates if needed
//	PUT  /api/e2e/sandboxes/{id}/images   {"on": false}: the chat agents it starts from now on
//	                                    take no images
//	PUT  /api/e2e/sandboxes/{id}/quiet    {"on": true, "context": 0}: the chat agents it starts from
//	                                    now on answer each prompt in a line, without a tool call;
//	                                    with context, each answer says that many tokens of
//	                                    ACPContextSize are in use; with fail, each agent's first
//	                                    prompt fails with that error; with pause, each turn
//	                                    runs that many milliseconds first
//	PUT  /api/e2e/sandboxes/{id}/asks     {"on": true}: the chat agents it starts from now on
//	                                    ask a question in each turn (acpAskingTurns)
//	POST /api/e2e/environments/{env}/due/{kind}/{id} a task's next run (task) or pending
//	                                    reminders (reminder, IDs joined by commas) come due now
//	POST /api/e2e/sandboxes/{id}/calls    {"method": "browser_click", "params": {"ref": "e4"}, "wait": false,
//	                                    "chat": ""}: a call to Studio from the sandbox, as
//	                                    `studio-agent mcp` makes for a tool; chat names the chat
//	                                    whose agent made it, as a guest tells it. With wait it answers with the Call once Studio
//	                                    has; without, at once with 202, the call going on in the
//	                                    background and its outcome in the guest's State
//	GET  /api/e2e/sandboxes/{id}/calls/{n} one call and its outcome
//	POST /api/e2e/sandboxes/{id}/mcp      {"slug": "tracker", "tool": "search", "arguments": {}, "wait": false}:
//	                                    a call to https://mcp.studio.internal/<slug> through the
//	                                    gateway, as a harness makes to an MCP server Studio owns;
//	                                    no tool lists the tools. wait as for calls
//	GET  /api/e2e/sandboxes/{id}/mcp/{n}  one MCP call and its outcome
//	GET  /api/e2e/mcp/{slug}/broker       the broker VM of the MCP server slug: its sandboxId and
//	                                    its guest's state, as for a sandbox
//	PUT  /api/e2e/mcp                     {"description": "…"}: the fake upstream MCP server's
//	                                    create_issue gets that description; "" the first one
//	GET  /api/e2e/mcp/chat/calls          the calls the fake chat server answered: tool and
//	                                    arguments, oldest first
//	POST /api/e2e/oauth/authorize         {"url": "https://auth.example.test/authorize?…"}: the
//	                                    fake authorization server's answer to a sign-in,
//	                                    {"location": "…"}, where it sends the browser back
//	PUT  /api/e2e/oauth                   {"expire": true}: every token it issued so far stops
//	                                    working, refresh tokens too; answers {"issued", "refused"}
//	GET  /api/e2e/teammates/{id}/browser  the State of the teammate's browser VM's guest, with its
//	                                    fake browser's sessions and live-view input
//	POST /api/e2e/sandboxes/{id}/push     a Push: the guest clones through the gateway, commits one
//	                                    file (after any earlier ones) and pushes; answers with
//	                                    Pushed once git is done
//	POST /api/e2e/requests                {"sandboxId", "host", "port", "method", "path", "navigation",
//	                                    "site", "curated", "preflight", "override"}: decides one browser
//	                                    request, as the gateway would, or with curated a sandbox's
//	                                    request on a connection the curated list allowed, and answers
//	                                    with the outcome once it is decided
//	POST /api/e2e/rejected                {"sandboxId", "host", "names"}: a 401 to a request that
//	                                    carried those secrets, as the gateway reports it
//	PUT  /api/e2e/upstream/{repo...}      (re)creates the upstream bare repository <host>/<path> with
//	                                    one commit on main, and lists its branches
//	GET  /api/e2e/upstream/{repo...}      the upstream repository's branches
//	GET  /api/e2e/reviews                 the reviews posted to the upstream's pull requests
//	GET  /api/e2e/pulls                   the pull requests opened on the upstream
//	PUT  /api/e2e/pull                    {"repo": "<host>/acme/web", "head": "…", "checks": "failure"}:
//	                                      a PullState: pull request 1 of the repository from now on
//	POST /api/e2e/chats/{id}/turns        {"count": 45}: ended turns "Request n" and "Answer n"
//	                                    added to the chat, straight into the store; with
//	                                    "runs": true its requests are a schedule's
//	POST /api/e2e/environments/{env}/legacy-claude {"name": "Max"}: a Claude subscription whose
//	                                    sign-in Studio holds, as an older Studio added them,
//	                                    straight into the store; answers {"id"}
//	PUT  /api/e2e/sandboxes/{id}/base     {"image": "…:v0.7.0", "version": "v0.7.0"}: the base
//	                                    image the sandbox's VM was made from, straight into the store
//	PUT  /api/e2e/sandboxes/{id}/layout   {"old": true}: its disks in microsandbox's layout from
//	                                    before 0.7.12, as macOS has them until Move disks
//	POST /api/e2e/remote/devices/{id}/age {"days": 15}: the paired device's pairing, last visit
//	                                    and last sign-in that much earlier, in memory
//	PUT  /api/e2e/remote/wifi             {"away": true}: the fake Wi-Fi on another network,
//	                                    127.0.1.2/24; false brings it home to 127.0.0.2/24
//	GET  /api/e2e/next-sw.js?entry=…      the web app's service worker as the next version's,
//	                                    without the page's script entry (nextworker.go)
//	POST /api/e2e/remote/own-cert         {"dir", "names", "days"}: a certificate and key file for
//	                                    names, as tailscale cert writes them (owncert.go)
//	PUT  /api/e2e/host-disk               {"free": 3221225472}: the bytes free on the host's disk, as
//	                                    the host disk watch and the doctor see it; null is plenty
//	PUT  /api/e2e/host-memory             {"total": 8589934592}: the host's memory in bytes, as starting a
//	                                    computer and the doctor's Computers' memory see it; null is plenty
func (r *Runtime) Control() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/e2e/next-sw.js", serveNextWorker)
	mux.HandleFunc("POST /api/e2e/remote/own-cert", serveOwnCert)
	mux.HandleFunc("POST /api/e2e/remote/devices/{id}/age", func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			Days int `json:"days"`
		}
		if err := json.NewDecoder(io.LimitReader(req.Body, 4096)).Decode(&body); err != nil || body.Days < 1 || body.Days > 1000 {
			http.Error(w, "want {days}, 1 to 1000", http.StatusBadRequest)
			return
		}
		if AgeRemoteDevice == nil {
			http.Error(w, "no remote access", http.StatusNotFound)
			return
		}
		if err := AgeRemoteDevice(req.Context(), req.PathValue("id"), time.Duration(body.Days)*24*time.Hour); err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("PUT /api/e2e/host-memory", func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			Total *uint64 `json:"total"`
		}
		if err := json.NewDecoder(io.LimitReader(req.Body, 4096)).Decode(&body); err != nil {
			http.Error(w, "want {total}", http.StatusBadRequest)
			return
		}
		hostMemory.Store(body.Total)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("PUT /api/e2e/host-disk", func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			Free *uint64 `json:"free"`
		}
		if err := json.NewDecoder(io.LimitReader(req.Body, 4096)).Decode(&body); err != nil {
			http.Error(w, "want {free}", http.StatusBadRequest)
			return
		}
		hostDiskFree.Store(body.Free)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("PUT /api/e2e/remote/wifi", func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			Away bool `json:"away"`
		}
		if err := json.NewDecoder(io.LimitReader(req.Body, 4096)).Decode(&body); err != nil {
			http.Error(w, "want {away}", http.StatusBadRequest)
			return
		}
		if MoveRemoteWifi == nil {
			http.Error(w, "no remote access", http.StatusNotFound)
			return
		}
		MoveRemoteWifi(req.Context(), body.Away)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("PUT /api/e2e/sandboxes/{id}/layout", func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			Old bool `json:"old"`
		}
		if err := json.NewDecoder(io.LimitReader(req.Body, 4096)).Decode(&body); err != nil {
			http.Error(w, "want {old}", http.StatusBadRequest)
			return
		}
		if err := r.setOldLayout(req.PathValue("id"), body.Old); err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("PUT /api/e2e/sandboxes/{id}/resolver", func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			Old bool `json:"old"`
		}
		if err := json.NewDecoder(io.LimitReader(req.Body, 4096)).Decode(&body); err != nil {
			http.Error(w, "want {old}", http.StatusBadRequest)
			return
		}
		if err := r.setOldResolver(req.PathValue("id"), body.Old); err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /api/e2e/chats/{id}/turns", func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			Count int  `json:"count"`
			Runs  bool `json:"runs"`
		}
		if err := json.NewDecoder(io.LimitReader(req.Body, 4096)).Decode(&body); err != nil || body.Count < 1 || body.Count > 500 {
			http.Error(w, "want {count}, 1 to 500", http.StatusBadRequest)
			return
		}
		if err := SeedChat(req.Context(), req.PathValue("id"), body.Count, body.Runs); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /api/e2e/environments/{env}/due/{kind}/{id}", func(w http.ResponseWriter, req *http.Request) {
		if err := Due(req.Context(), req.PathValue("env"), req.PathValue("kind"), req.PathValue("id")); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /api/e2e/environments/{env}/legacy-claude", func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			Name string `json:"name"`
		}
		if err := json.NewDecoder(io.LimitReader(req.Body, 4096)).Decode(&body); err != nil || body.Name == "" || LegacyClaude == nil {
			http.Error(w, "want {name}", http.StatusBadRequest)
			return
		}
		id, err := LegacyClaude(req.Context(), req.PathValue("env"), body.Name)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]string{"id": id})
	})
	mux.HandleFunc("PUT /api/e2e/sandboxes/{id}/base", func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			Image   string `json:"image"`
			Version string `json:"version"`
		}
		if err := json.NewDecoder(io.LimitReader(req.Body, 4096)).Decode(&body); err != nil || body.Image == "" {
			http.Error(w, "want {image, version}", http.StatusBadRequest)
			return
		}
		if err := SetBase(req.Context(), req.PathValue("id"), body.Image, body.Version); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /api/e2e/sandboxes/{id}/push", func(w http.ResponseWriter, req *http.Request) {
		g, ok := r.Guest(req.PathValue("id"))
		if !ok {
			http.NotFound(w, req)
			return
		}
		var p Push
		if err := json.NewDecoder(io.LimitReader(req.Body, 1<<20)).Decode(&p); err != nil || p.URL == "" || (p.File == "" || p.Message == "") && p.Tag == "" {
			http.Error(w, "want {url, branch, file, content, message} or {url, tag}", http.StatusBadRequest)
			return
		}
		writeJSON(w, http.StatusOK, g.Push(req.Context(), p))
	})
	upstream := func(w http.ResponseWriter, req *http.Request, list func(string) ([]Branch, error)) {
		if r.Upstream == nil {
			http.Error(w, "no upstream", http.StatusNotImplemented)
			return
		}
		branches, err := list(req.PathValue("repo"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		writeJSON(w, http.StatusOK, struct {
			Branches []Branch `json:"branches"`
		}{branches})
	}
	mux.HandleFunc("PUT /api/e2e/upstream/{repo...}", func(w http.ResponseWriter, req *http.Request) {
		upstream(w, req, r.Upstream.Create)
	})
	mux.HandleFunc("GET /api/e2e/upstream/{repo...}", func(w http.ResponseWriter, req *http.Request) {
		upstream(w, req, r.Upstream.Branches)
	})
	mux.HandleFunc("GET /api/e2e/reviews", func(w http.ResponseWriter, req *http.Request) {
		if r.Upstream == nil {
			http.Error(w, "no upstream", http.StatusNotImplemented)
			return
		}
		writeJSON(w, http.StatusOK, r.Upstream.Reviews())
	})
	mux.HandleFunc("PUT /api/e2e/pull", func(w http.ResponseWriter, req *http.Request) {
		var s PullState
		if err := json.NewDecoder(io.LimitReader(req.Body, 1<<20)).Decode(&s); err != nil || s.Repo == "" || r.Upstream == nil {
			http.Error(w, "want {repo, head, checks, conflict, file}", http.StatusBadRequest)
			return
		}
		r.Upstream.SetPull(s)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /api/e2e/pulls", func(w http.ResponseWriter, req *http.Request) {
		if r.Upstream == nil {
			http.Error(w, "no upstream", http.StatusNotImplemented)
			return
		}
		writeJSON(w, http.StatusOK, r.Upstream.Pulls())
	})
	mux.HandleFunc("GET /api/e2e/sandboxes/{id}", func(w http.ResponseWriter, req *http.Request) {
		g, ok := r.Guest(req.PathValue("id"))
		if !ok {
			http.NotFound(w, req)
			return
		}
		writeJSON(w, http.StatusOK, g.State())
	})
	mux.HandleFunc("POST /api/e2e/sandboxes/{id}/connect", func(w http.ResponseWriter, req *http.Request) {
		g, ok := r.Guest(req.PathValue("id"))
		if !ok {
			http.NotFound(w, req)
			return
		}
		var body struct {
			Host string `json:"host"`
			Port int    `json:"port"`
		}
		if err := json.NewDecoder(io.LimitReader(req.Body, 4096)).Decode(&body); err != nil || body.Host == "" {
			http.Error(w, "want {host, port}", http.StatusBadRequest)
			return
		}
		if body.Port == 0 {
			body.Port = 80
		}
		g.Connect(body.Host, body.Port)
		writeJSON(w, http.StatusAccepted, struct{}{})
	})
	mux.HandleFunc("POST /api/e2e/requests", func(w http.ResponseWriter, req *http.Request) {
		if Requests == nil {
			http.Error(w, "no policy to decide with", http.StatusNotImplemented)
			return
		}
		var body struct {
			SandboxID  string `json:"sandboxId"`
			Host       string `json:"host"`
			Port       int    `json:"port"`
			Method     string `json:"method"`
			Path       string `json:"path"`
			Navigation bool   `json:"navigation"`
			Site       string `json:"site"`
			Curated    bool   `json:"curated"`
			Preflight  string `json:"preflight"` // the method an OPTIONS asks about
			Override   bool   `json:"override"`  // the headers name another method
		}
		if err := json.NewDecoder(io.LimitReader(req.Body, 4096)).Decode(&body); err != nil || body.SandboxID == "" || body.Host == "" {
			http.Error(w, "want {sandboxId, host, port, method, path, navigation, site, curated, preflight, override}", http.StatusBadRequest)
			return
		}
		rq := policy.HTTPRequest{Method: body.Method, Path: body.Path, Navigation: body.Navigation, Site: body.Site, Preflight: body.Preflight, Override: body.Override}
		rule, err := Requests(req.Context(), body.SandboxID, body.Host, body.Port, body.Curated, rq)
		outcome := "allowed"
		switch {
		case errors.Is(err, policy.ErrDenied), errors.Is(err, policy.ErrDismissed), err == nil && rule.Action == store.ActionDeny:
			outcome = "denied"
		case err != nil:
			outcome = "failed: " + err.Error()
		}
		writeJSON(w, http.StatusOK, struct {
			Outcome string `json:"outcome"`
		}{outcome})
	})
	mux.HandleFunc("POST /api/e2e/rejected", func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			SandboxID string   `json:"sandboxId"`
			Host      string   `json:"host"`
			Names     []string `json:"names"`
		}
		if err := json.NewDecoder(io.LimitReader(req.Body, 4096)).Decode(&body); err != nil || body.SandboxID == "" || body.Host == "" || len(body.Names) == 0 {
			http.Error(w, "want {sandboxId, host, names}", http.StatusBadRequest)
			return
		}
		if err := Rejected(req.Context(), body.SandboxID, body.Host, body.Names); err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		writeJSON(w, http.StatusAccepted, struct{}{})
	})
	mux.HandleFunc("POST /api/e2e/signin", func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			EnvironmentID string  `json:"environmentId"`
			TeammateID    string  `json:"teammateId"`
			Host          string  `json:"host"`
			Realm         *string `json:"realm"`
			Login         string  `json:"login"`
			Refused       bool    `json:"refused"`
		}
		if err := json.NewDecoder(io.LimitReader(req.Body, 4096)).Decode(&body); err != nil || body.EnvironmentID == "" || body.TeammateID == "" || body.Host == "" {
			http.Error(w, "want {environmentId, teammateId, host, realm?, login?, refused?}", http.StatusBadRequest)
			return
		}
		if err := SignIn(req.Context(), body.EnvironmentID, body.TeammateID, body.Host, body.Realm, body.Login, body.Refused); err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		writeJSON(w, http.StatusAccepted, struct{}{})
	})
	mux.HandleFunc("POST /api/e2e/sandboxes/{id}/recorded", func(w http.ResponseWriter, req *http.Request) {
		var x gateway.Exchange
		if err := json.NewDecoder(io.LimitReader(req.Body, 1<<20)).Decode(&x); err != nil || x.Method == "" || x.URL == "" {
			http.Error(w, "want an exchange: {method, url, status, requestHeaders, responseBody, …}", http.StatusBadRequest)
			return
		}
		if !Recorded(req.PathValue("id"), x) {
			http.Error(w, "the sandbox's traffic isn't being recorded", http.StatusConflict)
			return
		}
		writeJSON(w, http.StatusAccepted, struct{}{})
	})
	mux.HandleFunc("POST /api/e2e/sandboxes/{id}/calls", func(w http.ResponseWriter, req *http.Request) {
		g, ok := r.Guest(req.PathValue("id"))
		if !ok {
			http.NotFound(w, req)
			return
		}
		var body struct {
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
			Wait   bool            `json:"wait"`
			Chat   string          `json:"chat"`
		}
		if err := json.NewDecoder(io.LimitReader(req.Body, 64<<10)).Decode(&body); err != nil || body.Method == "" {
			http.Error(w, "want {method, params, wait}", http.StatusBadRequest)
			return
		}
		id, done := g.Call(body.Method, body.Params, body.Chat)
		status := http.StatusAccepted
		if body.Wait {
			select {
			case <-done:
				status = http.StatusOK
			case <-req.Context().Done():
				return
			}
		}
		c, _ := g.CallState(id)
		writeJSON(w, status, c)
	})
	mux.HandleFunc("GET /api/e2e/sandboxes/{id}/calls/{n}", func(w http.ResponseWriter, req *http.Request) {
		g, ok := r.Guest(req.PathValue("id"))
		if !ok {
			http.NotFound(w, req)
			return
		}
		n, err := strconv.Atoi(req.PathValue("n"))
		c, ok := g.CallState(n)
		if err != nil || !ok {
			http.NotFound(w, req)
			return
		}
		writeJSON(w, http.StatusOK, c)
	})
	mux.HandleFunc("POST /api/e2e/sandboxes/{id}/mcp", func(w http.ResponseWriter, req *http.Request) {
		g, ok := r.Guest(req.PathValue("id"))
		if !ok {
			http.NotFound(w, req)
			return
		}
		var body struct {
			Slug      string          `json:"slug"`
			Tool      string          `json:"tool"`
			Arguments json.RawMessage `json:"arguments"`
			Wait      bool            `json:"wait"`
		}
		if err := json.NewDecoder(io.LimitReader(req.Body, 64<<10)).Decode(&body); err != nil || body.Slug == "" {
			http.Error(w, "want {slug, tool, arguments, wait}", http.StatusBadRequest)
			return
		}
		id, done := g.MCP(body.Slug, body.Tool, body.Arguments)
		status := http.StatusAccepted
		if body.Wait {
			select {
			case <-done:
				status = http.StatusOK
			case <-req.Context().Done():
				return
			}
		}
		c, _ := g.MCPState(id)
		writeJSON(w, status, c)
	})
	mux.HandleFunc("GET /api/e2e/sandboxes/{id}/mcp/{n}", func(w http.ResponseWriter, req *http.Request) {
		g, ok := r.Guest(req.PathValue("id"))
		if !ok {
			http.NotFound(w, req)
			return
		}
		n, err := strconv.Atoi(req.PathValue("n"))
		c, ok := g.MCPState(n)
		if err != nil || !ok {
			http.NotFound(w, req)
			return
		}
		writeJSON(w, http.StatusOK, c)
	})
	// The broker VM of an MCP server, by its slug: its sandbox ID and its guest's state.
	mux.HandleFunc("GET /api/e2e/mcp/{slug}/broker", func(w http.ResponseWriter, req *http.Request) {
		id, g, ok := r.BrokerGuest(req.PathValue("slug"))
		if !ok {
			http.NotFound(w, req)
			return
		}
		writeJSON(w, http.StatusOK, struct {
			SandboxID string `json:"sandboxId"`
			State
		}{id, g.State()})
	})
	mux.HandleFunc("PUT /api/e2e/mcp/fail", serveMCPFail)
	mux.HandleFunc("PUT /api/e2e/mcp/image", serveMoveImage)
	mux.HandleFunc("GET /api/e2e/mcp/chat/calls", func(w http.ResponseWriter, req *http.Request) {
		if r.Upstream == nil {
			http.Error(w, "no upstream", http.StatusNotImplemented)
			return
		}
		writeJSON(w, http.StatusOK, r.Upstream.ChatCalls())
	})
	mux.HandleFunc("PUT /api/e2e/mcp", func(w http.ResponseWriter, req *http.Request) {
		if r.Upstream == nil {
			http.Error(w, "no upstream", http.StatusNotImplemented)
			return
		}
		var body struct {
			Description string `json:"description"`
		}
		if err := json.NewDecoder(io.LimitReader(req.Body, 4096)).Decode(&body); err != nil {
			http.Error(w, "want {description}", http.StatusBadRequest)
			return
		}
		r.Upstream.SetMCPDescription(body.Description)
		writeJSON(w, http.StatusOK, struct{}{})
	})
	mux.HandleFunc("POST /api/e2e/oauth/authorize", func(w http.ResponseWriter, req *http.Request) {
		if r.Upstream == nil {
			http.Error(w, "no upstream", http.StatusNotImplemented)
			return
		}
		var body struct {
			URL string `json:"url"`
		}
		if err := json.NewDecoder(io.LimitReader(req.Body, 16<<10)).Decode(&body); err != nil {
			http.Error(w, "want {url}", http.StatusBadRequest)
			return
		}
		location, err := r.Upstream.Authorize(body.URL)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"location": location})
	})
	mux.HandleFunc("PUT /api/e2e/oauth", func(w http.ResponseWriter, req *http.Request) {
		if r.Upstream == nil {
			http.Error(w, "no upstream", http.StatusNotImplemented)
			return
		}
		var body struct {
			Expire bool `json:"expire"`
		}
		if err := json.NewDecoder(io.LimitReader(req.Body, 4096)).Decode(&body); err != nil {
			http.Error(w, "want {expire}", http.StatusBadRequest)
			return
		}
		if body.Expire {
			r.Upstream.ExpireLogins()
		}
		issued, refused := r.Upstream.OAuthStats()
		writeJSON(w, http.StatusOK, map[string]int{"issued": issued, "refused": refused})
	})
	mux.HandleFunc("GET /api/e2e/teammates/{id}/browser", func(w http.ResponseWriter, req *http.Request) {
		g, ok := r.BrowserGuest(req.PathValue("id"))
		if !ok {
			http.NotFound(w, req)
			return
		}
		writeJSON(w, http.StatusOK, g.State())
	})
	// The computer's repository gets linked worktrees, which Changes lists under it (files.go).
	mux.HandleFunc("POST /api/e2e/sandboxes/{id}/worktrees", func(w http.ResponseWriter, req *http.Request) {
		g, ok := r.Guest(req.PathValue("id"))
		if !ok {
			http.NotFound(w, req)
			return
		}
		g.AddWorktrees()
		w.WriteHeader(http.StatusNoContent)
	})
	// A job ends by itself, or writes more (jobs.go).
	mux.HandleFunc("POST /api/e2e/sandboxes/{id}/jobs/{name}", func(w http.ResponseWriter, req *http.Request) {
		g, ok := r.Guest(req.PathValue("id"))
		if !ok {
			http.NotFound(w, req)
			return
		}
		var body struct {
			Output string `json:"output"`
			Exit   *int   `json:"exit"`
		}
		if err := json.NewDecoder(io.LimitReader(req.Body, 64<<10)).Decode(&body); err != nil {
			http.Error(w, "want {output, exit}", http.StatusBadRequest)
			return
		}
		var err error
		if body.Exit != nil {
			err = g.ExitJob(req.PathValue("name"), *body.Exit, body.Output)
		} else {
			err = g.WriteJob(req.PathValue("name"), body.Output)
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	// What a background task of a chat's harness has written so far (jobs.go).
	mux.HandleFunc("POST /api/e2e/sandboxes/{id}/tasks/{task}", func(w http.ResponseWriter, req *http.Request) {
		g, ok := r.Guest(req.PathValue("id"))
		if !ok {
			http.NotFound(w, req)
			return
		}
		var body agentproto.TaskLog
		if err := json.NewDecoder(io.LimitReader(req.Body, 64<<10)).Decode(&body); err != nil {
			http.Error(w, "want {output, subagent, cut}", http.StatusBadRequest)
			return
		}
		g.SetTask(req.PathValue("task"), body)
		w.WriteHeader(http.StatusNoContent)
	})
	// A chat's scripted agent sends a session update on its own, such as a background task's.
	mux.HandleFunc("POST /api/e2e/sandboxes/{id}/acp/{chat}/update", func(w http.ResponseWriter, req *http.Request) {
		g, ok := r.Guest(req.PathValue("id"))
		if !ok {
			http.NotFound(w, req)
			return
		}
		raw, err := io.ReadAll(io.LimitReader(req.Body, 64<<10))
		if err != nil || !json.Valid(raw) {
			http.Error(w, "want a session update", http.StatusBadRequest)
			return
		}
		if err := g.NotifyACP(req.PathValue("chat"), raw); err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("PUT /api/e2e/sandboxes/{id}/ports", func(w http.ResponseWriter, req *http.Request) {
		g, ok := r.Guest(req.PathValue("id"))
		if !ok {
			http.NotFound(w, req)
			return
		}
		var body struct {
			Ports []int          `json:"ports"`
			Names map[int]string `json:"names"`
		}
		if err := json.NewDecoder(io.LimitReader(req.Body, 4096)).Decode(&body); err != nil {
			http.Error(w, "want {ports}", http.StatusBadRequest)
			return
		}
		g.SetPorts(body.Ports)
		g.SetPortNames(body.Names)
		writeJSON(w, http.StatusOK, g.State())
	})
	mux.HandleFunc("PUT /api/e2e/sandboxes/{id}/forward", func(w http.ResponseWriter, req *http.Request) {
		g, ok := r.Guest(req.PathValue("id"))
		if !ok {
			http.NotFound(w, req)
			return
		}
		var body struct {
			Port int `json:"port"`
		}
		if err := json.NewDecoder(io.LimitReader(req.Body, 4096)).Decode(&body); err != nil || body.Port == 0 {
			http.Error(w, "want {port}", http.StatusBadRequest)
			return
		}
		g.Forward(body.Port, net.JoinHostPort("127.0.0.1", strconv.Itoa(body.Port)))
		writeJSON(w, http.StatusOK, g.State())
	})
	mux.HandleFunc("PUT /api/e2e/sandboxes/{id}/tools", func(w http.ResponseWriter, req *http.Request) {
		g, ok := r.Guest(req.PathValue("id"))
		if !ok {
			http.NotFound(w, req)
			return
		}
		var body struct {
			Tools *agentproto.Tools `json:"tools"`
			Old   bool              `json:"old"`
		}
		if err := json.NewDecoder(io.LimitReader(req.Body, 1<<20)).Decode(&body); err != nil {
			http.Error(w, "want {tools, old}", http.StatusBadRequest)
			return
		}
		g.SetTools(body.Tools, body.Old)
		writeJSON(w, http.StatusOK, g.State())
	})
	mux.HandleFunc("PUT /api/e2e/sandboxes/{id}/disks", func(w http.ResponseWriter, req *http.Request) {
		g, ok := r.Guest(req.PathValue("id"))
		if !ok {
			http.NotFound(w, req)
			return
		}
		var body struct {
			Disks []agentproto.Disk `json:"disks"`
		}
		if err := json.NewDecoder(io.LimitReader(req.Body, 4096)).Decode(&body); err != nil {
			http.Error(w, "want {disks}", http.StatusBadRequest)
			return
		}
		g.SetDisks(body.Disks)
		writeJSON(w, http.StatusOK, g.State())
	})
	mux.HandleFunc("PUT /api/e2e/sandboxes/{id}/terminals/{name}", func(w http.ResponseWriter, req *http.Request) {
		g, ok := r.Guest(req.PathValue("id"))
		if !ok {
			http.NotFound(w, req)
			return
		}
		var body TerminalWork
		if err := json.NewDecoder(io.LimitReader(req.Body, 4096)).Decode(&body); err != nil || body.Command == "" {
			http.Error(w, "want {command, foreground, path, harness, paneTitle, idle}", http.StatusBadRequest)
			return
		}
		g.SetTerminal(req.PathValue("name"), body)
		writeJSON(w, http.StatusOK, g.State())
	})
	mux.HandleFunc("PUT /api/e2e/sandboxes/{id}/claude-auth", func(w http.ResponseWriter, req *http.Request) {
		g, ok := r.Guest(req.PathValue("id"))
		if !ok {
			http.NotFound(w, req)
			return
		}
		var body struct {
			SignedIn bool   `json:"signedIn"`
			Ends     string `json:"ends"`
		}
		if err := json.NewDecoder(io.LimitReader(req.Body, 4096)).Decode(&body); err != nil {
			http.Error(w, "want {signedIn, ends}", http.StatusBadRequest)
			return
		}
		g.SetClaudeAuth(body.SignedIn, body.Ends)
		logouts, forks := g.ClaudeLogouts()
		writeJSON(w, http.StatusOK, map[string]int{"logouts": logouts, "forkSignOuts": forks})
	})
	mux.HandleFunc("POST /api/e2e/sandboxes/{id}/claude-guard", func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			Host string `json:"host"`
			Body string `json:"body"`
		}
		if err := json.NewDecoder(io.LimitReader(req.Body, 1<<16)).Decode(&body); err != nil || body.Host == "" || ClaudeGuard == nil {
			http.Error(w, "want {host, body}", http.StatusBadRequest)
			return
		}
		refused, err := ClaudeGuard(req.Context(), req.PathValue("id"), body.Host, body.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"refused": refused})
	})
	mux.HandleFunc("GET /api/e2e/sandboxes/{id}/claude-auth", func(w http.ResponseWriter, req *http.Request) {
		g, ok := r.Guest(req.PathValue("id"))
		if !ok {
			http.NotFound(w, req)
			return
		}
		logouts, forks := g.ClaudeLogouts()
		writeJSON(w, http.StatusOK, map[string]int{"logouts": logouts, "forkSignOuts": forks})
	})
	mux.HandleFunc("PUT /api/e2e/sandboxes/{id}/images", func(w http.ResponseWriter, req *http.Request) {
		g, ok := r.Guest(req.PathValue("id"))
		if !ok {
			http.NotFound(w, req)
			return
		}
		var body struct {
			On bool `json:"on"`
		}
		if err := json.NewDecoder(io.LimitReader(req.Body, 4096)).Decode(&body); err != nil {
			http.Error(w, "want {on}", http.StatusBadRequest)
			return
		}
		g.SetImages(body.On)
		writeJSON(w, http.StatusOK, g.State())
	})
	mux.HandleFunc("PUT /api/e2e/sandboxes/{id}/quiet", func(w http.ResponseWriter, req *http.Request) {
		g, ok := r.Guest(req.PathValue("id"))
		if !ok {
			http.NotFound(w, req)
			return
		}
		var body struct {
			On      bool   `json:"on"`
			Context int64  `json:"context"`
			Fail    string `json:"fail"`
			Pause   int    `json:"pause"`
		}
		if err := json.NewDecoder(io.LimitReader(req.Body, 4096)).Decode(&body); err != nil {
			http.Error(w, "want {on, context, fail, pause}", http.StatusBadRequest)
			return
		}
		g.SetQuiet(body.On, body.Context, body.Fail, time.Duration(body.Pause)*time.Millisecond)
		writeJSON(w, http.StatusOK, g.State())
	})
	mux.HandleFunc("PUT /api/e2e/sandboxes/{id}/asks", func(w http.ResponseWriter, req *http.Request) {
		g, ok := r.Guest(req.PathValue("id"))
		if !ok {
			http.NotFound(w, req)
			return
		}
		var body struct {
			On bool `json:"on"`
		}
		if err := json.NewDecoder(io.LimitReader(req.Body, 4096)).Decode(&body); err != nil {
			http.Error(w, "want {on}", http.StatusBadRequest)
			return
		}
		g.SetAsks(body.On)
		writeJSON(w, http.StatusOK, g.State())
	})
	return mux
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}
