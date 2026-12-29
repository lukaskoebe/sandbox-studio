// Package connected reaches the owner's Studios on other computers over SSH and serves each at an
// address of its own here, studio-<id>.localhost (docs/design/connected-studios.md). The pages
// are the other Studio's own, so its version may differ, and its login stays with this Studio,
// which adds it to each request (proxy.go). ssh.go makes the connection.
package connected

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/lukaskoebe/sandbox-studio/internal/events"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/webauth"
)

const (
	// DefaultPort is the port a Studio listens on unless told otherwise.
	DefaultPort = 7878
	maxStudios  = 32
	maxName     = 60
	// checkEvery is how often the Studio there is asked what waits. It is also how a stopped one is
	// noticed, as ssh stays up. Its event stream would say it sooner, but counts as somebody
	// looking, for whom that Studio keeps asking its computers what they do (events.Bus.Watch).
	checkEvery = 10 * time.Second
	// steady is how long a connection has to last for its end to count as the first failure.
	steady = 30 * time.Second
)

// ErrInvalid wraps what is wrong with an address or a name the user gave.
var ErrInvalid = errors.New("invalid")

type invalid string

func (e invalid) Error() string   { return string(e) }
func (e invalid) Is(t error) bool { return t == ErrInvalid }

// The states of a connection.
const (
	StateConnecting = "connecting"
	StateConnected  = "connected"
	StateDown       = "down"
)

// Studio is another computer's Studio, as Settings and the switcher show it.
type Studio struct {
	ID      string `json:"id" doc:"Its name in its address here, studio-<id>.localhost"`
	Name    string `json:"name"`
	Host    string `json:"host" doc:"What ssh is given: a name of your SSH config, or user@host"`
	Port    int    `json:"port" doc:"The port that Studio listens on, on its own computer"`
	Program string `json:"program,omitempty" doc:"The studio command there, when it isn't found by itself"`
	State   string `json:"state" enum:"connecting,connected,down"`
	Problem string `json:"problem,omitempty" doc:"Why it isn't connected"`
	// Waits is whether only the user can go on: Studio doesn't try again by itself.
	Waits bool `json:"waits" doc:"Studio doesn't try again by itself"`
	// Summary is missing while it isn't connected, and for a Studio from before summaries.
	Summary *Summary `json:"summary,omitempty" doc:"What waits and what works there, while it is connected and new enough to say"`
}

// Service keeps the connections.
type Service struct {
	Store *store.Store
	Auth  *webauth.Auth
	Bus   *events.Bus
	Log   *slog.Logger
	Addr  string // where this Studio listens
	// Known reports whether a computer is this Studio's own: the previews of others aren't here yet.
	Known func(ctx context.Context, computer string) bool
	// SSH is the ssh program, and SSHArgs come before the others: tests set them.
	SSH     string
	SSHArgs []string

	ctx    context.Context
	wg     sync.WaitGroup
	mu     sync.Mutex
	conns  map[string]*conn
	adds   sync.Mutex // one Add at a time
	owners owners
}

// conn is one Studio's connection.
type conn struct {
	cancel context.CancelFunc
	ended  chan struct{}
	wake   chan struct{}

	mu      sync.Mutex
	c       store.ConnectedStudio
	link    *link // nil unless connected
	trying  bool
	problem *Problem
	summary *Summary      // of the link
	home    string        // the address of this Studio that the browser came from
	changed chan struct{} // closed and replaced as the state changes
}

func (s *Service) log() *slog.Logger {
	if s.Log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return s.Log
}

// Start connects to the Studios there are, and keeps them connected until ctx ends.
func (s *Service) Start(ctx context.Context) error {
	list, err := s.Store.ConnectedStudios(ctx)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ctx, s.conns = ctx, map[string]*conn{}
	go sweep()
	for _, c := range list {
		s.keepLocked(c, nil)
	}
	return nil
}

// Wait returns once every connection has ended, after Start's context did.
func (s *Service) Wait() { s.wg.Wait() }

