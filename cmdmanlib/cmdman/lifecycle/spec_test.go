package lifecycle_test

import (
	"testing"

	"gotest.tools/v3/assert"

	"github.com/ngicks/cmdman/cmdmanlib/cmdman/lifecycle"
	"github.com/ngicks/cmdman/common/model"
)

func TestParseHooks(t *testing.T) {
	hooks, unknown, err := lifecycle.ParseHooks([]byte(`
- name: scratch
  resource: scratch
  create_pre: [mktemp, -d]
  remove_post:
    args: [sh, -c, 'rm -rf "$CMDMAN_RESOURCE_VALUE"']
    on_error: ignore
    retries: 3
  colour: blue
- name: notify
  start_post: [echo, up]
  aaa: 1
`))

	assert.NilError(t, err)
	assert.DeepEqual(t, hooks, []model.LifecycleHook{
		{
			Name:     "scratch",
			Resource: "scratch",
			Events: map[model.LifecycleEvent]model.LifecycleExec{
				model.LifecycleCreatePre: {
					Args: []string{"mktemp", "-d"}, OnError: model.OnErrorFail,
				},
				model.LifecycleRemovePost: {
					Args:    []string{"sh", "-c", `rm -rf "$CMDMAN_RESOURCE_VALUE"`},
					OnError: model.OnErrorIgnore,
				},
			},
		},
		{
			Name: "notify",
			Events: map[model.LifecycleEvent]model.LifecycleExec{
				model.LifecycleStartPost: {
					Args: []string{"echo", "up"}, OnError: model.OnErrorFail,
				},
			},
		},
	})
	assert.DeepEqual(t, unknown, []lifecycle.UnknownField{
		{Hook: "scratch", Field: "colour"},
		{Hook: "scratch", Event: model.LifecycleRemovePost, Field: "retries"},
		{Hook: "notify", Field: "aaa"},
	})
	assert.Equal(t, unknown[1].String(), `hook "scratch": remove_post: unknown field "retries"`)
}

func TestParseHooksJSON(t *testing.T) {
	hooks, unknown, err := lifecycle.ParseHooks(
		[]byte(`[{"name": "a", "stop_pre": {"args": ["true"], "on_error": "continue"}}]`))

	assert.NilError(t, err)
	assert.Equal(t, len(unknown), 0)
	assert.Equal(t, hooks[0].Events[model.LifecycleStopPre].OnError, model.OnErrorContinue)
}

func TestParseHooksInvalid(t *testing.T) {
	for name, tc := range map[string]struct {
		src     string
		wantErr string
	}{
		"not a list":     {`name: a`, "decode lifecycle hooks"},
		"no name":        {`[{start_pre: [true]}]`, "hooks[0]: name is required"},
		"no event":       {`[{name: a}]`, `hook "a": no lifecycle event is set`},
		"bad on_error":   {`[{name: a, start_pre: {args: [x], on_error: x}}]`, "unknown on_error"},
		"scalar event":   {`[{name: a, start_pre: true}]`, "argv list or a mapping"},
		"duplicate name": {`[{name: a, start_pre: [x]}, {name: a, stop_pre: [x]}]`, "more than one"},
		"two acquires": {
			`[{name: a, resource: r, start_pre: [x], create_pre: [y]}]`,
			"more than one acquire event",
		},
	} {
		t.Run(name, func(t *testing.T) {
			_, _, err := lifecycle.ParseHooks([]byte(tc.src))
			assert.ErrorContains(t, err, tc.wantErr)
		})
	}
}
