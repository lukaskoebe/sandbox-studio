package approvals

import (
	"context"
	"fmt"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// Environments reads an environment; *store.Store is one.
type Environments interface {
	Environment(ctx context.Context, id string) (store.Environment, error)
}

// Asks reports whether an environment asks a person about a request that nothing has
// answered: no standing answer, nothing the environment allows without asking, no reviewer.
// It does, unless it is set to deny them (store.UnknownDeny): then the request is recorded
// as any other, and the action fails at once instead of being held
// (docs/approvals.md#nobody-to-ask). An environment that can't be read asks: a held action
// can still be answered, a failed one can't.
func Asks(ctx context.Context, r Environments, envID string) bool {
	if r == nil {
		return true
	}
	e, err := r.Environment(ctx, envID)
	return err != nil || e.Unknown != store.UnknownDeny
}

// NotAsked is what the one who asked hears in an environment that asks nobody: what wasn't
// allowed, that waiting won't help, and that the request is on record.
func NotAsked(what string) string {
	return fmt.Sprintf("%s isn't allowed ahead, and this environment asks nobody: it denies whatever nothing allows yet. "+
		"The request is recorded for the user. Retrying won't help until they have allowed it", what)
}