// keepLocked starts looking after a Studio's connection, with l when it is up already.
func (s *Service) keepLocked(c store.ConnectedStudio, l *link) {
	ctx, cancel := context.WithCancel(s.ctx)
	k := &conn{c: c, cancel: cancel, ended: make(chan struct{}), wake: make(chan struct{}, 1), changed: make(chan struct{}), link: l, trying: l == nil}
	s.conns[c.ID] = k
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer close(k.ended)
		s.look(ctx, k, l)
	}()
}

// backoff is how long after its nth failure in a row a connection is tried again.
func backoff(n int) time.Duration {
	steps := []time.Duration{5 * time.Second, 15 * time.Second, 30 * time.Second, time.Minute, 2 * time.Minute, 5 * time.Minute}
	return steps[min(max(n, 1), len(steps))-1]
}

// look keeps k connected until ctx ends.
func (s *Service) look(ctx context.Context, k *conn, l *link) {
	failures, old := 0, ""
	for {
		if l == nil {
			select {
			case <-k.wake: // what it asked for happens now
			default:
			}
			s.set(k, nil, true, nil)
			var err error
			l, err = s.dial(ctx, k.studio(), old)
			if ctx.Err() != nil {
				if l != nil {
					l.logout()
					l.close()
				}
				return
			}
			if err != nil {
				failures++
				if !s.rest(ctx, k, asProblem(err), failures) {
					return
				}
				continue
			}
		}
		since := time.Now()
		s.set(k, l, false, nil)
		s.log().Info("connected to another Studio", "studio", k.studio().ID)
		p := s.watch(ctx, k, l)
		if ctx.Err() != nil {
			s.set(k, nil, false, nil)
			l.logout()
			l.close()
			return
		}
		s.set(k, nil, true, p)
		old = l.login()
		l.close()
		l = nil
		if time.Since(since) >= steady {
			failures = 0
			continue
		}
		// It came up only to end again: not at once another time.
		failures++
		if !s.rest(ctx, k, p, failures) {
			return
		}
	}
}

// rest waits until it is time to try again after p, and reports false once ctx ended.
func (s *Service) rest(ctx context.Context, k *conn, p *Problem, failures int) bool {
	s.set(k, nil, false, p)
	s.log().Info("not connected to another Studio", "studio", k.studio().ID, "why", p.Text, "tries", failures)
	again := time.NewTimer(backoff(failures))
	defer again.Stop()
	tick := again.C
	if p.Wait {
		tick = nil
	}
	select {
	case <-ctx.Done():
	case <-tick:
	case <-k.wake:
	}
	return ctx.Err() == nil
}

// watch returns once the connection is no longer good, and why.
func (s *Service) watch(ctx context.Context, k *conn, l *link) *Problem {
	check := time.NewTicker(checkEvery)
	defer check.Stop()
	missed, unsaid := 0, 0
	for first := true; ; first = false {
		if !first {
			select {
			case <-ctx.Done():
				return nil
			case <-l.done:
				return asProblem(l.why())
			case <-k.wake: // someone wants it: look now
			case <-check.C:
			}
		}
		cookie := l.login()
		sum, busy, in, err := l.ask(ctx)
		switch {
		case ctx.Err() != nil:
			return nil
		case err != nil:
			// One answer may take long under load; ssh itself says when the other computer is gone.
			if missed++; missed > 1 {
				return asProblem(s.noAnswer(k.studio()))
			}
		case !in:
			missed = 0
			if err := l.again(ctx, cookie); err != nil {
				return asProblem(err)
			}
		default:
			missed = 0
			// One summary may take long under load too; after a few, what it last said is too old.
			if unsaid++; busy && unsaid <= 3 {
				continue
			}
			unsaid = 0
			s.setSummary(k, sum)
		}
	}
}

func asProblem(err error) *Problem {
	var p *Problem
	if errors.As(err, &p) {
		return p
	}
	return problem("%v", err)
}

