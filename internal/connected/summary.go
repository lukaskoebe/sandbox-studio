package connected

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"slices"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/webauth"
)

// Summary is what waits for the user and what works in a Studio (GET /api/summary), which the
// owner's other Studios show.
type Summary struct {
	Environments []EnvironmentSummary `json:"environments"`
}

// EnvironmentSummary is an environment's part of it.
type EnvironmentSummary struct {
	ID      string     `json:"id"`
	Name    string     `json:"name"`
	Waiting int        `json:"waiting" doc:"Requests that wait for the user's answer, without changes agents only suggest"`
	Newest  *time.Time `json:"newest,omitempty" doc:"When the newest request that waits was made"`
	Working int        `json:"working" doc:"Chats whose agent works now"`
}

const maxEnvironments = 100

var environmentID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// clean leaves of a Studio's answer what this one shows: that one may be another version, or
// somebody else's by now.
func (v *Summary) clean() *Summary {
	out := &Summary{Environments: []EnvironmentSummary{}}
	for _, e := range v.Environments {
		if len(out.Environments) == maxEnvironments {
			break
		}
		if !environmentID.MatchString(e.ID) {
			continue
		}
		if e.Name = cleanName(e.Name); e.Name == "" {
			e.Name = e.ID
		}
		e.Waiting, e.Working = min(max(e.Waiting, 0), 9999), min(max(e.Working, 0), 9999)
		out.Environments = append(out.Environments, e)
	}
	return out
}

func (v *Summary) equal(w *Summary) bool {
	if v == nil || w == nil {
		return v == w
	}
	return slices.EqualFunc(v.Environments, w.Environments, func(a, b EnvironmentSummary) bool {
		sameTime := a.Newest == b.Newest || a.Newest != nil && b.Newest != nil && a.Newest.Equal(*b.Newest)
		a.Newest, b.Newest = nil, nil
		return a == b && sameTime
	})
}

// ask asks the other Studio what waits there, which also says whether it answers and still takes
// the login. A Studio from before summaries has none: it is asked about the login alone.
func (l *link) ask(ctx context.Context) (sum *Summary, in bool, err error) {
	if sum := l.summary(ctx); sum != nil {
		return sum, true, nil
	}
	in, err = l.signedIn(ctx)
	return nil, in, err
}

func (l *link) summary(ctx context.Context) *Summary {
	ctx, cancel := context.WithTimeout(ctx, answerTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+l.far+"/api/summary", nil)
	if err != nil {
		return nil
	}
	req.AddCookie(&http.Cookie{Name: webauth.SessionCookie, Value: l.login()})
	resp, err := l.tr.RoundTrip(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	var v Summary
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, maxAnswer)).Decode(&v) != nil || v.Environments == nil {
		return nil
	}
	return v.clean()
}

// setSummary keeps what waits there now, and tells the open pages when it changed.
func (s *Service) setSummary(k *conn, sum *Summary) {
	k.mu.Lock()
	same := k.summary.equal(sum)
	k.summary = sum
	k.mu.Unlock()
	if !same {
		s.tell()
	}
}
