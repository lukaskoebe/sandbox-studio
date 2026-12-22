package browser

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentcall"
	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/runtime"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// A download is a file the browser saved (docs/browser.md#downloads). The broker lists them
// and copies one into downloads/ of a sandbox's workspace, from the user's Browser page or an
// agent's browser_download_to_workspace. It copies bytes only: a download is never opened,
// run or extracted on the host.

// downloadsFolder is where a copied download goes, under the sandbox's workspace.
const downloadsFolder = "downloads"

// Download is a file a teammate's browser saved, as the Browser page and browser_downloads show it.
type Download struct {
	Session string    `json:"session" doc:"The ephemeral session that saved it; empty for the persistent profile"`
	Name    string    `json:"name"`
	Size    int64     `json:"size"`
	Saved   time.Time `json:"saved"`
}

// Tools are the browser's tools that don't wait for the user to hand back: the download tools,
// browser_downloads and browser_download_to_workspace, and browser_request_control (control.go).
func (s *Service) Tools() []integrations.Tool {
	return []integrations.Tool{
		{Def: agentcall.BrowserDownloadsTool, Handle: s.toolDownloads},
		{Def: agentcall.BrowserDownloadToWorkspaceTool, Handle: s.toolDownloadToWorkspace},
		{Def: agentcall.BrowserRequestControlTool, Handle: s.toolRequestControl},
	}
}

// sessionSlot is a session of a teammate's browser and the guest's slot that holds its downloads.
type sessionSlot struct {
	session string
	slot    int
}

// Downloads lists a teammate's downloads for the Browser page, newest first. A browser that is
// not running has none to show.
func (s *Service) Downloads(ctx context.Context, envID, teammateID string) ([]Download, error) {
	if _, err := s.Store.Teammate(ctx, envID, teammateID); err != nil {
		return nil, err
	}
	sb, status, err := s.VMs.BrowserStatus(ctx, envID, teammateID)
	if err != nil || status != runtime.StatusRunning {
		return []Download{}, nil
	}
	s.mu.Lock()
	st := s.states[teammateID]
	s.mu.Unlock()
	if st == nil || st.env != envID {
		return []Download{}, nil
	}
	return s.listDownloads(ctx, sb.ID, s.sessions(st, nil))
}

// SendDownload copies a download of a teammate's browser into one of the teammate's sandboxes,
// as the user asks on the Browser page.
func (s *Service) SendDownload(ctx context.Context, envID, teammateID, session, name, sandboxID string) (agentproto.UploadReply, error) {
	sb, err := s.Store.LookupSandbox(ctx, sandboxID)
	if err != nil || sb.EnvironmentID != envID || sb.TeammateID != teammateID || sb.Kind != "" {
		return agentproto.UploadReply{}, store.ErrNotFound
	}
	if _, err := s.Store.Teammate(ctx, envID, teammateID); err != nil {
		return agentproto.UploadReply{}, err
	}
	st, err := s.state(envID, teammateID)
	if err != nil {
		return agentproto.UploadReply{}, err
	}
	select {
	case st.run <- struct{}{}:
	case <-ctx.Done():
		return agentproto.UploadReply{}, ctx.Err()
	}
	defer func() { <-st.run }()
	pg, err := s.downloadPage(st, session, nil)
	if err != nil {
		return agentproto.UploadReply{}, err
	}
	return s.copyDownload(ctx, st, pg, sb, name, "user")
}

// sessions lists the sessions of st whose downloads a caller sees: the persistent profile and
// the ephemeral sessions owned by owner (every one when owner is nil).
func (s *Service) sessions(st *state, owner *store.Sandbox) []sessionSlot {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []sessionSlot{{"", 0}}
	for _, pg := range st.eph {
		if !pg.starting && (owner == nil || pg.owner.ID == owner.ID) {
			out = append(out, sessionSlot{pg.id, pg.slot})
		}
	}
	return out
}

// listDownloads lists the downloads of the given sessions of a browser VM, newest first.
func (s *Service) listDownloads(ctx context.Context, vm string, sessions []sessionSlot) ([]Download, error) {
	out := []Download{}
	for _, ss := range sessions {
		list, err := s.Runner.BrowserDownloads(ctx, vm, agentproto.BrowserDownloadsRequest{Ephemeral: ss.slot})
		if err != nil {
			return nil, err
		}
		for _, f := range list.Files {
			out = append(out, Download{Session: ss.session, Name: f.Name, Size: f.Size, Saved: time.Unix(f.Modified, 0).UTC()})
		}
	}
	slices.SortFunc(out, func(a, b Download) int {
		return cmp.Or(b.Saved.Compare(a.Saved), strings.Compare(a.Name, b.Name))
	})
	return out[:min(len(out), agentproto.MaxBrowserDownloads)], nil
}