func (k *conn) studio() store.ConnectedStudio {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.c
}

func (s *Service) set(k *conn, l *link, trying bool, p *Problem) {
	k.mu.Lock()
	k.link, k.trying = l, trying
	if l == nil {
		k.summary = nil
	}
	if p != nil || l != nil {
		k.problem = p // while it tries again, the last problem stays to be seen
	}
	close(k.changed)
	k.changed = make(chan struct{})
	k.mu.Unlock()
	s.tell()
}

func (s *Service) tell() {
	if s.Bus != nil {
		s.Bus.Publish(events.Event{Topic: events.TopicStudios})
	}
}

func (k *conn) view() Studio {
	k.mu.Lock()
	defer k.mu.Unlock()
	v := Studio{ID: k.c.ID, Name: k.c.Name, Host: k.c.Host, Port: k.c.Port, Program: k.c.Program, State: StateDown}
	switch {
	case k.link != nil:
		v.State, v.Summary = StateConnected, k.summary
	case k.trying:
		v.State = StateConnecting
	}
	if k.link == nil && k.problem != nil {
		v.Problem, v.Waits = k.problem.Text, k.problem.Wait && !k.trying
	}
	return v
}

func (s *Service) conn(id string) (*conn, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k, ok := s.conns[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	return k, nil
}

// List is every Studio, in the order they were added.
func (s *Service) List(ctx context.Context) ([]Studio, error) {
	list, err := s.Store.ConnectedStudios(ctx)
	if err != nil {
		return nil, err
	}
	out := []Studio{}
	for _, c := range list {
		if k, err := s.conn(c.ID); err == nil {
			out = append(out, k.view())
		}
	}
	return out, nil
}

// New is a Studio to add.
type New struct {
	Name    string // empty names it after its host
	Host    string
	Port    int // 0 is DefaultPort
	Program string
}

// Add connects to a Studio and keeps it. One that doesn't connect isn't kept, and the error, a
// Problem, says why.
func (s *Service) Add(ctx context.Context, n New) (Studio, error) {
	n.Name, n.Host, n.Program = cleanName(n.Name), strings.TrimSpace(n.Host), strings.TrimSpace(n.Program)
	if n.Port == 0 {
		n.Port = DefaultPort
	}
	switch {
	case !hostPattern.MatchString(n.Host):
		return Studio{}, invalid("give the name you use with ssh, such as nas or me@nas.lan")
	case n.Program != "" && !programPattern.MatchString(n.Program):
		return Studio{}, invalid("the studio command is a path without spaces, such as ~/.local/bin/studio")
	case n.Port < 1 || n.Port > 65535:
		return Studio{}, invalid("the port is a number up to 65535")
	}
	if n.Name == "" {
		n.Name = cleanName(shortHost(n.Host))
	}
	s.adds.Lock()
	defer s.adds.Unlock()
	list, err := s.Store.ConnectedStudios(ctx)
	if err != nil {
		return Studio{}, err
	}
	if len(list) >= maxStudios {
		return Studio{}, invalid("that is as many Studios as this one connects to")
	}
	var ids []string
	for _, c := range list {
		if c.Host == n.Host {
			return Studio{}, invalid("the Studio on " + c.Host + " is there already, as " + c.Name)
		}
		ids = append(ids, c.ID)
	}
	c := store.ConnectedStudio{ID: newID(n.Name, ids), Name: n.Name, Host: n.Host, Port: n.Port, Program: n.Program, CreatedAt: time.Now()}
	l, err := s.dial(ctx, c, "")
	if err != nil {
		return Studio{}, err
	}
	if err := s.Store.AddConnectedStudio(ctx, c); err != nil {
		l.logout()
		l.close()
		return Studio{}, err
	}
	s.mu.Lock()
	s.keepLocked(c, l)
	k := s.conns[c.ID]
	s.mu.Unlock()
	s.tell()
	return k.view(), nil
}

func cleanName(name string) string {
	// What isn't seen goes too: it can turn the rest around.
	name = strings.Join(strings.FieldsFunc(name, func(r rune) bool { return unicode.IsSpace(r) || !unicode.IsGraphic(r) }), " ")
	if r := []rune(name); len(r) > maxName {
		name = strings.TrimSpace(string(r[:maxName]))
	}
	return name
}

// shortHost is the computer's own name in what ssh is given: nas for me@nas.lan.
func shortHost(host string) string {
	if i := strings.LastIndexByte(host, '@'); i >= 0 {
		host = host[i+1:]
	}
	if net.ParseIP(host) != nil {
		return host
	}
	host, _, _ = strings.Cut(host, ".")
	return host
}

// newID makes the name in a Studio's address from its name.
func newID(name string, taken []string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else if b.Len() > 0 && !strings.HasSuffix(b.String(), "-") {
			b.WriteByte('-')
		}
	}
	id := b.String()
	id = strings.Trim(id[:min(len(id), 30)], "-")
	if id == "" {
		id = "other"
	}
	for n, base := 2, id; slices.Contains(taken, id); n++ {
		id = base + "-" + strconv.Itoa(n)
	}
	return id
}

