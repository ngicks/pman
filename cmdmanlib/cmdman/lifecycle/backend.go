package lifecycle

import (
	"context"

	"github.com/ngicks/cmdman/common/logdriver"
	"github.com/ngicks/cmdman/common/model"
)

// Backend is what a [Runner] needs from cmdman. None of its verbs runs
// lifecycle hooks: the commands a Runner creates have none, and a verb that
// fired the owner's hooks again would recurse.
type Backend interface {
	// CreateCommand creates the command spec describes and returns its ID.
	CreateCommand(ctx context.Context, spec CommandSpec) (id string, err error)
	// StartCommand starts the command id.
	StartCommand(ctx context.Context, id string) error
	// WaitCommand waits for the command id to stop and returns its exit code,
	// nil when it ended without one.
	WaitCommand(ctx context.Context, id string) (exit *int, err error)
	// Output reads the output of the command id. With follow it keeps reading
	// until the output ends or ctx is done.
	Output(ctx context.Context, id string, follow bool) (logdriver.Reader, error)
	// FindCommands returns every command, in any state, whose labels include
	// labels.
	FindCommands(ctx context.Context, labels map[string]string) ([]Entry, error)
	// RemoveCommand removes the command id. It refuses one that is starting
	// or running.
	RemoveCommand(ctx context.Context, id string) error
	// StopCommand stops the command id and waits for it to stop.
	StopCommand(ctx context.Context, id string) error
}

// CommandSpec describes a command [Backend.CreateCommand] creates. The command
// starts from Env alone, without the host environment, and never restarts.
type CommandSpec struct {
	Name string
	Dir  string
	Argv []string
	Env  []string
	// InjectEnv adds the cmdman context variables of the new command to Env.
	InjectEnv bool
	LogDriver logdriver.LogDriver
	Labels    map[string]string
	// Replace swaps the command of the same name, if there is one, for the new
	// one, and commits only once every step of it succeeded.
	Replace bool
}

// Entry is a stored command as [Backend.FindCommands] returns it.
type Entry struct {
	ID     string
	Name   string
	State  model.EventType
	Labels map[string]string
	Dir    string
	Env    []string
}

// live reports whether e is starting or running, the only states a stop can
// reach.
func (e Entry) live() bool {
	return e.State == model.EventTypeRunning || e.State == model.EventTypeStarting
}
