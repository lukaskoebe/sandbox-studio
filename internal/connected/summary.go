package connected

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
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
	Working int        `json:"working" doc:"Chats and terminals whose agent works now"`
	// The lists are missing from a Studio from before them.
	Teammates []TeammateSummary `json:"teammates,omitempty" doc:"The environment's teammates; absent from a Studio from before v0.55"`
	Requests  []RequestSummary  `json:"requests,omitempty" doc:"The newest requests that wait, at most 20"`
	Threads   []ThreadSummary   `json:"threads,omitempty" doc:"The threads that changed last, at most 30, without check-ins and scheduled runs"`
}

// TeammateSummary is a teammate, as the sidebar and the search of another Studio show it.
type TeammateSummary struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Avatar  string `json:"avatar,omitempty"`
	Waiting int    `json:"waiting,omitempty" doc:"Requests from its computers that wait for you"`
	Working int    `json:"working,omitempty" doc:"Its chats and terminals whose agent works now"`
}

// RequestSummary is a request that waits, in a line, and the page that answers it.
type RequestSummary struct {
	ID   string    `json:"id"`
	Text string    `json:"text" doc:"What it asks, in a sentence, such as: Iris (web-app) wants to reach example.com:443."`
	Path string    `json:"path" doc:"The page there that answers it"`
	At   time.Time `json:"at"`
	// Once is whether the sentence says all there is to know and an action waits now, so that the
	// request can be answered from here.
	Once bool `json:"once,omitempty" doc:"Whether it can be answered from the other Studio, for this one time: a connection held now"`
}

// ThreadSummary is a chat, for the search.
type ThreadSummary struct {
	ID       string    `json:"id"`
	Title    string    `json:"title"`
	Teammate string    `json:"teammate,omitempty" doc:"The ID of its teammate"`
	Working  bool      `json:"working,omitempty"`
	At       time.Time `json:"at"`
}

const (
	maxEnvironments = 100
	maxTeammates    = 100
	// MaxRequests and MaxThreads are how many of each an environment's summary has.
	MaxRequests = 20
	MaxThreads  = 30
	maxText     = 300
	maxSummary  = 4 << 20
)

// farID is an ID of another Studio's: it goes into addresses.
var farID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// farPath is a page of another Studio's.
var farPath = regexp.MustCompile(`^/e/[A-Za-z0-9_/-]{1,300}$`)

// clean leaves of a Studio's answer what this one shows: that one may be another version, or
// somebody else's by now.
func (v *Summary) clean() *Summary {
	out := &Summary{Environments: []EnvironmentSummary{}}
	for _, e := range v.Environments {
		if len(out.Environments) == maxEnvironments {
			break
		}
		if !farID.MatchString(e.ID) {
			continue
		}
		if e.Name = cleanName(e.Name); e.Name == "" {
			e.Name = e.ID
		}
		e.Waiting, e.Working = count(e.Waiting), count(e.Working)
		e.Teammates = cleanList(e.Teammates, maxTeammates, func(t *TeammateSummary) bool {
			t.Name, t.Avatar = cleanName(t.Name), cleanLine(t.Avatar, 64)
			t.Waiting, t.Working = count(t.Waiting), count(t.Working)
			return farID.MatchString(t.ID) && t.Name != ""
		})
		e.Requests = cleanList(e.Requests, MaxRequests, func(r *RequestSummary) bool {
			// A line that is cut doesn't say all there is to know.
			r.Once = r.Once && utf8.RuneCountInString(r.Text) <= maxText
			r.Text = cleanLine(r.Text, maxText)
			if !farPath.MatchString(r.Path) || strings.Contains(r.Path, "//") {
				r.Path = "/e/" + e.ID
			}
			return farID.MatchString(r.ID) && r.Text != ""
		})
		e.Threads = cleanList(e.Threads, MaxThreads, func(t *ThreadSummary) bool {
			t.Title = cleanLine(t.Title, maxText)
			if !farID.MatchString(t.Teammate) {
				t.Teammate = ""
			}
			return farID.MatchString(t.ID)
		})
		out.Environments = append(out.Environments, e)
	}
	return out
}

func count(n int) int { return min(max(n, 0), 9999) }

// cleanList keeps up to limit of the entries that clean leaves usable.
func cleanList[T any](in []T, limit int, clean func(*T) bool) []T {
	var out []T
	for _, v := range in {
		if len(out) == limit {
			break
		}
		if clean(&v) {
			out = append(out, v)
		}
	}
	return out
}