// downloadWait is how long an open waits for the file its address turned out to be.
var downloadWait = 10 * time.Second

// downloads are the files the call's session saved so far; nil when they can't be listed.
func (c *call) downloads(ctx context.Context) map[Download]bool {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	c.s.mu.Lock()
	of, vm := sessionSlot{c.pg.id, c.pg.slot}, c.st.vm
	c.s.mu.Unlock()
	list, err := c.s.listDownloads(ctx, vm, []sessionSlot{of})
	if err != nil {
		return nil
	}
	out := make(map[Download]bool, len(list))
	for _, d := range list {
		out[d] = true
	}
	return out
}

// newDownload is a file the session saved since it had had, waiting up to wait for one. A nil had,
// which couldn't be listed, finds none.
func (c *call) newDownload(ctx context.Context, had map[Download]bool, wait time.Duration) (Download, bool) {
	if had == nil {
		return Download{}, false
	}
	for end := time.Now().Add(wait); ; {
		var latest Download
		for d := range c.downloads(ctx) {
			if !had[d] && (latest.Name == "" || d.Saved.After(latest.Saved)) {
				latest = d
			}
		}
		if latest.Name != "" || !time.Now().Before(end) {
			return latest, latest.Name != ""
		}
		select {
		case <-ctx.Done():
			return Download{}, false
		case <-time.After(300 * time.Millisecond):
		}
	}
}

// savedNote tells the agent of a file its browser saved.
func savedNote(d Download) string {
	session := ""
	if d.Session != "" {
		session = " --session " + d.Session
	}
	// The site chose the name, and the agent runs the command in its shell.
	name := "'" + strings.ReplaceAll(d.Name, "'", `'\''`) + "'"
	return fmt.Sprintf("The browser saved %q (%d bytes): `studio browser download-to-workspace --name %s%s` copies it into your workspace.", d.Name, d.Size, name, session)
}

// downloadPage is the session a download comes from: the persistent profile for "", else an
// ephemeral session of st that owner may drive (any when owner is nil).
func (s *Service) downloadPage(st *state, session string, owner *store.Sandbox) (*page, error) {
	if session == "" {
		return &st.page, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	pg := st.pageFor(session)
	if pg == nil || (owner != nil && pg.owner.ID != owner.ID) {
		return nil, ErrNoSession
	}
	return pg, nil
}

// copyDownload copies download name of pg's session into downloads/ of sb's workspace, under
// its name or a free one, and logs the copy. The caller holds the teammate's command slot.
func (s *Service) copyDownload(ctx context.Context, st *state, pg *page, sb store.Sandbox, name, actor string) (agentproto.UploadReply, error) {
	s.mu.Lock()
	vm, slot := st.vm, pg.slot
	s.mu.Unlock()
	if vm == "" {
		return agentproto.UploadReply{}, ErrNotLive
	}
	var reply agentproto.UploadReply
	err := s.Runner.BrowserDownload(ctx, vm, agentproto.BrowserDownloadsRequest{Ephemeral: slot, Name: name},
		func(d agentproto.BrowserDownload, body io.Reader) error {
			var err error
			reply, err = s.Runner.Upload(ctx, sb.ID, agentproto.UploadRequest{Dir: downloadsFolder, Name: d.Name, Size: d.Size,
				Conflict: agentproto.ConflictKeep, CreateDir: true}, body)
			return err
		})
	e := entry{actor: actor, sandbox: sb.ID, action: "send download", target: name, outcome: "ok",
		detail: "sent to " + sb.Name + " as " + downloadsFolder + "/" + reply.Name}
	if err != nil {
		e.outcome, e.detail = "failed", err.Error()
	}
	s.record(ctx, st, pg, e)
	return reply, err
}

// callerState is the teammate's browser that a call from sb, as the channel named it, drives.
func (s *Service) callerState(sb store.Sandbox) (*state, error) {
	if sb.Kind != "" || sb.BuildJobID != "" {
		return nil, ErrNoCalls
	}
	if sb.TeammateID == "" {
		return nil, ErrNoTeammate
	}
	return s.state(sb.EnvironmentID, sb.TeammateID)
}

// vmOf is the browser VM of st, once it has been started.
func (s *Service) vmOf(st *state) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return st.vm
}

