package api

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/lukaskoebe/sandbox-studio/internal/events"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

const (
	// maxLiveChats is how many chats one socket follows at once.
	maxLiveChats = 32
	// livePing is how often the socket checks that its tab is still there.
	livePing = 20 * time.Second
)

// liveIn is a message from the tab: follow a chat from a rev, or stop following it. Sub is the
// tab's name for that follow, which the chat's events carry back.
type liveIn struct {
	Type  string `json:"type"` // follow, unfollow, ping
	Sub   int64  `json:"sub"`
	Env   string `json:"env,omitempty"`
	Chat  string `json:"chat,omitempty"`
	After int64  `json:"after,omitempty"`
}

// liveChange is a change notice, as /api/events sends it.
type liveChange struct {
	Type   string       `json:"type"` // change
	Change events.Event `json:"change"`
}

// liveChatEvent is an event of a followed chat, as its stream sends it (streamChat).
type liveChatEvent struct {
	Type  string `json:"type"` // chat
	Sub   int64  `json:"sub"`
	Event string `json:"event"`
	Rev   int64  `json:"rev"`
	Data  any    `json:"data"`
}

// liveEnd says a follow ended by itself: the chat is gone (404) or couldn't be read.
type liveEnd struct {
	Type   string `json:"type"` // end
	Sub    int64  `json:"sub"`
	Status int    `json:"status"`
	Error  string `json:"error"`
}

// live is the web UI's socket, one per tab (web/src/lib/live.ts): the change notices of
// /api/events, and the chats the tab follows with the events of their streams, over one
// connection. Studio speaks HTTP/1.1, on loopback and over remote access, and there a browser
// keeps six connections to it for all its tabs; an event stream for each tab and one for each
// chat open in it took them all, and the next stream or request waited. Browsers keep
// WebSockets apart from those six.
//
// Studio subscribes to the notices before the socket opens, so a tab sees every change from
// its open on. A tab that falls behind on them loses the socket, like /api/events, and opens it
// again. The tab sends {"type":"follow","sub":N,"env":…,"chat":…,"after":rev} and
// {"type":"unfollow","sub":N}, and {"type":"ping"}, which {"type":"pong"} answers: a phone's page
// that was away asks whether its socket still works. Studio sends {"type":"change","change":…},
// {"type":"chat","sub":N,"event":…,"rev":…,"data":…} and {"type":"end","sub":N,"status":…}.
func (s *Server) live(w http.ResponseWriter, r *http.Request) {
	if !socketOrigin(w, r) {
		return
	}
	changes, unsubscribe := s.Bus.Subscribe()
	defer unsubscribe()
	defer s.Bus.Watch()()
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer c.CloseNow()
	// Every write uses ctx: a write whose context ends closes the socket.
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	send := func(v any) bool {
		if err := wsjson.Write(ctx, c, v); err != nil {
			cancel()
			return false
		}
		return true
	}

	go func() {
		defer cancel()
		for {
			select {
			case <-ctx.Done():
				return
			case e, ok := <-changes:
				if !ok {
					c.Close(websocket.StatusTryAgainLater, "fell behind")
					return
				}
				if !send(liveChange{Type: "change", Change: e}) {
					return
				}
			}
		}
	}()
	go func() {
		defer cancel()
		tick := time.NewTicker(livePing)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
			pctx, done := context.WithTimeout(ctx, livePing/2)
			err := c.Ping(pctx)
			done()
			if err != nil {
				return
			}
		}
	}()

	var mu sync.Mutex
	follows := map[int64]context.CancelFunc{}
	defer func() {
		mu.Lock()
		defer mu.Unlock()
		for _, stop := range follows {
			stop()
		}
	}()
	for {
		var in liveIn
		if err := wsjson.Read(ctx, c, &in); err != nil {
			return
		}
		if in.Type == "ping" {
			send(map[string]string{"type": "pong"})
			continue
		}
		mu.Lock()
		if stop, ok := follows[in.Sub]; ok {
			stop()
			delete(follows, in.Sub)
		}
		full := len(follows) >= maxLiveChats
		var fctx context.Context
		if in.Type == "follow" && !full {
			var stop context.CancelFunc
			fctx, stop = context.WithCancel(ctx)
			follows[in.Sub] = stop
		}
		mu.Unlock()
		switch {
		case in.Type != "follow":
		case full:
			send(liveEnd{Type: "end", Sub: in.Sub, Status: http.StatusTooManyRequests, Error: "too many chats followed"})
		default:
			go func() {
				status, msg := s.followChat(fctx, in, send)
				mu.Lock()
				// Ended by the tab (unfollowed, or followed again) or with the socket: nothing to say.
				mine := fctx.Err() == nil
				if mine {
					follows[in.Sub]()
					delete(follows, in.Sub)
				}
				mu.Unlock()
				if mine {
					send(liveEnd{Type: "end", Sub: in.Sub, Status: status, Error: msg})
				}
			}()
		}
	}
}

// followChat sends the chat's events from in.After on, as its stream would, until ctx ends or
// the chat can't be read, and says why it couldn't. send writes with the socket's context, not
// ctx: an unfollow ends ctx, which must not close the socket.
func (s *Server) followChat(ctx context.Context, in liveIn, send func(any) bool) (status int, msg string) {
	chats, err := s.chats()
	if err != nil {
		return http.StatusServiceUnavailable, "chats are not available"
	}
	feed, err := s.openChatFeed(ctx, chats, in.Env, in.Chat, in.After)
	if err == nil {
		defer feed.close()
	}
	for err == nil {
		sent := true
		feed.emit(func(event string, rev int64, v any) {
			sent = sent && ctx.Err() == nil && send(liveChatEvent{Type: "chat", Sub: in.Sub, Event: event, Rev: rev, Data: v})
		})
		if !sent {
			return 0, ""
		}
		select {
		case <-ctx.Done():
			return 0, ""
		case <-feed.wake:
		}
		err = feed.read(ctx)
	}
	switch {
	case ctx.Err() != nil:
		return 0, ""
	case errors.Is(err, store.ErrNotFound):
		return http.StatusNotFound, "no such chat"
	}
	return http.StatusInternalServerError, err.Error()
}
