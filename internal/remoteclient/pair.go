package remoteclient

import (
	"bufio"
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/remote"
)

// PairOptions are what Pair needs: the remote Studio, and the terminal to ask the owner on.
type PairOptions struct {
	Origin string // as Origin returns it
	// Name is the device's name on the host; "Terminal on <this computer's name>" when empty.
	Name      string
	UserAgent string
	In        io.Reader
	Out       io.Writer
	Dial      DialFunc
	// Poll is how often Pair asks whether the host allowed the pairing; 3 s when zero, as the
	// pairing page asks.
	Poll time.Duration
}

// Paired is a pairing Pair made: what the Store keeps.
type Paired struct {
	Origin string
	Name   string
	CA     *x509.Certificate
	Cookie string // the device cookie's value
}

// errWrongCode is a code the host didn't open.
var errWrongCode = errors.New("that code is wrong")

// Pair pairs this computer with the Studio at o.Origin, asking the owner on o.In and o.Out:
//
//  1. it fetches the listener's CA and shows its words, which the owner compares with
//     Settings → Remote access on the host; only a yes goes on, and the CA is pinned;
//  2. it asks for the 8-character code the host shows under Add a device, and claims the
//     pairing with it, over TLS that trusts the pinned CA alone;
//  3. it shows the two match words, which the host shows too, and waits for the host's Allow;
//     the answer to the claim's next look carries the device cookie.
func Pair(ctx context.Context, o PairOptions) (Paired, error) {
	in := bufio.NewReader(o.In)
	out := o.Out
	if o.Name == "" {
		o.Name = DefaultName()
	}
	fmt.Fprintf(out, "Fetching the certificate of %s…\n", o.Origin)
	ca, err := FetchCA(ctx, o.Origin, o.UserAgent, o.Dial)
	if err != nil {
		return Paired{}, err
	}
	fmt.Fprintf(out, "\nIts certificate's words:\n\n    %s\n\n", strings.Join(Words(ca), " "))
	fmt.Fprintf(out, "(SHA-256 %s)\n\n", Fingerprint(ca))
	fmt.Fprintln(out, "On the computer running Studio, open Settings → Remote access: its Certificate shows six words.")
	ok, err := askYes(in, out, "Are they the same? [y/N] ")
	if err != nil {
		return Paired{}, err
	}
	if !ok {
		return Paired{}, errors.New("not paired: the words differ, so this may not be your Studio, or someone is in between. Don't pair over this network")
	}
	t, err := Transport(o.Origin, ca, o.Dial)
	if err != nil {
		return Paired{}, err
	}
	defer t.CloseIdleConnections()
	c := &pairClient{origin: o.Origin, ua: o.UserAgent, http: &http.Client{Transport: t, Timeout: 20 * time.Second, CheckRedirect: noRedirect}}

	fmt.Fprintln(out, "\nNow choose Add a device there, then Next. It shows an 8-character code.")
	var claim claimed
	for {
		code, err := ask(in, out, "Code: ")
		if err != nil {
			return Paired{}, err
		}
		if code == "" {
			continue
		}
		claim, err = c.claim(ctx, code, o.Name)
		if errors.Is(err, errWrongCode) {
			fmt.Fprintln(out, "That code is wrong. Check it on the computer running Studio and type it again.")
			continue
		}
		if err != nil {
			return Paired{}, err
		}
		break
	}
	fmt.Fprintf(out, "\nThe computer running Studio now asks whether %q may pair. Both show two words:\n\n    %s\n\n",
		o.Name, strings.Join(claim.Words, " "))
	fmt.Fprintln(out, "Choose Allow there if it shows the same two. Waiting… (Ctrl-C stops)")
	cookie, err := c.wait(ctx, claim, o.Poll)
	if err != nil {
		return Paired{}, err
	}
	return Paired{Origin: o.Origin, Name: o.Name, CA: ca, Cookie: cookie}, nil
}

// DefaultName is a terminal's name on the host: "Terminal on" this computer's name.
func DefaultName() string {
	if h, err := os.Hostname(); err == nil && h != "" {
		if short, _, ok := strings.Cut(h, "."); ok && short != "" {
			h = short
		}
		return "Terminal on " + h
	}
	return "Terminal"
}