// Rename changes the name a Studio is shown by. Its address stays.
func (s *Service) Rename(ctx context.Context, id, name string) (Studio, error) {
	if name = cleanName(name); name == "" {
		return Studio{}, invalid("give it a name")
	}
	k, err := s.conn(id)
	if err != nil {
		return Studio{}, err
	}
	if err := s.Store.RenameConnectedStudio(ctx, id, name); err != nil {
		return Studio{}, err
	}
	k.mu.Lock()
	k.c.Name = name
	k.mu.Unlock()
	s.tell()
	return k.view(), nil
}

// Remove forgets a Studio and ends its connection, and the pages open from it.
func (s *Service) Remove(ctx context.Context, id string) error {
	if err := s.Store.DeleteConnectedStudio(ctx, id); err != nil {
		return err
	}
	s.mu.Lock()
	k := s.conns[id]
	delete(s.conns, id)
	s.mu.Unlock()
	if k != nil {
		k.cancel()
		<-k.ended
	}
	s.tell()
	return nil
}

// Connect tries now, if the Studio isn't connected, and returns once it is or isn't.
func (s *Service) Connect(ctx context.Context, id string) (Studio, error) {
	k, err := s.conn(id)
	if err != nil {
		return Studio{}, err
	}
	k.mu.Lock()
	wait := k.link == nil
	changed, tried := k.changed, k.trying
	k.mu.Unlock()
	if !wait {
		return k.view(), nil
	}
	if !tried {
		k.poke()
	}
	for {
		select {
		case <-ctx.Done():
			return k.view(), ctx.Err()
		case <-k.ended:
			return Studio{}, store.ErrNotFound
		case <-changed:
		}
		k.mu.Lock()
		settled := k.link != nil || !k.trying
		changed = k.changed
		k.mu.Unlock()
		if settled {
			return k.view(), nil
		}
	}
}

func (k *conn) poke() {
	select {
	case k.wake <- struct{}{}:
	default:
	}
}

// Open connects to a Studio and returns the address that opens it in a browser with session's
// login, once. next is the page there.
func (s *Service) Open(ctx context.Context, id, session, next string) (string, error) {
	v, err := s.Connect(ctx, id)
	if err != nil {
		return "", err
	}
	if v.State != StateConnected {
		return "", &Problem{Text: v.Problem, Wait: v.Waits}
	}
	host := s.host(id)
	token, err := s.Auth.IssueStudio(host, session)
	if err != nil {
		return "", err
	}
	u := url.URL{Scheme: "http", Host: host, Path: webauth.StudioLoginPath, RawQuery: url.Values{"token": {token}, "next": {next}}.Encode()}
	return u.String(), nil
}

// host is a Studio's address here.
func (s *Service) host(id string) string {
	_, port, _ := net.SplitHostPort(s.Addr)
	return webauth.StudioHost(id, port)
}
