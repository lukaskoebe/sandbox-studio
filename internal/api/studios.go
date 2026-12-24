package api

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/connected"
	"github.com/lukaskoebe/sandbox-studio/internal/inner"
	"github.com/lukaskoebe/sandbox-studio/internal/nextstep"
	"github.com/lukaskoebe/sandbox-studio/internal/policy"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/webauth"
)

// The Studios on other computers that this one connects to over SSH (internal/connected).

type studioOut struct{ Body connected.Studio }

func (s *Server) registerStudios(api huma.API) {
	tags := []string{"studios"}
	huma.Register(api, huma.Operation{
		OperationID: "getSummary", Method: http.MethodGet, Path: "/api/summary", Tags: tags,
		Summary: "What waits for you and what works in each environment, as your other Studios show it",
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body connected.Summary }, error) {
		list, err := s.Store.Summary(ctx)
		if err != nil {
			return nil, apiError(err)
		}
		waiting, err := s.approvalViews(ctx, "", store.StatusPending)
		if err != nil {
			return nil, apiError(err)
		}
		out := connected.Summary{Environments: make([]connected.EnvironmentSummary, len(list))}
		for i, e := range list {
			out.Environments[i] = connected.EnvironmentSummary{ID: e.ID, Name: e.Name, Waiting: e.Waiting, Working: e.Working}
			if !e.Newest.IsZero() {
				out.Environments[i].Newest = &e.Newest
			}
			if err := s.fillSummary(ctx, &out.Environments[i], waiting); err != nil {
				return nil, apiError(err)
			}
		}
		return &struct{ Body connected.Summary }{out}, nil
	})

	type studioIn struct {
		ID string `path:"id" doc:"The Studio's name in its address, studio-<id>.localhost"`
	}
	type listOut struct{ Body []connected.Studio }
	huma.Register(api, huma.Operation{
		OperationID: "listStudios", Method: http.MethodGet, Path: "/api/studios", Tags: tags,
		Summary: "The Studios on other computers that this one connects to, and whether each is connected",
	}, func(ctx context.Context, _ *struct{}) (*listOut, error) {
		if s.Studios == nil {
			return &listOut{[]connected.Studio{}}, nil
		}
		list, err := s.Studios.List(ctx)
		return &listOut{list}, studiosError(err)
	})

	type addIn struct {
		Body struct {
			Host    string `json:"host" minLength:"1" maxLength:"255" doc:"The name you use with ssh, such as nas or me@nas.lan"`
			Name    string `json:"name,omitempty" maxLength:"200" doc:"What to call it; its host's name if empty"`
			Port    int    `json:"port,omitempty" minimum:"0" maximum:"65535" doc:"The port that Studio listens on, on its own computer; 7878 if 0"`
			Program string `json:"program,omitempty" maxLength:"255" doc:"The studio command there, if it isn't found by itself"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "addStudio", Method: http.MethodPost, Path: "/api/studios", Tags: tags, DefaultStatus: http.StatusCreated,
		Summary: "Connect to the Studio on another computer",
		Description: "Uses this computer's ssh with its config, keys and known hosts, and never asks anything. It is kept only once it connected; " +
			"what went wrong is in the answer. Only on this computer.",
	}, func(ctx context.Context, in *addIn) (*studioOut, error) {
		if s.Studios == nil {
			return nil, noStudios()
		}
		b := in.Body
		v, err := s.Studios.Add(ctx, connected.New{Name: b.Name, Host: b.Host, Port: b.Port, Program: b.Program})
		if err != nil {
			return nil, studiosError(err)
		}
		return &studioOut{v}, nil
	})

	type renameIn struct {
		ID   string `path:"id" doc:"The Studio's name in its address, studio-<id>.localhost"`
		Body struct {
			Name string `json:"name" minLength:"1" maxLength:"200"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "renameStudio", Method: http.MethodPatch, Path: "/api/studios/{id}", Tags: tags,
		Summary: "Rename another computer's Studio here; its address stays",
	}, func(ctx context.Context, in *renameIn) (*studioOut, error) {
		if s.Studios == nil {
			return nil, noStudios()
		}
		v, err := s.Studios.Rename(ctx, in.ID, in.Body.Name)
		if err != nil {
			return nil, studiosError(err)
		}
		return &studioOut{v}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "removeStudio", Method: http.MethodDelete, Path: "/api/studios/{id}", Tags: tags, DefaultStatus: http.StatusNoContent,
		Summary: "Disconnect from another computer's Studio and forget it; nothing changes there",
	}, func(ctx context.Context, in *studioIn) (*struct{}, error) {
		if s.Studios == nil {
			return nil, noStudios()
		}
		return nil, studiosError(s.Studios.Remove(ctx, in.ID))
	})

	huma.Register(api, huma.Operation{
		OperationID: "connectStudio", Method: http.MethodPost, Path: "/api/studios/{id}/connect", Tags: tags,
		Summary: "Try to connect now, and answer with how it went",
	}, func(ctx context.Context, in *studioIn) (*studioOut, error) {
		if s.Studios == nil {
			return nil, noStudios()
		}
		v, err := s.Studios.Connect(ctx, in.ID)
		if err != nil {
			return nil, studiosError(err)
		}
		return &studioOut{v}, nil
	})

	type answerIn struct {
		ID       string `path:"id" doc:"The Studio's name in its address, studio-<id>.localhost"`
		Env      string `path:"env" doc:"The environment there"`
		Approval string `path:"approval" doc:"The request there"`
		Body     struct {
			Action string `json:"action" enum:"allow,deny"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "answerStudioRequest", Method: http.MethodPost, Path: "/api/studios/{id}/environments/{env}/approvals/{approval}/answer", Tags: tags, DefaultStatus: http.StatusNoContent,
		Summary: "Allow or deny a request that waits on another computer's Studio, this one time",
		Description: "Decides it there with the lifetime once, so no rule is kept. Meant for the requests whose summary says once; " +
			"the others are decided on that Studio's own pages. What that Studio refuses comes back with its status and words.",
	}, func(ctx context.Context, in *answerIn) (*struct{}, error) {
		if s.Studios == nil {
			return nil, noStudios()
		}
		return nil, studiosError(s.Studios.Answer(ctx, in.ID, in.Env, in.Approval, in.Body.Action == "allow"))
	})

	type openIn struct {
		ID   string `path:"id" doc:"The Studio's name in its address, studio-<id>.localhost"`
		Body struct {
			Next    string `json:"next,omitempty" maxLength:"4000" doc:"The page to open there, such as /e/main"`
			Browser bool   `json:"browser,omitempty" doc:"It opens in another browser than the one that asks, as from the Studio app: that one gets a login of this Studio first"`
		}
	}
	type openOut struct {
		Body struct {
			URL string `json:"url" doc:"Opens it once, in the browser that asked"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "openStudio", Method: http.MethodPost, Path: "/api/studios/{id}/open", Tags: tags,
		Summary:     "The address that opens another computer's Studio in this browser",
		Description: "Connects first if it isn't connected. The address works once, within a minute, and its login ends with the one that asked.",
	}, func(ctx context.Context, in *openIn) (*openOut, error) {
		if s.Studios == nil {
			return nil, noStudios()
		}
		if inner.Through(ctx) {
			// Its address would lead the browser to the outer Studio.
			return nil, huma.Error409Conflict("this Studio runs in a computer of another one. Connect to the Studio from that one, or open this one in a browser on its own computer")
		}
		session, _ := webauth.SessionFrom(ctx)
		link, err := s.Studios.Open(ctx, in.ID, session, in.Body.Next)
		if err != nil {
			return nil, studiosError(err)
		}
		if in.Body.Browser {
			u := url.URL{Scheme: "http", Host: s.Addr, Path: "/studios/" + in.ID, Fragment: "studio-login=" + s.Auth.IssueLogin()}
			if in.Body.Next != "" {
				u.RawQuery = url.Values{"next": {in.Body.Next}}.Encode()
			}
			link = u.String()
		}
		out := &openOut{}
		out.Body.URL = link
		return out, nil
	})
}

