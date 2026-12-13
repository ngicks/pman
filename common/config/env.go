package config

import (
	"strconv"
	"strings"

	"github.com/ngicks/cmdman/common/model"
)

const (
	// ENV_CMDMAN_HOOK_EVENT names the event kind that triggered a hook run
	// (see model.HookEvent).
	ENV_CMDMAN_HOOK_EVENT = "CMDMAN_HOOK_EVENT"
	// ENV_CMDMAN_HOOK_TITLE carries the window title for a title event and the
	// notification title for a notification event. It is empty otherwise.
	ENV_CMDMAN_HOOK_TITLE = "CMDMAN_HOOK_TITLE"
	// ENV_CMDMAN_HOOK_BODY carries a notification's message. It is empty for
	// every other event.
	ENV_CMDMAN_HOOK_BODY = "CMDMAN_HOOK_BODY"
	// ENV_CMDMAN_MAIN_PID carries the pid of the supervised command's own
	// process to its stop command. It is empty when that process has already
	// exited.
	ENV_CMDMAN_MAIN_PID = "CMDMAN_MAIN_PID"
)

// HookEventEnv is the event data a hook process receives. Fields the event does
// not carry are exported as empty strings, so a hook script can read all three
// without checking whether they exist.
type HookEventEnv struct {
	Event model.HookEvent
	Title string
	Body  string
}

// WithHookEventEnv strips any caller-supplied CMDMAN_HOOK_* variables from env
// and appends the ones describing the event that triggered the hook. The caller
// passes an env that already went through [WithCommandContextEnv], so a hook
// carries the ENV_CMDMAN_* command context even when the command itself keeps
// an outer cmdman's values.
func WithHookEventEnv(env []string, ev HookEventEnv) []string {
	prefixes := []string{
		ENV_CMDMAN_HOOK_EVENT + "=",
		ENV_CMDMAN_HOOK_TITLE + "=",
		ENV_CMDMAN_HOOK_BODY + "=",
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
		ENV_CMDMAN_HOOK_EVENT+"="+string(ev.Event),
		ENV_CMDMAN_HOOK_TITLE+"="+ev.Title,
		ENV_CMDMAN_HOOK_BODY+"="+ev.Body,
	)
}

// WithStopCommandEnv strips any caller-supplied CMDMAN_MAIN_PID from env and
// appends the one naming mainPID, left empty when mainPID is not positive. The
// caller passes an env that already went through [WithCommandContextEnv], so a
// stop command carries the same ENV_CMDMAN_* command context a hook does.
func WithStopCommandEnv(env []string, mainPID int) []string {
	prefix := ENV_CMDMAN_MAIN_PID + "="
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

// WithCommandContextEnv strips any caller-supplied ENV_CMDMAN_* variables from
// env and appends the ones describing the command's own context (data/runtime
// dirs, per-command dir, id, and name). An empty name is still exported, so an
// unnamed command does not inherit the name of an outer cmdman's command.
func WithCommandContextEnv(env []string, cfg Config, id, name, commandDir string) []string {
	prefixes := []string{
		ENV_CMDMAN_DATA_DIR + "=",
		ENV_CMDMAN_RUNTIME_DIR + "=",
		ENV_CMDMAN_CMD_DATA_DIR + "=",
		ENV_CMDMAN_CMD_ID + "=",
		ENV_CMDMAN_CMD_NAME + "=",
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
		ENV_CMDMAN_DATA_DIR+"="+cfg.DataDir,
		ENV_CMDMAN_RUNTIME_DIR+"="+cfg.RuntimeDir,
		ENV_CMDMAN_CMD_DATA_DIR+"="+commandDir,
		ENV_CMDMAN_CMD_ID+"="+id,
		ENV_CMDMAN_CMD_NAME+"="+name,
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