// toolDownloads answers browser_downloads for the calling sandbox: the persistent profile's
// downloads and those of the ephemeral sessions it opened.
func (s *Service) toolDownloads(ctx context.Context, sb store.Sandbox, params json.RawMessage) (any, error) {
	var in struct{}
	if err := decodeTool(params, &in); err != nil {
		return nil, err
	}
	st, err := s.callerState(sb)
	if err != nil {
		return nil, toolError(err)
	}
	release, err := s.acquire(ctx, st, &st.page)
	if err != nil {
		return nil, toolError(err)
	}
	defer release()
	if err := s.boot(ctx, st); err != nil {
		return nil, integrations.ToolError("the browser could not be started; the user can look at the Browser page in Studio")
	}
	files, err := s.listDownloads(ctx, s.vmOf(st), s.sessions(st, &sb))
	if err != nil {
		return nil, err
	}
	return map[string]any{"downloads": files}, nil
}

// toolDownloadToWorkspace answers browser_download_to_workspace: it copies a download of the
// teammate's browser into downloads/ of the calling sandbox.
func (s *Service) toolDownloadToWorkspace(ctx context.Context, sb store.Sandbox, params json.RawMessage) (any, error) {
	var in struct {
		Name    string `json:"name"`
		Session string `json:"session"`
	}
	if err := decodeTool(params, &in); err != nil {
		return nil, err
	}
	if in.Name == "" {
		return nil, integrations.ToolError("name the download, as `studio browser downloads` lists it")
	}
	if in.Session != "" && !IsEphemeral(in.Session) {
		return nil, toolError(ErrNoSession)
	}
	st, err := s.callerState(sb)
	if err != nil {
		return nil, toolError(err)
	}
	pg, err := s.downloadPage(st, in.Session, &sb)
	if err != nil {
		return nil, toolError(err)
	}
	release, err := s.acquire(ctx, st, pg)
	if err != nil {
		return nil, toolError(err)
	}
	defer release()
	if err := s.boot(ctx, st); err != nil {
		return nil, integrations.ToolError("the browser could not be started; the user can look at the Browser page in Studio")
	}
	// The session may have ended while the call waited for its turn.
	if pg, err = s.downloadPage(st, in.Session, &sb); err != nil {
		return nil, toolError(err)
	}
	if err := s.askToCopy(ctx, st, pg, sb, in.Name); err != nil {
		return nil, toolError(err)
	}
	reply, err := s.copyDownload(ctx, st, pg, sb, in.Name, "agent")
	if err != nil {
		return nil, integrations.ToolError("could not copy %s: %v", in.Name, err)
	}
	return map[string]any{"name": reply.Name, "path": downloadsFolder + "/" + reply.Name, "size": reply.Size}, nil
}

// askToCopy asks the user before an agent copies a download into its workspace. The folder also
// holds what the user saved while driving, which Studio can't tell from the agent's files, so
// every copy asks, and a name that isn't there doesn't.
func (s *Service) askToCopy(ctx context.Context, st *state, pg *page, sb store.Sandbox, name string) error {
	files, err := s.listDownloads(ctx, s.vmOf(st), []sessionSlot{{pg.id, pg.slot}})
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(files, func(d Download) bool { return d.Name == name }) {
		return refuse("could not copy %s: there is no such download; `studio browser downloads` lists them", name)
	}
	c := &call{s: s, st: st, pg: pg, sb: sb}
	url, err := c.currentURL(ctx)
	if err != nil {
		return err
	}
	origin := Origin(url)
	if origin == "" {
		origin = "this browser" // the page moved on from a web page; the card still says what it is
	}
	return c.authorize(ctx, Request{Action: "download", Origin: origin, Role: "file", Label: name}, url, "")
}

// decodeTool reads a tool's arguments strictly: an argument the tool doesn't name is refused.
func decodeTool(params json.RawMessage, v any) error {
	dec := json.NewDecoder(bytes.NewReader(params))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return integrations.ToolError("invalid arguments: %v", err)
	}
	return nil
}

// toolError shows a refusal to the agent as it is.
func toolError(err error) error { return integrations.ToolError("%v", err) }
