package compose

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/ngicks/cmdman/cmdmanlib/cmdman/lifecycle"

	"github.com/ngicks/cmdman/cmdmanlib/cmdman"
	"github.com/ngicks/cmdman/cmdmanlib/cmdman/store"
	"github.com/ngicks/cmdman/common/logdriver"
	"github.com/ngicks/cmdman/common/model"
)

// fakeRun is what a started command of fakeCmdman does.
type fakeRun struct {
	// exit ends the run with this exit code; nil ends it failed, without one.
	exit   *int
	stdout []string
	stderr []string
	// block keeps the command running until it is stopped.
	block bool
}

// fakeCommand is one command fakeCmdman holds.
type fakeCommand struct {
	entry  store.CommandEntry
	req    cmdman.CreateRequest
	output []logdriver.LogLine
	// done is closed when the current run ends.
	done chan struct{}
}

// fakeCmdman is an in-memory stand-in for the cmdman service that keeps
// commands, their states and their output, so hook runs can be followed from
// create to remove.
type fakeCmdman struct {
	mu       sync.Mutex
	cfg      cmdman.CmdmanConfig
	nextID   int
	commands map[string]*fakeCommand
	calls    []string

	// run decides what a started command does. nil exits 0 with no output.
	run func(name string, req cmdman.CreateRequest) fakeRun
	// listErr fails a List when it returns non-nil.
	listErr func(req cmdman.ListRequest) error
	// createErr fails a Create when it returns non-nil.
	createErr func(req cmdman.CreateRequest) error
	// stopErr fails the stop of the named command, leaving it as it is, when
	// it returns non-nil.
	stopErr func(name string) error
	// monitorDied reports whether the stop of the named running command finds
	// its monitor dead. Such a stop succeeds and leaves the command failed as
	// stale cleanup marks it, with its run still going.
	monitorDied func(name string) bool
	// startErr fails the start of the named command, leaving it as it is,
	// when it returns non-nil.
	startErr func(name string) error
	// started is called after a command has started.
	started func(name string)
}

func newFakeCmdman() *fakeCmdman {
	return &fakeCmdman{
		cfg: cmdman.CmdmanConfig{
			DataDir:            "/data",
			RuntimeDir:         "/run",
			DefaultWorkingDir:  "/default-wd",
			DefaultEnvironment: []string{"HOST_VAR=host"},
		},
		commands: map[string]*fakeCommand{},
	}
}

// service returns a compose Service on f. Its create, start, stop and remove
// run the lifecycle hooks stored on a command the way cmdman does, through a
// lifecycle.Runner whose backend is f itself.
func (f *fakeCmdman) service(r Reporter) *Service {
	return &Service{
		svc: testCmdmanSvc{
			config:   f.cfg,
			list:     f.list,
			create:   f.hookedCreate,
			startReq: f.hookedStart,
			wait:     f.wait,
			stop:     f.hookedStop,
			remove:   f.hookedRemove,
			logs:     f.logs,
			release: func(
				ctx context.Context, h lifecycle.Holder, opt cmdman.LifecycleOption,
			) (error, lifecycle.Outcome, error) {
				return f.runner().RunRelease(ctx, h, fakeOptions(opt))
			},
			putHolder: func(ctx context.Context, h lifecycle.Holder) error {
				return f.runner().PutHolder(ctx, h)
			},
		},
		reporter: r,
	}
}

func (f *fakeCmdman) runner() *lifecycle.Runner {
	env := []string{
		cmdman.ENV_CMDMAN_DATA_DIR + "=" + f.cfg.DataDir,
		cmdman.ENV_CMDMAN_RUNTIME_DIR + "=" + f.cfg.RuntimeDir,
	}
	if f.cfg.ConfigPath != "" {
		env = append(env, cmdman.ENV_CMDMAN_CONF+"="+f.cfg.ConfigPath)
	}
	return lifecycle.NewRunner(fakeBackend{f}, env)
}

func fakeOptions(opt cmdman.LifecycleOption) lifecycle.Options {
	return lifecycle.Options{
		Observer:         opt.Observer,
		Force:            opt.Force,
		KeepStopReleases: opt.KeepStopReleases,
	}
}

// owner describes the stored command c for its lifecycle hooks. The caller
// holds f.mu.
func fakeOwner(c *fakeCommand) lifecycle.Owner {
	return lifecycle.Owner{
		Name:    c.entry.Name,
		Dir:     c.entry.ConfigJSON.Dir,
		Env:     c.entry.ConfigJSON.Env,
		Hooks:   c.entry.ConfigJSON.LifecycleHooks,
		Context: c.entry.ConfigJSON.LifecycleContext,
	}
}

