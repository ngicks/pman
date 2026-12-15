package cli_test

import (
	"bytes"
	"errors"
	"testing"

	"gotest.tools/v3/assert"

	"github.com/ngicks/cmdman/cmdmancli/cmdman/cli"
	"github.com/ngicks/cmdman/cmdmanlib/cmdman/lifecycle"
	"github.com/ngicks/cmdman/common/model"
)

func TestLifecycleHookPrinter(t *testing.T) {
	var buf bytes.Buffer
	obs := cli.LifecycleHookPrinter(&buf)
	ev := lifecycle.HookEvent{
		Owner: "web",
		Hook:  "gate",
		Event: model.LifecycleStartPre,
		Exec:  "web.hook.gate.start_pre",
	}
	for _, e := range []lifecycle.HookEvent{
		with(ev, lifecycle.PhaseRunning, nil),
		{
			Owner: "web", Hook: "gate", Event: model.LifecycleStartPre,
			Phase: lifecycle.PhaseOutput, Line: "checking",
		},
		with(ev, lifecycle.PhaseSucceeded, new(0)),
		with(ev, lifecycle.PhaseFailed, new(3)),
		with(ev, lifecycle.PhaseWarning, new(4)),
		with(ev, lifecycle.PhaseIgnored, nil),
		func() lifecycle.HookEvent {
			e := with(ev, lifecycle.PhaseFailed, new(5))
			e.Event = model.LifecycleRemovePost
			return e
		}(),
	} {
		obs.ObserveHook(e)
	}

	assert.Equal(t, buf.String(), ""+
		"web hook gate.start_pre | checking\n"+
		"web hook gate.start_pre failed with exit code 3; output kept in "+
		"web.hook.gate.start_pre (cmdman logs web.hook.gate.start_pre)\n"+
		"web hook gate.start_pre failed with exit code 4 (on_error: continue); output kept in "+
		"web.hook.gate.start_pre (cmdman logs web.hook.gate.start_pre)\n"+
		"web hook gate.start_pre failed (on_error: ignore)\n"+
		"web hook gate.remove_post failed with exit code 5\n")
}

func with(ev lifecycle.HookEvent, phase lifecycle.Phase, exit *int) lifecycle.HookEvent {
	ev.Phase = phase
	ev.ExitCode = exit
	if phase != lifecycle.PhaseRunning && phase != lifecycle.PhaseSucceeded {
		ev.Err = errors.New("failed")
	}
	return ev
}
