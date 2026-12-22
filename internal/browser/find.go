package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// ErrLongFind means a text to find that is longer than the guest takes.
var ErrLongFind = fmt.Errorf("a text to find has at most %d characters", agentproto.MaxBrowserFind)

// FoundText is what a find in a page came to.
type FoundText struct {
	Count   int `json:"count" doc:"How many matches the page shows, 1,000 at most"`
	Current int `json:"current" doc:"The match it went to, counting from 0; -1 without one"`
}

const (
	maxFound    = 1000
	findWait    = 2 * time.Second
	findTimeout = 5 * time.Second
)

// Find finds a text in a session's page while the user drives: it marks the matches and scrolls
// to one, and takes the marks off for no text. The guest runs its own fixed script
// (docs/browser.md). Like the other lookups it isn't logged, and a page that shows a credential
// is refused (ErrHidden).
func (s *Service) Find(ctx context.Context, envID, teammateID, session string, q agentproto.BrowserFindQuery) (FoundText, error) {
	if utf8.RuneCountInString(q.Text) > agentproto.MaxBrowserFind {
		return FoundText{}, ErrLongFind
	}
	st, err := s.state(envID, teammateID)
	if err != nil {
		return FoundText{}, err
	}
	// It scrolls the page, which would move it under an agent.
	s.mu.Lock()
	pg := st.pageFor(session)
	driving := pg != nil && pg.takeover
	s.mu.Unlock()
	if pg != nil && !driving {
		return FoundText{}, ErrNoTakeover
	}
	query, err := json.Marshal(q)
	if err != nil {
		return FoundText{}, err
	}
	data, _, err := s.pageLookup(ctx, envID, teammateID, session, []string{agentproto.BrowserFind, string(query)}, findWait, findTimeout)
	if err != nil {
		return FoundText{}, err
	}
	var reply struct {
		Result *FoundText `json:"result"`
	}
	if err := json.Unmarshal(data, &reply); err != nil || reply.Result == nil {
		return FoundText{}, errors.New("the browser's reply was not understood")
	}
	f := *reply.Result
	if f.Count < 0 || f.Count > maxFound || f.Current < -1 || f.Current >= max(f.Count, 0) {
		return FoundText{}, errors.New("the browser's reply was not understood")
	}
	return f, nil
}
