package lifecycle

import (
	"slices"

	"github.com/ngicks/cmdman/common/model"
)

// The names differ from CMDMAN_HOOK_EVENT, CMDMAN_HOOK_TITLE and
// CMDMAN_HOOK_BODY, which the output hooks of [model.HookSet] get.
const (
	// ENV_CMDMAN_LIFECYCLE_HOOK_NAME is set in an exec command's environment to
	// the name of the hook it runs for.
	ENV_CMDMAN_LIFECYCLE_HOOK_NAME = "CMDMAN_LIFECYCLE_HOOK_NAME"
	// ENV_CMDMAN_LIFECYCLE_HOOK_EVENT is set in an exec command's environment to
	// the [model.LifecycleEvent] it runs for.
	ENV_CMDMAN_LIFECYCLE_HOOK_EVENT = "CMDMAN_LIFECYCLE_HOOK_EVENT"
	// ENV_CMDMAN_RESOURCE_KEY is set in the environment of a resource hook's
	// exec command to the resource key of its hook.
	ENV_CMDMAN_RESOURCE_KEY = "CMDMAN_RESOURCE_KEY"
	// ENV_CMDMAN_RESOURCE_VALUE is set in the environment of a resource hook's
	// exec command to the value recorded for the resource when it was
	// acquired, so the release event can dispose of it. It is empty before the
	// resource is acquired.
	ENV_CMDMAN_RESOURCE_VALUE = "CMDMAN_RESOURCE_VALUE"
)

// envWithAliases returns the entries "key=value" for key, followed by one
// entry per alias aliases names for key.
func envWithAliases(aliases map[string]string, key, value string) []string {
	out := []string{key + "=" + value}
	if alias, ok := aliases[key]; ok && alias != "" && alias != key {
		out = append(out, alias+"="+value)
	}
	return out
}

// hookEnv returns what an exec command gets on top of the owner's environment
// to run ev of h. The resource value is left out: it changes from run to run,
// while the rest is also what a holder keeps for the release hook.
func (r *Runner) hookEnv(
	ctx model.LifecycleContext,
	h model.LifecycleHook,
	ev model.LifecycleEvent,
) []string {
	env := slices.Concat(
		envWithAliases(ctx.EnvAliases, ENV_CMDMAN_LIFECYCLE_HOOK_NAME, h.Name),
		envWithAliases(ctx.EnvAliases, ENV_CMDMAN_LIFECYCLE_HOOK_EVENT, string(ev)),
	)
	if h.Resource != "" {
		env = append(env, envWithAliases(ctx.EnvAliases, ENV_CMDMAN_RESOURCE_KEY, h.Resource)...)
	}
	return append(env, r.env...)
}
