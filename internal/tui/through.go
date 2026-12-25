package tui

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	studios "github.com/lukaskoebe/sandbox-studio/internal/connected"
	"github.com/lukaskoebe/sandbox-studio/internal/webauth"
)

// ErrNoStudio is returned by ConnectThrough when this computer's Studio connects to none of that
// name.
var ErrNoStudio = errors.New("no such Studio in Settings → Other Studios")

// ConnectThrough opens a session with another computer's Studio that the one at addr connects to
// over SSH (docs/design/connected-studios.md), by its name there, its address's or its SSH name.
// It signs in at addr as the local owner, as Connect does, and goes on as a browser would: with a
// one-time ticket, to the address the other Studio has here. What it may do is what that
// connection may, everything.
func ConnectThrough(ctx context.Context, addr, control, name string) (*Client, error) {
	near, err := Connect(ctx, addr, control)
	if err != nil {
		return nil, err
	}
	c, err := near.through(ctx, addr, name)
	if err != nil {
		_ = near.Close(ctx)
		return nil, err
	}
	return c, nil
}

func (c *Client) through(ctx context.Context, addr, name string) (*Client, error) {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second) // it may have to connect first
	defer cancel()
	var list []studios.Studio
	if _, err := c.send(ctx, http.MethodGet, "/api/studios", nil, nil, &list); err != nil {
		return nil, err
	}
	id, err := pickStudio(list, name)
	if err != nil {
		return nil, err
	}
	var opened struct {
		URL string `json:"url"`
	}
	if _, err := c.send(ctx, http.MethodPost, "/api/studios/"+id+"/open", nil, map[string]string{}, &opened); err != nil {
		return nil, err
	}
	u, err := url.Parse(opened.URL)
	if err != nil {
		return nil, fmt.Errorf("Studio gave an address that doesn't parse: %w", err)
	}
	if got, ok := webauth.StudioID(u.Host); !ok || got != id || u.Scheme != "http" {
		return nil, errors.New("Studio gave an address that isn't that Studio's")
	}
	far := &Client{
		base: "http://" + u.Host, cookie: webauth.StudioCookie, near: c,
		http: &http.Client{
			// The name is this Studio's, whatever this system makes of a .localhost name.
			Transport: &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, addr)
			}},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	var page []byte
	resp, err := far.send(ctx, http.MethodGet, u.RequestURI(), nil, nil, &page)
	if err != nil {
		return nil, fmt.Errorf("Studio refused the session: %w", err)
	}
	for _, cookie := range resp.Cookies() {
		if cookie.Name == webauth.StudioCookie {
			far.session = cookie.Value
		}
	}
	if far.session == "" {
		return nil, errors.New("Studio did not start a session")
	}
	return far, nil
}

// pickStudio is the ID of the Studio that name means.
func pickStudio(list []studios.Studio, name string) (string, error) {
	name = strings.TrimSpace(name)
	var found, names []string
	for _, s := range list {
		if s.ID == name {
			return s.ID, nil
		}
		if strings.EqualFold(s.Name, name) || strings.EqualFold(s.Host, name) {
			found = append(found, s.ID)
		}
		names = append(names, s.ID)
	}
	switch {
	case len(found) == 1:
		return found[0], nil
	case len(found) > 1:
		return "", fmt.Errorf("%q could be %s: name one of them", name, strings.Join(found, " or "))
	case len(names) > 0:
		return "", fmt.Errorf("%w: it has %s", ErrNoStudio, strings.Join(names, ", "))
	}
	return "", ErrNoStudio
}