// cleanLine is a text of another Studio's as one line of at most limit characters.
func cleanLine(s string, limit int) string {
	s = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case !unicode.IsGraphic(r) && r != '\u200d': // joins the parts of an emoji
			return -1
		}
		return r
	}, s)), " ")
	if r := []rune(s); len(r) > limit {
		s = string(r[:limit-1]) + "…"
	}
	return s
}

// ask asks the other Studio what waits there, which also says whether it answers and still takes
// the login. A Studio from before summaries has none: it is asked about the login alone. busy says
// that it has them but gave none this time, so that what it last said still counts.
func (l *link) ask(ctx context.Context) (sum *Summary, busy, in bool, err error) {
	sum, busy = l.summary(ctx)
	if sum != nil {
		return sum, false, true, nil
	}
	in, err = l.signedIn(ctx)
	return nil, busy, in, err
}

func (l *link) summary(ctx context.Context) (sum *Summary, busy bool) {
	ctx, cancel := context.WithTimeout(ctx, answerTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+l.far+"/api/summary", nil)
	if err != nil {
		return nil, false
	}
	req.AddCookie(&http.Cookie{Name: webauth.SessionCookie, Value: l.login()})
	resp, err := l.tr.RoundTrip(req)
	if err != nil {
		return nil, true
	}
	defer resp.Body.Close()
	var v Summary
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, maxSummary)).Decode(&v) != nil || v.Environments == nil {
		return nil, resp.StatusCode >= 500 || ctx.Err() != nil
	}
	return v.clean(), false
}

// setSummary keeps what waits there now, and tells the open pages when it changed.
func (s *Service) setSummary(k *conn, sum *Summary) {
	k.mu.Lock()
	same := reflect.DeepEqual(k.summary, sum)
	k.summary = sum
	k.mu.Unlock()
	if !same {
		s.tell()
	}
}

// Refused is the other Studio's answer to a request it didn't take.
type Refused struct {
	Status int
	Text   string
}

func (r *Refused) Error() string { return r.Text }

// answerable reports whether the other Studio last said that the request can be answered from here:
// for any other, once would mean more than this one time.
func (k *conn) answerable(env, request string) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.summary == nil {
		return false
	}
	return slices.ContainsFunc(k.summary.Environments, func(e EnvironmentSummary) bool {
		return e.ID == env && slices.ContainsFunc(e.Requests, func(r RequestSummary) bool { return r.ID == request && r.Once })
	})
}

// Answer allows or denies a request that waits in another Studio, for this one time: nothing is
// kept there. What needs a closer look, or a rule, is decided on that Studio's own pages.
func (s *Service) Answer(ctx context.Context, id, env, request string, allow bool) error {
	k, err := s.conn(id)
	if err != nil {
		return err
	}
	if !farID.MatchString(env) || !farID.MatchString(request) {
		return store.ErrNotFound
	}
	l := k.up()
	if l == nil {
		return &Problem{Text: k.studio().Name + " isn't connected now"}
	}
	if !k.answerable(env, request) {
		return &Refused{Status: http.StatusConflict, Text: "this can't be answered from here any more. Open it on " + k.studio().Name}
	}
	action := "deny"
	if allow {
		action = "allow"
	}
	body, err := json.Marshal(map[string]string{"action": action, "lifetime": "once"})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, answerTimeout)
	defer cancel()
	send := func(cookie string) (int, []byte, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+l.far+"/api/environments/"+env+"/approvals/"+request+"/decide", bytes.NewReader(body))
		if err != nil {
			return 0, nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: webauth.SessionCookie, Value: cookie})
		resp, err := l.tr.RoundTrip(req)
		if err != nil {
			return 0, nil, &Problem{Text: k.studio().Name + " doesn't answer. Open it to see whether the request still waits"}
		}
		defer resp.Body.Close()
		data, _ := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
		return resp.StatusCode, data, nil
	}
	cookie := l.login()
	status, data, err := send(cookie)
	if err == nil && status == http.StatusUnauthorized {
		// The login ended there, and nothing was decided.
		if err = l.again(ctx, cookie); err == nil {
			status, data, err = send(l.login())
		}
	}
	if err != nil {
		return err
	}
	k.poke() // what waits there is another count now
	if status >= 200 && status < 300 {
		return nil
	}
	var p struct{ Detail string }
	_ = json.Unmarshal(data, &p)
	text := cleanLine(p.Detail, maxText)
	if text == "" {
		text = k.studio().Name + " didn't take the answer. Open it to see why"
	}
	if status < 400 || status > 599 || status == http.StatusUnauthorized || status == http.StatusForbidden {
		status = http.StatusBadGateway // about the login there, not the one here, or no answer at all
	}
	return &Refused{Status: status, Text: text}
}
