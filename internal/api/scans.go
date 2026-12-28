package api

import (
	"context"
	"errors"

	"github.com/lukaskoebe/sandbox-studio/internal/budget"
	"github.com/lukaskoebe/sandbox-studio/internal/chat"
	"github.com/lukaskoebe/sandbox-studio/internal/policy"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// errNoRunningChat is a scan's news for a computer whose agent works in no chat now: the scan
// came from somewhere else (a terminal), and nobody in a chat would read it.
var errNoRunningChat = errors.New("no chat of the computer runs now")

// ScanNews writes Studio's word about a network scan it refused into the computer's running
// chat (policy.Engine.ScanNews), once per scan. It goes into the turn that runs, where the agent
// that scans reads it at once and no turn is spent. Only when that turn ended just now does it
// start one, which counts toward the teammate's turns of the day as a watch's news does.
func (s *Server) ScanNews(ctx context.Context, n policy.ScanNews) error {
	chats, err := s.chats()
	if err != nil {
		return err
	}
	list, err := s.Store.Chats(ctx, n.EnvironmentID, n.SandboxID)
	if err != nil {
		return err
	}
	var c store.Chat
	for _, x := range list { // most recently active first
		if x.State == store.ChatRunning {
			c = x
			break
		}
	}
	if c.ID == "" {
		return errNoRunningChat
	}
	p := chat.Prompt{Text: n.Text, Scan: &chat.FromScan{ID: n.Scan.ID, What: n.Scan.What()}}
	if steered, err := chats.SteerRunning(ctx, n.EnvironmentID, c.ID, p); err != nil || steered {
		return err
	}
	if err := s.spend(ctx, n.EnvironmentID, c.SandboxID, c.ID, budget.Scan); err != nil {
		return err
	}
	lead := leadMessenger{s}
	if err := lead.ready(ctx, n.EnvironmentID, c.SandboxID); err != nil {
		return err
	}
	launch, err := s.chatLaunchFor(ctx, n.EnvironmentID, c.ID)
	if err != nil {
		return err
	}
	_, _, err = chats.Enqueue(ctx, n.EnvironmentID, c.ID, launch, p, nil)
	return err
}
