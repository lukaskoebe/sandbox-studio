package chat

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/acp"
	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/harness"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/version"
)

// CheckAgent starts the agent of a chat in sb as launch says and opens a session, then stops it. It
// sends no prompt, so no model is called, and leaves no chat. Updates of the harness try the
// installed version this way (internal/harnessupdates).
func (s *Service) CheckAgent(ctx context.Context, sb store.Sandbox, launch Launch) error {
	if launch.Harness == nil {
		return errors.New("the computer has no agent to start")
	}
	if launch.Alone {
		done, err := s.startAlone(ctx, sb.ID)
		if err != nil {
			return err
		}
		defer done()
	}
	ctx, cancel := context.WithTimeout(ctx, startTimeout)
	defer cancel()
	if err := s.Guest.WriteHomeFiles(ctx, sb.ID, launch.Files); err != nil {
		return fmt.Errorf("writing the harness config: %w", err)
	}
	c := store.Chat{ID: agentproto.CheckChat + store.NewID(), EnvironmentID: sb.EnvironmentID, SandboxID: sb.ID}
	rwc, err := s.openACP(ctx, c, agentproto.StartACP{Chat: c.ID, Harness: launch.Harness.Name(), Command: launch.Command, Env: launch.Env})
	if err != nil {
		return fmt.Errorf("starting its chat agent: %w", err)
	}
	conn := acp.NewConn(rwc, noAnswers{})
	defer func() {
		conn.Close()
		<-conn.Done()
	}()
	offers := acp.Offers{}
	if r, ok := launch.Harness.(harness.CompactionReporter); ok {
		offers.CompactionUpdates = r.ReportsCompaction()
	}
	init, err := conn.Initialize(ctx, acp.Implementation{Name: "sandbox-studio", Version: version.Version}, offers)
	if err != nil {
		return fmt.Errorf("initialize: %w", err)
	}
	id, err := conn.NewSession(ctx, Workdir, launch.Harness.ACPMCPServers())
	if err != nil {
		return fmt.Errorf("new session: %w", err)
	}
	if init.AgentCapabilities.CanClose() {
		cctx, ccancel := context.WithTimeout(ctx, 5*time.Second)
		defer ccancel()
		_ = conn.CloseSession(cctx, id) // the agent stops anyway
	}
	return nil
}

// Working says why sandboxID's chats keep it from being updated, or "": a turn runs, an answer is
// waited for, something runs in the background, or a turn ended less than quiet ago.
func (s *Service) Working(ctx context.Context, sb store.Sandbox, quiet time.Duration) (string, error) {
	chats, err := s.Store.Chats(ctx, sb.EnvironmentID, sb.ID)
	if err != nil {
		return "", err
	}
	for _, c := range chats {
		if c.State == store.ChatRunning {
			return "a chat is running", nil
		}
		if quiet > 0 && time.Since(c.UpdatedAt) < quiet {
			return "a chat was used a moment ago", nil
		}
	}
	s.mu.Lock()
	var list []*live
	for _, l := range s.live {
		if l.sandboxID == sb.ID {
			list = append(list, l)
		}
	}
	s.mu.Unlock()
	for _, l := range list {
		if !l.resting() {
			return "a chat has work in the background", nil
		}
	}
	return "", nil
}

// noAnswers is the client of a session that is only opened.
type noAnswers struct{}

func (noAnswers) SessionUpdate(acp.SessionNotification) {}

func (noAnswers) RequestPermission(context.Context, acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	return acp.RequestPermissionResponse{}, errors.New("nobody answers here")
}

func (noAnswers) CreateElicitation(context.Context, acp.ElicitationRequest) (acp.ElicitationResponse, error) {
	return acp.ElicitationResponse{}, errors.New("nobody answers here")
}
