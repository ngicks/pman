package lifecycle

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/ngicks/cmdman/common/logdriver"
	"github.com/ngicks/cmdman/common/model"
)

// fakeRun is what a started command of fakeBackend does.
type fakeRun struct {
	// exit ends the run with this exit code; nil ends it failed, without one.
	exit   *int
	stdout []string
	stderr []string
	// block keeps the command running until it is stopped.
	block bool
}

type fakeCommand struct {
	entry  Entry
	spec   CommandSpec
	exit   *int
	output []logdriver.LogLine
	// done is closed when the current run ends.
	done chan struct{}
}

// fakeBackend is an in-memory [Backend] that keeps commands, their states and
// their output, so hook runs can be followed from create to remove.
type fakeBackend struct {
	mu       sync.Mutex
	nextID   int
	commands map[string]*fakeCommand
	calls    []string

	// run decides what a started command does. nil exits 0 with no output.
	run func(name string, spec CommandSpec) fakeRun
	// findErr fails a FindCommands when it returns non-nil.
	findErr func(labels map[string]string) error
	// createErr fails a CreateCommand when it returns non-nil.
	createErr func(spec CommandSpec) error
	// startErr fails the start of the named command when it returns non-nil.
	startErr func(name string) error
	// started is called after a command has started.
	started func(name string)
}

func newFakeBackend() *fakeBackend {
	return &fakeBackend{commands: map[string]*fakeCommand{}}
}

func (f *fakeBackend) runner() *Runner {
	return NewRunner(f, []string{"CMDMAN_DATA_DIR=/data"})
}

func (f *fakeBackend) callLog() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// byName finds a command by name. The caller holds f.mu.
func (f *fakeBackend) byName(name string) *fakeCommand {
	for _, c := range f.commands {
		if c.entry.Name == name {
			return c
		}
	}
	return nil
}

func (f *fakeBackend) get(name string) (Entry, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if c := f.byName(name); c != nil {
		return c.entry, true
	}
	return Entry{}, false
}

func (f *fakeBackend) spec(name string) CommandSpec {
	f.mu.Lock()
	defer f.mu.Unlock()
	if c := f.byName(name); c != nil {
		return c.spec
	}
	return CommandSpec{}
}

// put stores a command as if it had been created and left in state.
func (f *fakeBackend) put(spec CommandSpec, state model.EventType) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := f.insert(spec)
	f.commands[id].entry.State = state
	if state == model.EventTypeRunning {
		f.commands[id].done = make(chan struct{})
	}
	return id
}

func (f *fakeBackend) insert(spec CommandSpec) string {
	f.nextID++
	id := fmt.Sprintf("id%d", f.nextID)
	f.commands[id] = &fakeCommand{
		entry: Entry{
			ID:     id,
			Name:   spec.Name,
			State:  model.EventTypeCreated,
			Labels: maps.Clone(spec.Labels),
			Dir:    spec.Dir,
			Env:    slices.Clone(spec.Env),
		},
		spec: spec,
	}
	return id
}

func (f *fakeBackend) CreateCommand(_ context.Context, spec CommandSpec) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "create "+spec.Name)
	if f.createErr != nil {
		if err := f.createErr(spec); err != nil {
			return "", err
		}
	}
	var replaced string
	if old := f.byName(spec.Name); old != nil {
		if !spec.Replace {
			return "", fmt.Errorf("name %q is in use", spec.Name)
		}
		replaced = old.entry.ID
	}
	id := f.insert(spec)
	if replaced != "" {
		delete(f.commands, replaced)
	}
	return id, nil
}