// fillSummary adds an environment's teammates, its requests that wait and its last threads.
func (s *Server) fillSummary(ctx context.Context, out *connected.EnvironmentSummary, waiting []ApprovalView) error {
	teammates, err := s.Store.Teammates(ctx, out.ID)
	if err != nil {
		return err
	}
	boxes, err := s.Store.Sandboxes(ctx, out.ID)
	if err != nil {
		return err
	}
	chats, err := s.Store.Chats(ctx, out.ID, "")
	if err != nil {
		return err
	}
	at := map[string]int{}
	for i, t := range teammates {
		at[t.ID] = i
		out.Teammates = append(out.Teammates, connected.TeammateSummary{ID: t.ID, Name: t.Name, Avatar: t.Avatar})
	}
	owner := map[string]string{}
	for _, sb := range boxes {
		owner[sb.ID] = sb.TeammateID
	}
	for _, a := range waiting {
		if a.EnvironmentID != out.ID || !countsAsWaiting(a.Approval) {
			continue
		}
		who := owner[a.SandboxID]
		if a.Teammate != nil {
			who = a.Teammate.ID
		}
		if i, ok := at[who]; ok {
			out.Teammates[i].Waiting++
		}
		if len(out.Requests) < connected.MaxRequests {
			out.Requests = append(out.Requests, s.requestSummary(ctx, a))
		}
	}
	for _, c := range chats {
		working := c.State == store.ChatRunning
		if i, ok := at[c.TeammateID]; ok && working {
			out.Teammates[i].Working++
		}
		if len(out.Threads) < connected.MaxThreads && !c.Heartbeat && c.TaskID == "" {
			out.Threads = append(out.Threads, connected.ThreadSummary{ID: c.ID, Title: c.Title, Teammate: c.TeammateID, Working: working, At: c.UpdatedAt})
		}
	}
	return nil
}

