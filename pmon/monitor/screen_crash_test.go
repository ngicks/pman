package monitor

import (
	"bytes"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/ngicks/pman/common/model"
	"gotest.tools/v3/assert"
	"gotest.tools/v3/poll"

	ghosttyvt "github.com/ngicks/pman/libghostty-vt-go"
)

// A crashed terminal emulator leaves the command running, so nothing else tells
// the user why the screen features stopped: the state has to say it while the
// command still runs, and the run end has to repeat it on the event.
func TestMonitorReportsScreenCrash(t *testing.T) {
	dir := t.TempDir()
	appCfg := testConfig(t, dir)
	st := stateFiles{appCfg}

	id := "test-monitor-screen-crash"
	commandDir, err := appCfg.CommandDir(id)
	assert.NilError(t, err)
	assert.NilError(t, model.WriteCommandConfig(commandDir, &model.CommandConfig{
		Argv:            []string{"/bin/sh", "-c", "read line; exit 3"},
		Dir:             dir,
		Env:             testEnv(),
		Tty:             true,
		RestartPolicy:   model.RestartPolicyNo,
		ScrollbackBytes: 4096,
		LogDriver:       model.DefaultLogDriver,
		CommandDir:      commandDir,
	}))

	var logs bytes.Buffer
	m, err := newMonitor(t.Context(), id, appCfg, slog.New(slog.NewTextHandler(&logs, nil)))
	assert.NilError(t, err)
	defer m.Close()

	type result struct {
		code int
		err  error
	}
	ended := make(chan result, 1)
	go func() {
		code, err := m.runOnce(t.Context())
		ended <- result{code, err}
	}()

	running := func(poll.LogT) poll.Result {
		state, _, _, err := st.GetCommandState(id)
		if err != nil || state != model.EventTypeRunning {
			return poll.Continue("state %q, %v", state, err)
		}
		return poll.Success()
	}
	poll.WaitOn(t, running, poll.WithTimeout(10*time.Second))

	m.outputMu.Lock()
	_ = m.screen.guard(func() error { return fmt.Errorf("write: %w", ghosttyvt.ErrTrapped) })
	m.outputMu.Unlock()

	warned := func(poll.LogT) poll.Result {
		state, _, stateJSON, err := st.GetCommandState(id)
		if err != nil || len(stateJSON.Warnings) == 0 {
			return poll.Continue("no warning in state %q, %v", state, err)
		}
		assert.Equal(t, state, model.EventTypeRunning)
		assert.DeepEqual(t, stateJSON.Warnings, []string{anomalyScreenCrashed.msg})
		return poll.Success()
	}
	poll.WaitOn(t, warned, poll.WithTimeout(10*time.Second))

	assert.NilError(t, m.QueueStdin(t.Context(), []byte("go\n")))
	select {
	case got := <-ended:
		assert.NilError(t, got.err)
		assert.Equal(t, got.code, 3)
	case <-time.After(30 * time.Second):
		t.Fatal("the run did not end")
	}
	m.setExited(3)

	_, _, stateJSON, err := st.GetCommandState(id)
	assert.NilError(t, err)
	assert.DeepEqual(t, stateJSON.Warnings, []string{anomalyScreenCrashed.msg})
	eventPath, err := appCfg.EventLogPath()
	assert.NilError(t, err)
	exited := lastEventOfType(t, eventPath, model.EventTypeExited)
	assert.Equal(t, exited.Attrs["screen_crashed"], "true")
	assert.Assert(t, strings.Contains(logs.String(), "level=WARN"), "log: %s", logs.String())
	assert.Assert(t, strings.Contains(logs.String(), "terminal emulator crashed"))
}
