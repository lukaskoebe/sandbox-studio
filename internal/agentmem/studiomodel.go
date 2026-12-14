package agentmem

import (
	"context"
	"errors"
	"fmt"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/teammates"
)

// Studio's own model (docs/teammates-providers.md, Studio's own model): the provider whose
// utility model does Studio's own work in an environment, such as memory's learning and
// tidying, the Assisted reviewer, the Lead's day summary and MCP tools' sentences. Its choice
// is StudioModelAuto, StudioModelOff or a provider's ID.
const (
	// StudioModelAuto takes the provider of the oldest teammate whose provider has a utility
	// model, as Studio did before the setting.
	StudioModelAuto = ""
	// StudioModelOff: Studio's own work that needs a model doesn't run.
	StudioModelOff = "off"
)

// ErrNotStudioModel: the provider chosen as Studio's own model has no utility model. A Claude
// subscription that signs in inside its computer never has one: Studio can't call it.
var ErrNotStudioModel = errors.New("this provider can't be Studio's own model")

func studioModelKey(env string) string { return "studio_model:" + env }

// StudioModelChoice is the environment's choice: StudioModelAuto, StudioModelOff or a
// provider's ID.
func StudioModelChoice(ctx context.Context, st *store.Store, env string) (string, error) {
	v, err := st.Setting(ctx, studioModelKey(env))
	if errors.Is(err, store.ErrNotFound) {
		return StudioModelAuto, nil
	}
	return string(v), err
}

// SetStudioModel stores the environment's choice. A provider must have a utility model.
func SetStudioModel(ctx context.Context, st *store.Store, env, choice string) error {
	if choice != StudioModelAuto && choice != StudioModelOff {
		prov, err := st.Provider(ctx, env, choice)
		if err != nil {
			return err
		}
		if _, ok := utilityModelOf(prov); !ok || teammates.TerminalOnly(prov.Kind) {
			return fmt.Errorf("%w: %s", ErrNotStudioModel, prov.Name)
		}
	}
	return st.SetSetting(ctx, studioModelKey(env), []byte(choice))
}

// chosenUtility is the provider the environment chose, when it chose one: ok is false for
// Off, and for a provider that is gone or can't be called (yet). auto is true when nothing
// was chosen.
func chosenUtility(ctx context.Context, st *store.Store, env string) (prov store.Provider, ok, auto bool, err error) {
	choice, err := StudioModelChoice(ctx, st, env)
	if err != nil || choice == StudioModelAuto {
		return prov, false, err == nil, err
	}
	if choice == StudioModelOff {
		return prov, false, false, nil
	}
	if prov, err = st.Provider(ctx, env, choice); errors.Is(err, store.ErrNotFound) {
		return prov, false, false, nil
	} else if err != nil {
		return prov, false, false, err
	}
	_, ok = UtilityFor(prov)
	return prov, ok, false, nil
}