// claimed is the host's answer to a claim.
type claimed struct {
	Claim     string    `json:"claim"`
	Words     []string  `json:"words"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// pairClient makes the pairing's requests, as the pairing page makes them.
type pairClient struct {
	origin, ua string
	http       *http.Client
}

func (c *pairClient) post(ctx context.Context, path string, in any) (*http.Response, []byte, error) {
	body, err := json.Marshal(in)
	if err != nil {
		return nil, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.origin+path, bytes.NewReader(body))
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	// The listener takes a POST only with its own origin, as a browser on its page sends.
	req.Header.Set("Origin", c.origin)
	req.Header.Set("User-Agent", c.ua)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, nil, unreachable(c.origin, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	return resp, data, err
}

// claim claims the open pairing with the code the host shows.
func (c *pairClient) claim(ctx context.Context, code, name string) (claimed, error) {
	resp, data, err := c.post(ctx, "/api/pair/claim", map[string]string{"code": code, "name": name})
	if err != nil {
		return claimed{}, err
	}
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized:
		return claimed{}, errWrongCode
	default:
		return claimed{}, problem(resp.StatusCode, data)
	}
	var out claimed
	if err := json.Unmarshal(data, &out); err != nil || out.Claim == "" {
		return claimed{}, errors.New("the remote Studio answered the claim with nothing to wait on")
	}
	return out, nil
}

// wait asks after the claim every poll until the host allows or denies it, and returns the
// device cookie the allowed claim carries. It backs off when the listener says it is asked too
// often, and keeps asking through a dropped connection until the host's time to allow is up.
func (c *pairClient) wait(ctx context.Context, cl claimed, poll time.Duration) (string, error) {
	if poll <= 0 {
		poll = 3 * time.Second
	}
	every := poll
	deadline := cl.ExpiresAt.Add(30 * time.Second)
	if cl.ExpiresAt.IsZero() {
		deadline = time.Now().Add(3 * time.Minute)
	}
	for {
		resp, data, err := c.post(ctx, "/api/pair/status", map[string]string{"claim": cl.Claim})
		switch {
		case ctx.Err() != nil:
			return "", ctx.Err()
		case err != nil:
			// A dropped connection: ask again, up to the deadline.
		case resp.StatusCode == http.StatusTooManyRequests:
			every = min(every*2, time.Minute)
		case resp.StatusCode != http.StatusOK:
			return "", problem(resp.StatusCode, data)
		default:
			every = poll
			var st struct {
				State string `json:"state"`
			}
			if err := json.Unmarshal(data, &st); err != nil {
				return "", errors.New("the remote Studio's answer can't be read")
			}
			switch st.State {
			case remote.PairingAllowed:
				for _, ck := range resp.Cookies() {
					if ck.Name == remote.DeviceCookie && ck.Value != "" {
						return ck.Value, nil
					}
				}
				return "", errors.New("the host allowed the pairing, but its cookie went elsewhere: start again with Add a device")
			case remote.PairingClosed:
				return "", errors.New("not paired: the host denied it, or its time ran out. Start again with Add a device")
			}
		}
		if time.Now().After(deadline) {
			if err != nil {
				return "", err
			}
			return "", errors.New("not paired: the host didn't allow it in time. Start again with Add a device")
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(every):
		}
	}
}

// problem reads an error answer of the listener: its problem detail, or the status.
func problem(status int, body []byte) error {
	var p struct {
		Title  string `json:"title"`
		Detail string `json:"detail"`
	}
	if json.Unmarshal(body, &p) == nil && p.Detail != "" {
		return errors.New(p.Detail)
	}
	if text := strings.TrimSpace(string(body)); text != "" && len(text) < 300 && !strings.HasPrefix(text, "{") {
		return fmt.Errorf("the remote Studio refused: %s (HTTP %d)", text, status)
	}
	return fmt.Errorf("the remote Studio refused (HTTP %d)", status)
}

// ask prints prompt and reads one line.
func ask(in *bufio.Reader, out io.Writer, prompt string) (string, error) {
	fmt.Fprint(out, prompt)
	line, err := in.ReadString('\n')
	if err != nil && (line == "" || !errors.Is(err, io.EOF)) {
		if errors.Is(err, io.EOF) {
			return "", errors.New("not paired: no answer")
		}
		return "", err
	}
	return strings.TrimSpace(line), nil
}

// askYes asks a yes-or-no question; anything but y or yes is a no.
func askYes(in *bufio.Reader, out io.Writer, prompt string) (bool, error) {
	a, err := ask(in, out, prompt)
	if err != nil {
		return false, err
	}
	a = strings.ToLower(a)
	return a == "y" || a == "yes", nil
}