// storedOwner returns the owner of the command idOrName, and whether it is
// live, or ok false when it has no lifecycle hooks.
func (f *fakeCmdman) storedOwner(idOrName string) (o lifecycle.Owner, live, ok bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.lookup(idOrName)
	if c == nil || len(c.entry.ConfigJSON.LifecycleHooks) == 0 {
		return lifecycle.Owner{}, false, false
	}
	return fakeOwner(c), c.entry.State == model.EventTypeRunning ||
		c.entry.State == model.EventTypeStarting, true
}

func (f *fakeCmdman) hookedCreate(
	ctx context.Context,
	req cmdman.CreateRequest,
) (*cmdman.CreateResult, error) {
	if len(req.LifecycleHooks) == 0 {
		return f.create(ctx, req)
	}
	owner := lifecycle.Owner{
		Name:    req.Name,
		Dir:     f.resolvedDir(req),
		Env:     f.resolvedEnv(req),
		Hooks:   req.LifecycleHooks,
		Context: req.LifecycleContext,
	}
	var res *cmdman.CreateResult
	_, err := f.runner().Create(ctx, owner, fakeOptions(req.Lifecycle),
		func(ctx context.Context) error {
			var err error
			res, err = f.create(ctx, req)
			return err
		})
	return res, err
}

func (f *fakeCmdman) hookedStart(ctx context.Context, req cmdman.StartRequest) error {
	owner, _, ok := f.storedOwner(req.IDOrName)
	if !ok {
		return f.start(ctx, req.IDOrName)
	}
	_, err := f.runner().Start(ctx, owner, fakeOptions(req.Lifecycle),
		func(ctx context.Context) error { return f.start(ctx, req.IDOrName) })
	return err
}

func (f *fakeCmdman) hookedStop(
	ctx context.Context,
	req cmdman.StopRequest,
) ([]cmdman.StopResult, error) {
	var out []cmdman.StopResult
	for _, t := range req.Targets {
		one := req
		one.Targets = []string{t}
		owner, live, ok := f.storedOwner(t)
		if !ok || !live {
			res, err := f.stop(ctx, one)
			if err != nil {
				return nil, err
			}
			out = append(out, res...)
			continue
		}
		var res []cmdman.StopResult
		outcome, err := f.runner().Stop(ctx, owner, fakeOptions(req.Lifecycle),
			func(ctx context.Context) error {
				var err error
				res, err = f.stop(ctx, one)
				if err != nil {
					return err
				}
				return firstStopErr(res)
			})
		r := cmdman.StopResult{ID: t, Err: err, FailedReleases: outcome.FailedReleases}
		if len(res) > 0 {
			r.ID, r.ForceKilled = res[0].ID, res[0].ForceKilled
		}
		out = append(out, r)
	}
	return out, nil
}

func (f *fakeCmdman) hookedRemove(
	ctx context.Context,
	req cmdman.RemoveRequest,
) ([]cmdman.RemoveResult, error) {
	var out []cmdman.RemoveResult
	for _, t := range req.Targets {
		one := req
		one.Targets = []string{t}
		remove := func(ctx context.Context) error {
			res, err := f.remove(ctx, one)
			if err != nil {
				return err
			}
			for _, r := range res {
				if r.Err != nil {
					return r.Err
				}
			}
			return nil
		}
		owner, _, ok := f.storedOwner(t)
		if !ok {
			err := remove(ctx)
			out = append(out, cmdman.RemoveResult{ID: t, Err: err, Removed: err == nil})
			continue
		}
		outcome, err := f.runner().Remove(ctx, owner, fakeOptions(req.Lifecycle), remove)
		out = append(out, cmdman.RemoveResult{
			ID: t, Err: err, Removed: outcome.Removed, FailedReleases: outcome.FailedReleases,
		})
	}
	return out, nil
}

// resolvedDir and resolvedEnv resolve the directory and environment of the
// command req creates as cmdman does.
func (f *fakeCmdman) resolvedDir(req cmdman.CreateRequest) string {
	if req.Dir == "" {
		return f.cfg.DefaultWorkingDir
	}
	return req.Dir
}

func (f *fakeCmdman) resolvedEnv(req cmdman.CreateRequest) []string {
	var env []string
	if req.ImportHostEnv == nil || *req.ImportHostEnv {
		env = append(env, f.cfg.DefaultEnvironment...)
	}
	env = append(env, req.Env...)
	return append(env, req.AppendEnv...)
}

// fakeBackend gives a lifecycle.Runner the hook-free verbs of f.
type fakeBackend struct{ f *fakeCmdman }

func (b fakeBackend) CreateCommand(
	ctx context.Context,
	spec lifecycle.CommandSpec,
) (string, error) {
	res, err := b.f.create(ctx, cmdman.CreateRequest{
		Name:          spec.Name,
		Dir:           spec.Dir,
		Argv:          spec.Argv,
		Env:           spec.Env,
		ImportHostEnv: new(false),
		InjectEnv:     new(spec.InjectEnv),
		LogDriver:     spec.LogDriver,
		RestartPolicy: model.RestartPolicyNo,
		Labels:        spec.Labels,
		Replace:       spec.Replace,
	})
	if err != nil {
		return "", err
	}
	return res.ID, nil
}