// countsAsWaiting is store.Summary's count: what Home lists as needing the user.
func countsAsWaiting(a store.Approval) bool {
	return !a.Alone && a.Kind != nextstep.Kind && !strings.HasPrefix(a.Kind, "suggest.")
}

// requestSummary says a request in a line, as a notification elsewhere does. A held connection's
// line names all there is to it, the host and the port, so it can be answered from the other
// Studio; the rest show more on their cards.
func (s *Server) requestSummary(ctx context.Context, a ApprovalView) connected.RequestSummary {
	line, path, _ := s.NotifyApproval(ctx, a.Approval)
	out := connected.RequestSummary{ID: a.ID, Text: line, Path: path, At: a.CreatedAt}
	if a.Kind == policy.KindNetwork && a.Network != nil && a.Scan == nil {
		who := firstOf(s.NotifyWho(ctx, a.EnvironmentID, a.SandboxID), a.Network.SandboxName, "A computer")
		out.Text = fmt.Sprintf("%s wants to reach %s.", who, net.JoinHostPort(a.Network.Host, strconv.Itoa(a.Network.Port)))
		out.Once = a.Held && slices.Contains(a.Lifetimes, "once")
	}
	return out
}

func noStudios() error {
	return huma.Error503ServiceUnavailable("this Studio connects to no others")
}

func studiosError(err error) error {
	var p *connected.Problem
	var r *connected.Refused
	switch {
	case errors.As(err, &r):
		return huma.NewError(r.Status, r.Text)
	case errors.As(err, &p):
		return huma.NewError(http.StatusBadGateway, p.Text)
	case errors.Is(err, connected.ErrInvalid):
		return huma.Error422UnprocessableEntity(err.Error())
	}
	return apiError(err)
}
