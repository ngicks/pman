package cmdman

import (
	"testing"
	"time"

	"gotest.tools/v3/assert"

	"github.com/ngicks/cmdman/common/model"
)

func TestCreateReplaceRequiresName(t *testing.T) {
	svc := NewService(testConfig(t, t.TempDir()))
	defer svc.Close()

	_, err := svc.Create(t.Context(), CreateRequest{
		Argv:    []string{"true"},
		Replace: true,
	})

	assert.ErrorContains(t, err, "replace requires a name")
}

func TestCreateStoresStopSettings(t *testing.T) {
	svc := NewService(testConfig(t, t.TempDir()))
	defer svc.Close()

	res, err := svc.Create(t.Context(), CreateRequest{
		Name:        "with-stop",
		Argv:        []string{"true"},
		StopTimeout: 30 * time.Second,
		StopCommand: []string{"kill", "-QUIT", "1"},
	})
	assert.NilError(t, err)
	out, err := svc.Inspect(t.Context(), res.ID)
	assert.NilError(t, err)
	assert.Assert(t, out.Config.StopTimeout != nil)
	assert.Equal(t, time.Duration(*out.Config.StopTimeout), 30*time.Second)
	assert.DeepEqual(t, out.Config.StopCommand, &model.StopCommand{
		Args: []string{"kill", "-QUIT", "1"},
	})

	res, err = svc.Create(t.Context(), CreateRequest{Name: "without-stop", Argv: []string{"true"}})
	assert.NilError(t, err)
	out, err = svc.Inspect(t.Context(), res.ID)
	assert.NilError(t, err)
	assert.Assert(t, out.Config.StopTimeout == nil)
	assert.Assert(t, out.Config.StopCommand == nil)
}

func TestCreateRejectsNegativeStopTimeout(t *testing.T) {
	svc := NewService(testConfig(t, t.TempDir()))
	defer svc.Close()

	_, err := svc.Create(t.Context(), CreateRequest{
		Argv:        []string{"true"},
		StopTimeout: -time.Second,
	})

	assert.ErrorContains(t, err, "stop_timeout must be positive")
}

func TestCreateRejectsAutoRemoveWithHooksThatCannotRun(t *testing.T) {
	for name, tc := range map[string]struct {
		hook    model.LifecycleHook
		wantErr string
	}{
		"resource": {
			hook: model.LifecycleHook{Name: "port", Resource: "port",
				Events: map[model.LifecycleEvent]model.LifecycleExec{
					model.LifecycleStartPre: {Args: []string{"alloc"}},
				}},
			wantErr: `hook "port": resource "port" is never released on an auto-remove command`,
		},
		"stop event": {
			hook: model.LifecycleHook{Name: "note",
				Events: map[model.LifecycleEvent]model.LifecycleExec{
					model.LifecycleStartPost: {Args: []string{"true"}},
					model.LifecycleStopPost:  {Args: []string{"true"}},
				}},
			wantErr: `hook "note": stop_post never runs on an auto-remove command`,
		},
		"remove event": {
			hook: model.LifecycleHook{Name: "note",
				Events: map[model.LifecycleEvent]model.LifecycleExec{
					model.LifecycleRemovePre: {Args: []string{"true"}},
				}},
			wantErr: `hook "note": remove_pre never runs on an auto-remove command`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			svc := NewService(testConfig(t, t.TempDir()))
			defer svc.Close()

			_, err := svc.Create(t.Context(), CreateRequest{
				Name:           "auto",
				Argv:           []string{"true"},
				AutoRemove:     true,
				LifecycleHooks: []model.LifecycleHook{tc.hook},
			})

			assert.ErrorContains(t, err, tc.wantErr)
			_, err = svc.Inspect(t.Context(), "auto")
			assert.Assert(t, err != nil, "a rejected create stores nothing")
		})
	}
}

func TestCreateAllowsAutoRemoveWithStartHooks(t *testing.T) {
	svc := NewService(testConfig(t, t.TempDir()))
	defer svc.Close()

	_, err := svc.Create(t.Context(), CreateRequest{
		Name:       "auto",
		Argv:       []string{"true"},
		AutoRemove: true,
		LifecycleHooks: []model.LifecycleHook{{Name: "note",
			Events: map[model.LifecycleEvent]model.LifecycleExec{
				model.LifecycleStartPost: {Args: []string{"true"}},
			}}},
	})

	assert.NilError(t, err)
}

func TestCreateReplaceRemovesTheHookedCommandFirst(t *testing.T) {
	svc := NewService(testConfig(t, t.TempDir()))
	defer svc.Close()
	hooks := []model.LifecycleHook{{Name: "note",
		Events: map[model.LifecycleEvent]model.LifecycleExec{
			model.LifecycleStartPost: {Args: []string{"true"}},
		}}}
	old, err := svc.Create(t.Context(), CreateRequest{
		Name: "web", Argv: []string{"true"}, LifecycleHooks: hooks,
	})
	assert.NilError(t, err)

	res, err := svc.Create(t.Context(), CreateRequest{
		Name: "web", Argv: []string{"true"}, LifecycleHooks: hooks, Replace: true,
	})

	assert.NilError(t, err)
	assert.Assert(t, res.ID != old.ID)
	out, err := svc.Inspect(t.Context(), "web")
	assert.NilError(t, err)
	assert.Equal(t, out.ID, res.ID)
	_, err = svc.Inspect(t.Context(), old.ID)
	assert.Assert(t, err != nil, "the replaced command is gone")
}
