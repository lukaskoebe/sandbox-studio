package approvals

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

type fakeEnvironments map[string]string

func (f fakeEnvironments) Environment(_ context.Context, id string) (store.Environment, error) {
	u, ok := f[id]
	if !ok {
		return store.Environment{}, errors.New("unreadable")
	}
	return store.Environment{ID: id, Unknown: u}, nil
}

func TestAsks(t *testing.T) {
	ctx := context.Background()
	envs := fakeEnvironments{"asks": store.UnknownAsk, "denies": store.UnknownDeny, "old": ""}
	for id, want := range map[string]bool{"asks": true, "denies": false, "old": true, "gone": true} {
		if got := Asks(ctx, envs, id); got != want {
			t.Errorf("Asks(%s) = %v, want %v", id, got, want)
		}
	}
	if !Asks(ctx, nil, "denies") {
		t.Error("without a reader, nobody is asked")
	}
	if msg := NotAsked("A connection to example.com:443"); !strings.HasPrefix(msg, "A connection to example.com:443 isn't allowed ahead") || !strings.Contains(msg, "asks nobody") {
		t.Errorf("NotAsked: %q", msg)
	}
}
