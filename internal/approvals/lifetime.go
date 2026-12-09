package approvals

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// How long an answer holds. Every kind words it the same way; a kind offers the ones it can
// keep (docs/design/gates-and-grants.md#lifetimes).
const (
	Once    = "once"    // this request only: nothing is kept
	Session = "session" // until the run ends: the computer stops, or the browser's session
	Always  = "always"  // until someone removes it
	// Timed is the class of an answer for a time, in a kind's list of lifetimes. A decision
	// writes the time itself, such as 1h.
	Timed = "time"
)

// MaxFor is the longest time an answer for a time holds.
const MaxFor = 30 * 24 * time.Hour

// Lifetime is how long an answer holds: Once, Session, Always, or For a time.
type Lifetime struct {
	Kind string        // Once, Session or Always; empty with For
	For  time.Duration // an answer for a time, such as an hour
}

// ErrLifetime marks a lifetime that can't be read or isn't allowed.
var ErrLifetime = errors.New("unknown lifetime")

// ParseLifetime reads a lifetime as the API and the command line write it: "once", "session",
// "always", or a time such as "1h", "30m" or "2h30m", a minute at least and MaxFor at most.
// Empty is the zero Lifetime, which leaves the choice to the kind.
func ParseLifetime(s string) (Lifetime, error) {
	switch s = strings.TrimSpace(strings.ToLower(s)); s {
	case "":
		return Lifetime{}, nil
	case Once, Session, Always:
		return Lifetime{Kind: s}, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return Lifetime{}, fmt.Errorf("%w %q: use once, session, always or a time such as 1h", ErrLifetime, s)
	}
	if d < time.Minute || d > MaxFor {
		return Lifetime{}, fmt.Errorf("%w %q: a time is a minute at least and 30 days at most", ErrLifetime, s)
	}
	return Lifetime{For: d}, nil
}

// IsZero reports whether no lifetime was given.
func (l Lifetime) IsZero() bool { return l.Kind == "" && l.For == 0 }

// String writes the lifetime as ParseLifetime reads it.
func (l Lifetime) String() string {
	if l.For > 0 {
		return l.For.String()
	}
	return l.Kind
}

// Class is the lifetime's entry in a kind's list: Once, Session, Always or Timed. Empty for
// the zero Lifetime.
func (l Lifetime) Class() string {
	if l.For > 0 {
		return Timed
	}
	return l.Kind
}

// Expiry is when an answer given at now stops holding, or nil for one that isn't for a time.
func (l Lifetime) Expiry(now time.Time) *time.Time {
	if l.For <= 0 {
		return nil
	}
	t := now.Add(l.For)
	return &t
}
