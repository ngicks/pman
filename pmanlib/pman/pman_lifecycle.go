package pman

import (
	"cmp"
	"context"
	"fmt"
	"path/filepath"
	"strconv"

	"github.com/ngicks/pman/common/logdriver"
	"github.com/ngicks/pman/common/model"
	"github.com/ngicks/pman/pmanlib/pman/lifecycle"
	"github.com/ngicks/pman/pmanlib/pman/pmonctl"
)

// LifecycleOption configures the lifecycle hooks ([model.LifecycleHook]) one
// verb runs. The zero value runs them with nothing observing their progress.
type LifecycleOption struct {
	// Observer receives the progress and output of every hook run. Nil
	// observes nothing.
	Observer lifecycle.Observer
	// Force lets every hook that fails under on_error fail pass as on_error
	// continue: the failure is reported to Observer and the verb goes on.
	Force bool
	// KeepStopReleases keeps Remove from running the stored stop_pre or
	// stop_post release of the resources the command still holds once it is
	// removed. A caller that runs those releases itself sets it.
	KeepStopReleases bool
}

func (o LifecycleOption) options() lifecycle.Options {
	return lifecycle.Options{
		Observer:         o.Observer,
		Force:            o.Force,
		KeepStopReleases: o.KeepStopReleases,
	}
}

// LifecycleRelease runs the release stored in the resource holder h as
// [lifecycle.Runner.RunRelease] does, for a caller that releases the resources
// of a command that is gone.
func (s *Service) LifecycleRelease(
	ctx context.Context,
	h lifecycle.Holder,
	opt LifecycleOption,
) (warning error, out lifecycle.Outcome, err error) {
	return s.lifecycleRunner().RunRelease(ctx, h, opt.options())
}

// PutResourceHolder stores h, replacing the holder that has its name.
func (s *Service) PutResourceHolder(ctx context.Context, h lifecycle.Holder) error {
	return s.lifecycleRunner().PutHolder(ctx, h)
}

// lifecycleRunner returns the runner of the lifecycle hooks of s.
func (s *Service) lifecycleRunner() *lifecycle.Runner {
	// A pman run by a hook, such as `pman compose resource get`, has to
	// reach the store this service uses.
	env := []string{
		ENV_PMAN_DATA_DIR + "=" + s.cfg.DataDir,
		ENV_PMAN_RUNTIME_DIR + "=" + s.cfg.RuntimeDir,
		ENV_PMAN_TRANSIENT_STORE + "=" + strconv.FormatBool(s.cfg.TransientStore),
	}
	if s.cfg.ConfigPath != "" {
		// A hook runs in its owner's directory, where a relative --config value
		// would name some other file.
		path := s.cfg.ConfigPath
		if abs, err := filepath.Abs(path); err == nil {
			path = abs
		}
		env = append(env, ENV_PMAN_CONF+"="+path)
	}
	return lifecycle.NewRunner(hookBackend{s: s}, env)
}

// lifecycleOwner describes the stored command id for its lifecycle hooks.
func lifecycleOwner(id, name string, cfg *model.CommandConfig) lifecycle.Owner {
	return lifecycle.Owner{
		Name:    cmp.Or(name, id),
		Dir:     cfg.Dir,
		Env:     cfg.Env,
		Hooks:   cfg.LifecycleHooks,
		Context: cfg.LifecycleContext,
	}
}

// hookBackend gives the lifecycle runner the hook-free verbs of s.
type hookBackend struct {
	s *Service
}

func (b hookBackend) CreateCommand(
	ctx context.Context,
	spec lifecycle.CommandSpec,
) (string, error) {
	res, err := b.s.createRaw(ctx, CreateRequest{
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

func (b hookBackend) StartCommand(ctx context.Context, id string) error {
	pmon, err := pmonctl.ResolvePmonPath(b.s.cfg)
	if err != nil {
		return fmt.Errorf("spawn monitor: %w", err)
	}
	return b.s.start(ctx, id, pmon)
}

func (b hookBackend) WaitCommand(ctx context.Context, id string) (*int, error) {
	results, err := b.s.Wait(ctx, WaitRequest{Targets: []string{id}})
	if err != nil {
		return nil, err
	}
	if len(results) != 1 {
		return nil, fmt.Errorf("got %d results", len(results))
	}
	return results[0].ExitCode, results[0].Err
}

func (b hookBackend) Output(
	ctx context.Context,
	id string,
	follow bool,
) (logdriver.Reader, error) {
	return b.s.Logs(ctx, LogsRequest{IDOrName: id, Follow: follow})
}

func (b hookBackend) FindCommands(
	ctx context.Context,
	labels map[string]string,
) ([]lifecycle.Entry, error) {
	entries, err := b.s.List(ctx, ListRequest{AllStates: true, Labels: labels})
	if err != nil {
		return nil, err
	}
	out := make([]lifecycle.Entry, 0, len(entries))
	for _, e := range entries {
		le := lifecycle.Entry{ID: e.ID, Name: e.Name, State: e.State}
		if e.ConfigJSON != nil {
			le.Labels = e.ConfigJSON.Labels
			le.Dir = e.ConfigJSON.Dir
			le.Env = e.ConfigJSON.Env
		}
		out = append(out, le)
	}
	return out, nil
}

func (b hookBackend) RemoveCommand(ctx context.Context, id string) error {
	st, err := b.s.openStore(ctx, true)
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	return b.s.removeOne(ctx, st, id, false)
}

func (b hookBackend) StopCommand(ctx context.Context, id string) error {
	st, err := b.s.openStore(ctx, true)
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	_, err = b.s.stop(ctx, st, id, "", nil)
	return err
}