func (f *fakeBackend) StartCommand(_ context.Context, id string) error {
	f.mu.Lock()
	c := f.commands[id]
	f.calls = append(f.calls, "start "+c.entry.Name)
	if f.startErr != nil {
		if err := f.startErr(c.entry.Name); err != nil {
			f.mu.Unlock()
			return err
		}
	}
	run := fakeRun{exit: new(0)}
	if f.run != nil {
		run = f.run(c.entry.Name, c.spec)
	}
	c.output = nil
	for _, l := range run.stdout {
		c.output = append(c.output, logdriver.LogLine{
			Stream: logdriver.StreamStdout, Line: []byte(l + "\n"),
		})
	}
	for _, l := range run.stderr {
		c.output = append(c.output, logdriver.LogLine{
			Stream: logdriver.StreamStderr, Line: []byte(l + "\n"),
		})
	}
	c.done = make(chan struct{})
	if run.block {
		c.entry.State = model.EventTypeRunning
	} else {
		finish(c, run.exit)
	}
	name, started := c.entry.Name, f.started
	f.mu.Unlock()
	if started != nil {
		started(name)
	}
	return nil
}

// finish ends the current run of c. The caller holds the lock.
func finish(c *fakeCommand, exit *int) {
	if exit == nil {
		c.entry.State = model.EventTypeFailed
	} else {
		c.entry.State = model.EventTypeExited
	}
	c.exit = exit
	close(c.done)
}

func (f *fakeBackend) WaitCommand(ctx context.Context, id string) (*int, error) {
	f.mu.Lock()
	c := f.commands[id]
	done := c.done
	f.mu.Unlock()
	if done != nil {
		select {
		case <-done:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return c.exit, nil
}

func (f *fakeBackend) Output(_ context.Context, id string, _ bool) (logdriver.Reader, error) {
	f.mu.Lock()
	c, ok := f.commands[id]
	if !ok {
		f.mu.Unlock()
		return nil, fmt.Errorf("no command %q", id)
	}
	lines := slices.Clone(c.output)
	f.mu.Unlock()
	ch := make(chan logdriver.Record, len(lines))
	for _, l := range lines {
		ch <- logdriver.Record{Line: l}
	}
	close(ch)
	return fakeReader{records: ch}, nil
}

func (f *fakeBackend) FindCommands(_ context.Context, labels map[string]string) ([]Entry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.findErr != nil {
		if err := f.findErr(labels); err != nil {
			return nil, err
		}
	}
	var out []Entry
	for _, c := range f.commands {
		matches := true
		for k, v := range labels {
			if got, ok := c.entry.Labels[k]; !ok || got != v {
				matches = false
				break
			}
		}
		if matches {
			out = append(out, c.entry)
		}
	}
	slices.SortFunc(out, func(a, b Entry) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

func (f *fakeBackend) RemoveCommand(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.commands[id]
	if !ok {
		return fmt.Errorf("no command %q", id)
	}
	f.calls = append(f.calls, "remove "+c.entry.Name)
	if c.entry.live() {
		return fmt.Errorf("command %q is running", c.entry.Name)
	}
	delete(f.commands, id)
	return nil
}

func (f *fakeBackend) StopCommand(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.commands[id]
	if !ok {
		return nil
	}
	f.calls = append(f.calls, "stop "+c.entry.Name)
	if c.entry.State == model.EventTypeRunning {
		finish(c, new(143))
	}
	return nil
}

type fakeReader struct {
	records chan logdriver.Record
}

func (r fakeReader) Records() <-chan logdriver.Record { return r.records }
func (r fakeReader) Close() error                     { return nil }

// recordingObserver keeps every hook event it observes.
type recordingObserver struct {
	mu     sync.Mutex
	events []HookEvent
}

func (o *recordingObserver) ObserveHook(ev HookEvent) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.events = append(o.events, ev)
}

// phases returns the phases observed for hook.
func (o *recordingObserver) phases(hook string) []Phase {
	o.mu.Lock()
	defer o.mu.Unlock()
	var out []Phase
	for _, ev := range o.events {
		if ev.Hook == hook {
			out = append(out, ev.Phase)
		}
	}
	return out
}

func (o *recordingObserver) last() HookEvent {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.events[len(o.events)-1]
}