func (b fakeBackend) StartCommand(ctx context.Context, id string) error {
	return b.f.start(ctx, id)
}

func (b fakeBackend) WaitCommand(ctx context.Context, id string) (*int, error) {
	res, err := b.f.wait(ctx, cmdman.WaitRequest{Targets: []string{id}})
	if err != nil {
		return nil, err
	}
	return res[0].ExitCode, res[0].Err
}

func (b fakeBackend) Output(ctx context.Context, id string, follow bool) (logdriver.Reader, error) {
	return b.f.logs(ctx, cmdman.LogsRequest{IDOrName: id, Follow: follow})
}

func (b fakeBackend) FindCommands(
	ctx context.Context,
	labels map[string]string,
) ([]lifecycle.Entry, error) {
	entries, err := b.f.list(ctx, cmdman.ListRequest{AllStates: true, Labels: labels})
	if err != nil {
		return nil, err
	}
	out := make([]lifecycle.Entry, len(entries))
	for i, e := range entries {
		out[i] = holderEntry(e)
	}
	return out, nil
}

func (b fakeBackend) RemoveCommand(ctx context.Context, id string) error {
	res, err := b.f.remove(ctx, cmdman.RemoveRequest{Targets: []string{id}})
	if err != nil {
		return err
	}
	return res[0].Err
}

func (b fakeBackend) StopCommand(ctx context.Context, id string) error {
	res, err := b.f.stop(ctx, cmdman.StopRequest{Targets: []string{id}})
	if err != nil {
		return err
	}
	return firstStopErr(res)
}

// lookup finds a command by id or name. The caller holds f.mu.
func (f *fakeCmdman) lookup(idOrName string) *fakeCommand {
	if c, ok := f.commands[idOrName]; ok {
		return c
	}
	for _, c := range f.commands {
		if c.entry.Name == idOrName {
			return c
		}
	}
	return nil
}

// get returns a snapshot of the command named name.
func (f *fakeCmdman) get(name string) (store.CommandEntry, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.lookup(name)
	if c == nil {
		return store.CommandEntry{}, false
	}
	return c.entry, true
}

func (f *fakeCmdman) callLog() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// put stores a command as if it had been created and left in state.
func (f *fakeCmdman) put(req cmdman.CreateRequest, state model.EventType) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := f.insert(req)
	f.commands[id].entry.State = state
	if state == model.EventTypeRunning {
		f.commands[id].done = make(chan struct{})
	}
	return id
}

// insert adds a created command. The caller holds f.mu.
func (f *fakeCmdman) insert(req cmdman.CreateRequest) string {
	f.nextID++
	id := fmt.Sprintf("id%d", f.nextID)
	f.commands[id] = &fakeCommand{
		entry: store.CommandEntry{
			ID:    id,
			Name:  req.Name,
			State: model.EventTypeCreated,
			ConfigJSON: &model.CommandConfig{
				Argv:             slices.Clone(req.Argv),
				Dir:              f.resolvedDir(req),
				Env:              f.resolvedEnv(req),
				Labels:           maps.Clone(req.Labels),
				LogDriver:        req.LogDriver,
				RestartPolicy:    req.RestartPolicy,
				LifecycleHooks:   req.LifecycleHooks,
				LifecycleContext: req.LifecycleContext,
			},
		},
		req: req,
	}
	return id
}

func (f *fakeCmdman) list(_ context.Context, req cmdman.ListRequest) ([]store.CommandEntry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listErr != nil {
		if err := f.listErr(req); err != nil {
			return nil, err
		}
	}
	var out []store.CommandEntry
	for _, c := range f.commands {
		matches := true
		for k, v := range req.Labels {
			if got, ok := c.entry.ConfigJSON.Labels[k]; !ok || got != v {
				matches = false
				break
			}
		}
		if matches {
			out = append(out, c.entry)
		}
	}
	slices.SortFunc(
		out,
		func(a, b store.CommandEntry) int { return strings.Compare(a.Name, b.Name) },
	)
	return out, nil
}

func (f *fakeCmdman) create(
	_ context.Context,
	req cmdman.CreateRequest,
) (*cmdman.CreateResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "create "+req.Name)
	if f.createErr != nil {
		if err := f.createErr(req); err != nil {
			return nil, err
		}
	}
	var replaced string
	if old := f.lookup(req.Name); old != nil {
		if !req.Replace {
			return nil, fmt.Errorf("name %q is in use", req.Name)
		}
		if old.entry.State == model.EventTypeRunning {
			return nil, fmt.Errorf("command %q is running", req.Name)
		}
		replaced = old.entry.ID
	}
	id := f.insert(req)
	if replaced != "" {
		delete(f.commands, replaced)
	}
	return &cmdman.CreateResult{ID: id, Name: req.Name}, nil
}

