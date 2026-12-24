package config

import (
	"strconv"
	"strings"

	"github.com/ngicks/pman/common/model"
)

const (
	// ENV_PMAN_HOOK_EVENT names the event kind that triggered a hook run
	// (see model.HookEvent).
	ENV_PMAN_HOOK_EVENT = "PMAN_HOOK_EVENT"
	// ENV_PMAN_HOOK_TITLE carries the window title for a title event and the
	// notification title for a notification event. It is empty otherwise.
	ENV_PMAN_HOOK_TITLE = "PMAN_HOOK_TITLE"
	// ENV_PMAN_HOOK_BODY carries a notification's message. It is empty for
	// every other event.
	ENV_PMAN_HOOK_BODY = "PMAN_HOOK_BODY"
	// ENV_PMAN_MAIN_PID carries the pid of the supervised command's own
	// process to its stop command. It is empty when that process has already
	// exited.
	ENV_PMAN_MAIN_PID = "PMAN_MAIN_PID"
)

// HookEventEnv is the event data a hook process receives. Fields the event does
// not carry are exported as empty strings, so a hook script can read all three
// without checking whether they exist.
type HookEventEnv struct {
	Event model.HookEvent
	Title string
	Body  string
}

// WithHookEventEnv strips any caller-supplied PMAN_HOOK_* variables from env
// and appends the ones describing the event that triggered the hook. The caller
// passes an env that already went through [WithCommandContextEnv], so a hook
// carries the ENV_PMAN_* command context even when the command itself keeps
// an outer pman's values.
func WithHookEventEnv(env []string, ev HookEventEnv) []string {
	prefixes := []string{
		ENV_PMAN_HOOK_EVENT + "=",
		ENV_PMAN_HOOK_TITLE + "=",
		ENV_PMAN_HOOK_BODY + "=",
	}

	out := make([]string, 0, len(env)+len(prefixes))
	for _, entry := range env {
		if hasAnyPrefix(entry, prefixes) {
			continue
		}
		out = append(out, entry)
	}
	return append(
		out,
		ENV_PMAN_HOOK_EVENT+"="+string(ev.Event),
		ENV_PMAN_HOOK_TITLE+"="+ev.Title,
		ENV_PMAN_HOOK_BODY+"="+ev.Body,
	)
}

// WithStopCommandEnv strips any caller-supplied PMAN_MAIN_PID from env and
// appends the one naming mainPID, left empty when mainPID is not positive. The
// caller passes an env that already went through [WithCommandContextEnv], so a
// stop command carries the same ENV_PMAN_* command context a hook does.
func WithStopCommandEnv(env []string, mainPID int) []string {
	prefix := ENV_PMAN_MAIN_PID + "="
	out := make([]string, 0, len(env)+1)
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			continue
		}
		out = append(out, entry)
	}
	value := ""
	if mainPID > 0 {
		value = strconv.Itoa(mainPID)
	}
	return append(out, prefix+value)
}

// WithCommandContextEnv strips any caller-supplied ENV_PMAN_* variables from
// env and appends the ones describing the command's own context (data/runtime
// dirs, store selection, per-command dir, id, and name). An empty name is still exported, so an
// unnamed command does not inherit the name of an outer pman's command.
func WithCommandContextEnv(env []string, cfg Config, id, name, commandDir string) []string {
	prefixes := []string{
		ENV_PMAN_DATA_DIR + "=",
		ENV_PMAN_RUNTIME_DIR + "=",
		ENV_PMAN_TRANSIENT_STORE + "=",
		ENV_PMAN_CMD_DATA_DIR + "=",
		ENV_PMAN_CMD_ID + "=",
		ENV_PMAN_CMD_NAME + "=",
	}

	out := make([]string, 0, len(env)+len(prefixes))
	for _, entry := range env {
		if hasAnyPrefix(entry, prefixes) {
			continue
		}
		out = append(out, entry)
	}
	return append(
		out,
		ENV_PMAN_DATA_DIR+"="+cfg.DataDir,
		ENV_PMAN_RUNTIME_DIR+"="+cfg.RuntimeDir,
		ENV_PMAN_TRANSIENT_STORE+"="+strconv.FormatBool(cfg.TransientStore),
		ENV_PMAN_CMD_DATA_DIR+"="+commandDir,
		ENV_PMAN_CMD_ID+"="+id,
		ENV_PMAN_CMD_NAME+"="+name,
	)
}

func hasAnyPrefix(s string, prefixes []string) bool {
	for _, prefix := range prefixes {
		if strings.HasPrefix(s, prefix) {
			return true
		}
	}
	return false
}
