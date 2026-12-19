package cli_test

import (
	"errors"
	"strings"
	"testing"

	"gotest.tools/v3/assert"

	"github.com/ngicks/pman/common/model"
	"github.com/ngicks/pman/pmancli/pman/cli"
	"github.com/ngicks/pman/pmanlib/pman"
)

func TestPrintHealthcheckRun(t *testing.T) {
	var out strings.Builder
	err := cli.PrintHealthcheckRun(&out, pman.HealthcheckRunResult{
		Passed: true,
		Status: model.HealthStatusHealthy,
	}, nil)
	assert.NilError(t, err)
	assert.Equal(t, out.String(), "")

	out.Reset()
	err = cli.PrintHealthcheckRun(&out, pman.HealthcheckRunResult{
		Status:   model.HealthStatusUnhealthy,
		Recorded: true,
	}, nil)
	exitErr, ok := errors.AsType[*cli.ExitCodeError](err)
	assert.Assert(t, ok, "err = %v", err)
	assert.Equal(t, exitErr.ExitStatus(), 1)
	assert.Equal(t, out.String(), "unhealthy\n")

	out.Reset()
	actionErr := errors.New("on failure stop: boom")
	err = cli.PrintHealthcheckRun(&out, pman.HealthcheckRunResult{
		Status:   model.HealthStatusUnhealthy,
		Recorded: true,
	}, actionErr)
	assert.Equal(t, err, actionErr)
	assert.Equal(t, out.String(), "unhealthy\n")

	out.Reset()
	err = cli.PrintHealthcheckRun(&out, pman.HealthcheckRunResult{}, pman.ErrNoHealthcheck)
	assert.Equal(t, err, pman.ErrNoHealthcheck)
	assert.Equal(t, out.String(), "")
}

func TestHealthcheckTimerNotes(t *testing.T) {
	var out strings.Builder
	notes := cli.NewHealthcheckTimerNotes(&out)
	noBus := errors.New("no bus")

	notes.Handle(t.Context(), pman.HealthcheckTimerFailure{CommandId: "a", Err: noBus})
	// Printed as it arrives, before the verb ends.
	assert.Equal(t, out.String(),
		"warning: the healthcheck timer of a was not scheduled: no bus\n")

	notes.Handle(t.Context(), pman.HealthcheckTimerFailure{CommandId: "b", Err: noBus})
	notes.Handle(t.Context(), pman.HealthcheckTimerFailure{CommandId: "a", Err: noBus})
	notes.Handle(t.Context(), pman.HealthcheckTimerFailure{CommandId: "c", Err: noBus})
	notes.Handle(t.Context(), pman.HealthcheckTimerFailure{
		CommandId: "d",
		Err:       errors.New("no builder"),
	})
	assert.Equal(t, out.String(),
		"warning: the healthcheck timer of a was not scheduled: no bus\n"+
			"warning: the healthcheck timer of d was not scheduled: no builder\n")

	out.Reset()
	notes.Print()
	assert.Equal(t, out.String(),
		"warning: the healthcheck timers of b, c were not scheduled for the same reason\n")
}

func TestHealthcheckTimerNotesPrintsNothingMoreForOneCommand(t *testing.T) {
	var out strings.Builder
	notes := cli.NewHealthcheckTimerNotes(&out)
	notes.Handle(t.Context(), pman.HealthcheckTimerFailure{
		CommandId: "a",
		Err:       errors.New("no bus"),
	})
	out.Reset()

	notes.Print()

	assert.Equal(t, out.String(), "")
}

func TestHealthcheckTimerNotesZeroValuePrintsNothing(t *testing.T) {
	var notes cli.HealthcheckTimerNotes
	notes.Handle(t.Context(), pman.HealthcheckTimerFailure{
		CommandId: "a",
		Err:       errors.New("no bus"),
	})
	notes.Print()
}