func (f *fakeCmdman) start(_ context.Context, idOrName string) error {
	f.mu.Lock()
	c := f.lookup(idOrName)
	if c == nil {
		f.mu.Unlock()
		return fmt.Errorf("no command %q", idOrName)
	}
	f.calls = append(f.calls, "start "+c.entry.Name)
	if f.startErr != nil {
		if err := f.startErr(c.entry.Name); err != nil {
			f.mu.Unlock()
			return err
		}
	}
	run := fakeRun{exit: new(0)}
	if f.run != nil {
		run = f.run(c.entry.Name, c.req)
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
		finishFake(c, run.exit)
	}
	name, started := c.entry.Name, f.started
	f.mu.Unlock()
	if started != nil {
		started(name)
	}
	return nil
}

// finishFake ends the current run of c. The caller holds the lock.
func finishFake(c *fakeCommand, exit *int) {
	if exit == nil {
		c.entry.State = model.EventTypeFailed
		c.entry.ExitCode = nil
	} else {
		c.entry.State = model.EventTypeExited
		c.entry.ExitCode = new(*exit)
	}
	close(c.done)
}

func (f *fakeCmdman) wait(
	ctx context.Context,
	req cmdman.WaitRequest,
) ([]cmdman.WaitResult, error) {
	target := req.Targets[0]
	f.mu.Lock()
	c := f.lookup(target)
	if c == nil {
		f.mu.Unlock()
		return []cmdman.WaitResult{{ID: target}}, nil
	}
	done := c.done
	f.mu.Unlock()
	if done != nil {
		select {
		case <-done:
		case <-ctx.Done():
			return []cmdman.WaitResult{{ID: target, Err: ctx.Err()}}, nil
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return []cmdman.WaitResult{{ID: target, ExitCode: c.entry.ExitCode}}, nil
}

func (f *fakeCmdman) stop(_ context.Context, req cmdman.StopRequest) ([]cmdman.StopResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []cmdman.StopResult
	for _, t := range req.Targets {
		c := f.lookup(t)
		if c == nil {
			out = append(out, cmdman.StopResult{ID: t})
			continue
		}
		f.calls = append(f.calls, "stop "+c.entry.Name)
		if f.stopErr != nil {
			if err := f.stopErr(c.entry.Name); err != nil {
				out = append(out, cmdman.StopResult{ID: c.entry.ID, Err: err})
				continue
			}
		}
		// cmdman stops a command through its monitor, which one that never
		// started does not have.
		if c.entry.State == model.EventTypeCreated {
			out = append(out, cmdman.StopResult{
				ID:  c.entry.ID,
				Err: fmt.Errorf("%q: no socket path for command", c.entry.ID),
			})
			continue
		}
		switch {
		case c.entry.State != model.EventTypeRunning:
		case f.monitorDied != nil && f.monitorDied(c.entry.Name):
			c.entry.State = model.EventTypeFailed
			c.entry.StateJSON = &model.CommandState{Error: monitorDiedError}
		default:
			finishFake(c, new(143))
		}
		out = append(out, cmdman.StopResult{ID: c.entry.ID})
	}
	return out, nil
}

func (f *fakeCmdman) remove(
	_ context.Context,
	req cmdman.RemoveRequest,
) ([]cmdman.RemoveResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []cmdman.RemoveResult
	for _, t := range req.Targets {
		c := f.lookup(t)
		if c == nil {
			out = append(out, cmdman.RemoveResult{ID: t, Err: fmt.Errorf("no command %q", t)})
			continue
		}
		f.calls = append(f.calls, "remove "+c.entry.Name)
		if c.entry.State == model.EventTypeRunning && !req.Force {
			out = append(out, cmdman.RemoveResult{ID: c.entry.ID, Err: fmt.Errorf("running")})
			continue
		}
		delete(f.commands, c.entry.ID)
		out = append(out, cmdman.RemoveResult{ID: c.entry.ID})
	}
	return out, nil
}

func (f *fakeCmdman) logs(_ context.Context, req cmdman.LogsRequest) (logdriver.Reader, error) {
	f.mu.Lock()
	c := f.lookup(req.IDOrName)
	if c == nil {
		f.mu.Unlock()
		return nil, fmt.Errorf("no command %q", req.IDOrName)
	}
	lines := slices.Clone(c.output)
	f.mu.Unlock()
	ch := make(chan logdriver.Record, len(lines))
	for _, l := range lines {
		ch <- logdriver.Record{Line: l}
	}
	close(ch)
	return testLogReader{records: ch}, nil
}
