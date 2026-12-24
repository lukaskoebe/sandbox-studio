package sandboxes

import (
	"context"
	"encoding/json"
	"path"
	"regexp"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agenthook"
	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// TerminalPicture is a picture of the conversation in a terminal.
type TerminalPicture struct {
	Path string    `json:"path" doc:"Where the file is on the computer. It stays there: GET …/files/raw serves it"`
	How  string    `json:"how" enum:"pasted,read,made" doc:"pasted: the user put it in a prompt; read: the agent looked at it; made: a tool call wrote it, such as a screenshot"`
	N    int       `json:"n,omitempty" doc:"Its number in the prompt: 1 for [Image #1]"`
	At   time.Time `json:"at"`
}

var terminalName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// CallHandler answers a guest's call, as agentchan.Hub.OnCall routes it.
type CallHandler = func(ctx context.Context, sandbox, method string, params json.RawMessage) (any, error)

// RoutePictures wraps next, the hooks' handler, and records the pictures a hook of a harness
// in a terminal names.
func (m *Manager) RoutePictures(next CallHandler) CallHandler {
	return func(ctx context.Context, sandbox, method string, params json.RawMessage) (any, error) {
		if method == agentproto.MethodHook {
			var ev struct {
				Terminal string              `json:"terminal"`
				Pictures []agenthook.Picture `json:"pictures"`
			}
			if json.Unmarshal(params, &ev) == nil && len(ev.Pictures) > 0 {
				m.notePictures(ctx, sandbox, ev.Terminal, ev.Pictures)
			}
		}
		return next(ctx, sandbox, method, params)
	}
}

// NotePastedPicture records a picture the user pasted into a terminal of sandbox id. Its
// number follows with the prompt it goes into.
func (m *Manager) NotePastedPicture(ctx context.Context, id, terminal, file string) {
	m.notePictures(ctx, id, terminal, []agenthook.Picture{{Path: file, How: agenthook.PicturePasted}})
}

// notePictures records pictures of a terminal. They come from the guest: a path is only ever
// read from the same guest, as the user can read any file there.
func (m *Manager) notePictures(ctx context.Context, id, terminal string, pictures []agenthook.Picture) {
	if m.Store == nil || !terminalName.MatchString(terminal) {
		return
	}
	var list []store.TerminalPicture
	for _, p := range agenthook.CleanPictures(pictures) {
		if p.Path != "" {
			if !path.IsAbs(p.Path) {
				continue
			}
			p.Path = path.Clean(p.Path)
		}
		list = append(list, store.TerminalPicture{Path: p.Path, How: p.How, N: p.N})
	}
	if len(list) == 0 {
		return
	}
	rec, err := m.Store.LookupSandbox(ctx, id)
	if err == nil {
		err = m.Store.AddTerminalPictures(ctx, id, terminal, list, time.Now())
	}
	if err != nil {
		if m.Log != nil {
			m.Log.Warn("recording a terminal's pictures", "sandbox", id, "err", err)
		}
		return
	}
	m.publishTerminals(rec.EnvironmentID, id)
}

// TerminalPictures lists the pictures of the conversation in a terminal, the latest first. A
// terminal opened again under an old one's name starts without the old one's.
func (m *Manager) TerminalPictures(ctx context.Context, envID, id, name string) ([]TerminalPicture, error) {
	if _, err := m.PublicSandbox(ctx, envID, id); err != nil {
		return nil, err
	}
	var since time.Time
	m.terminals.mu.Lock()
	for _, t := range m.terminals.last[id].list {
		if t.Name == name && t.Created > 0 {
			since = time.Unix(t.Created, 0).Add(-2 * time.Second) // whole seconds, in two clocks
		}
	}
	m.terminals.mu.Unlock()
	list, err := m.Store.TerminalPictures(ctx, id, name, since)
	if err != nil {
		return nil, err
	}
	out := make([]TerminalPicture, len(list))
	for i, p := range list {
		out[i] = TerminalPicture(p)
	}
	return out, nil
}
