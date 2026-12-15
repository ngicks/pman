package cli

import (
	"fmt"
	"io"
	"os"
	"sync"

	"github.com/ngicks/cmdman/cmdmanlib/cmdman/lifecycle"
	"github.com/ngicks/cmdman/common/model"
)

// LifecycleHookPrinter returns the observer the plain verbs (create, start,
// stop, restart, rm, run) hand to the service. It writes every output line of
// a lifecycle hook to w, prefixed with the command and the hook event, and one
// line for each failed hook naming its exit code and the command that keeps
// its output.
func LifecycleHookPrinter(w io.Writer) lifecycle.Observer {
	p := &lifecycleHookPrinter{w: w}
	return lifecycle.ObserverFunc(p.observe)
}

// ReadLifecycleHooksFile reads a lifecycle hook list from path, "-" for
// stdin, in the syntax of a compose command's hooks: list (YAML or JSON). An
// unknown key is ignored with one warning line on warn per key. The warning
// goes to warn rather than to the logger, which is off unless --log is given,
// so a typo never passes unseen.
func ReadLifecycleHooksFile(
	path string,
	stdin io.Reader,
	warn io.Writer,
) ([]model.LifecycleHook, error) {
	var (
		data []byte
		err  error
	)
	if path == "-" {
		data, err = io.ReadAll(stdin)
	} else {
		data, err = os.ReadFile(path)
	}
	if err != nil {
		return nil, fmt.Errorf("read lifecycle hooks: %w", err)
	}
	hooks, unknown, err := lifecycle.ParseHooks(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	for _, u := range unknown {
		_, _ = fmt.Fprintf(warn, "warning: %s: %s; ignored\n", path, u)
	}
	return hooks, nil
}

type lifecycleHookPrinter struct {
	// mu keeps the lines of a hook's output, which arrive from a goroutine of
	// their own, whole.
	mu sync.Mutex
	w  io.Writer
}

func (p *lifecycleHookPrinter) observe(ev lifecycle.HookEvent) {
	var line string
	switch ev.Phase {
	case lifecycle.PhaseOutput:
		line = fmt.Sprintf("%s hook %s.%s | %s", ev.Owner, ev.Hook, ev.Event, ev.Line)
	case lifecycle.PhaseFailed, lifecycle.PhaseWarning, lifecycle.PhaseIgnored:
		line = hookFailureLine(ev)
	default:
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	_, _ = fmt.Fprintln(p.w, line)
}

func hookFailureLine(ev lifecycle.HookEvent) string {
	line := fmt.Sprintf("%s hook %s.%s failed", ev.Owner, ev.Hook, ev.Event)
	if ev.ExitCode != nil {
		line += fmt.Sprintf(" with exit code %d", *ev.ExitCode)
	}
	switch ev.Phase {
	case lifecycle.PhaseWarning:
		line += " (on_error: continue)"
	case lifecycle.PhaseIgnored:
		line += " (on_error: ignore)"
	}
	// A remove_post runs once its command is gone, and the remove takes the
	// exec commands of the gone command along.
	if ev.ExitCode != nil && ev.Event != model.LifecycleRemovePost {
		line += fmt.Sprintf("; output kept in %s (cmdman logs %s)", ev.Exec, ev.Exec)
	}
	return line
}
