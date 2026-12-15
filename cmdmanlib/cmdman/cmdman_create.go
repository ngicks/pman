package cmdman

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/ngicks/cmdman/cmdmanlib/cmdman/store"
	"github.com/ngicks/cmdman/common/config"
	"github.com/ngicks/cmdman/common/logdriver"
	"github.com/ngicks/cmdman/common/model"
	"github.com/ngicks/cmdman/common/pkg/hrstr"
)

// CreateRequest defines a command creation request.
type CreateRequest struct {
	Name string
	Dir  string
	Env  []string
	// ImportHostEnv controls whether the process-wide host environment
	// (CmdmanConfig.DefaultEnvironment, typically os.Environ()) is used as the
	// base environment for the command. When true, the host environment is
	// imported and Env entries are layered on top as overrides; when false, the
	// command starts from an empty environment plus Env. A nil pointer defaults
	// to true, so a programmatic caller that leaves it unset inherits the host
	// environment (and keeps PATH) rather than starting bare.
	ImportHostEnv *bool
	// InjectEnv controls whether the command's environment gets CMDMAN_DATA_DIR,
	// CMDMAN_RUNTIME_DIR, CMDMAN_CMD_DATA_DIR, CMDMAN_CMD_ID and CMDMAN_CMD_NAME
	// pointing at this command. When false, entries with those names are left exactly as the
	// environment already carries them, which keeps a command that runs under an
	// outer cmdman addressing the outer command. A nil pointer defaults to true.
	InjectEnv *bool
	// AppendEnv holds environment entries appended after the base environment is
	// resolved (host env import + Env overrides). Use it for context the command
	// should always see (e.g. compose scale index) without it counting toward
	// the command's configured environment for drift purposes.
	AppendEnv     []string
	Labels        map[string]string
	RestartPolicy model.RestartPolicy
	MaxRetries    int
	StopSignal    string
	// StopTimeout is how long a stop waits after the stop signal before it
	// sends SIGKILL. Zero leaves it unset; a negative value is rejected.
	StopTimeout time.Duration
	// StopCommand is an argv run before the stop signal. Empty leaves it unset.
	StopCommand     []string
	AutoRemove      bool
	Tty             bool
	ScrollbackBytes int
	LogDriver       logdriver.LogDriver
	LogOpts         map[string]string
	// Hooks configures what happens to the sequences the monitor captures from
	// this command's output. An event it does not name falls back to the global
	// defaults in CmdmanConfig.DefaultHooks (D17/D40).
	Hooks model.HookSet
	// LifecycleHooks run around the verbs that create, start, stop and remove
	// the command (see [model.CommandConfig.LifecycleHooks]).
	LifecycleHooks []model.LifecycleHook
	// LifecycleContext adds labels and variable aliases to the commands
	// LifecycleHooks create.
	LifecycleContext model.LifecycleContext
	// Lifecycle configures the create hooks this create runs.
	Lifecycle LifecycleOption
	Argv      []string
	// Replace swaps an existing command of the same Name for the new one. A
	// running or starting command is refused, and any failure before the swap
	// commits leaves the existing command untouched. Without such a command
	// Replace creates as usual. Replace requires Name.
	Replace bool
}

// CreateResult is the result of creating a command record.
type CreateResult struct {
	ID   string
	Name string
}

// Create creates a command. With lifecycle hooks in req it runs create_pre
// before the command is stored and create_post after. A create_pre that fails
// under on_error fail stores nothing. A create_post that fails that way leaves
// the command created: Create returns its result along with the error.
//
// With Replace, a replaced command that has lifecycle hooks is removed as
// Remove removes it, remove hooks and stored stop releases included, before
// create_pre runs (see [Service.removeReplaced]).
func (s *Service) Create(ctx context.Context, req CreateRequest) (*CreateResult, error) {
	id, cfg, hookEnv, err := s.prepareCreate(req)
	if err != nil {
		return nil, err
	}
	if req.Replace {
		if err := s.removeReplaced(ctx, req.Name, req.Lifecycle); err != nil {
			return nil, err
		}
	}
	if len(cfg.LifecycleHooks) == 0 {
		return s.commitCreate(ctx, id, req, cfg)
	}
	// create_pre runs before the command exists, so its hooks see the
	// environment without the context variables of the new command.
	owner := lifecycleOwner(id, req.Name, cfg)
	owner.Env = hookEnv
	var res *CreateResult
	_, err = s.lifecycleRunner().Create(ctx, owner, req.Lifecycle.options(),
		func(ctx context.Context) error {
			var err error
			res, err = s.commitCreate(ctx, id, req, cfg)
			return err
		})
	return res, err
}

// createRaw is Create without lifecycle hooks.
func (s *Service) createRaw(ctx context.Context, req CreateRequest) (*CreateResult, error) {
	id, cfg, _, err := s.prepareCreate(req)
	if err != nil {
		return nil, err
	}
	return s.commitCreate(ctx, id, req, cfg)
}

// prepareCreate builds and validates the config of the command req creates
// under a new id. hookEnv is its environment before the cmdman context
// variables of the command are added.
func (s *Service) prepareCreate(
	req CreateRequest,
) (id string, cfg *model.CommandConfig, hookEnv []string, err error) {
	if req.Replace && req.Name == "" {
		return "", nil, nil, errors.New("replace requires a name")
	}
	cfg = s.buildCommandConfig(req)
	if err := cfg.ValidateCreate(); err != nil {
		return "", nil, nil, err
	}

	id = generateID()
	commandDir, err := s.cfg.CommandDir(id)
	if err != nil {
		return "", nil, nil, err
	}
	cfg.CommandDir = commandDir
	hookEnv = slices.Clone(cfg.Env)
	if cfg.InjectEnv {
		cfg.Env = config.WithCommandContextEnv(cfg.Env, s.cfg, id, req.Name, commandDir)
	}
	if err := cfg.Validate(); err != nil {
		return "", nil, nil, err
	}
	return id, cfg, hookEnv, nil
}

// commitCreate stores the command prepareCreate built.
func (s *Service) commitCreate(
	ctx context.Context,
	id string,
	req CreateRequest,
	cfg *model.CommandConfig,
) (*CreateResult, error) {
	st, err := s.openStore(ctx, true)
	if err != nil {
		return nil, fmt.Errorf("open store: %w", err)
	}
	if req.Replace {
		err = s.replaceOrInsertCommand(ctx, st, id, req.Name, cfg)
	} else {
		err = insertCommand(st, id, req.Name, cfg)
	}
	if err != nil {
		return nil, err
	}

	s.emitEvent(ctx, model.Event{
		Time:  time.Now().UTC(),
		Type:  model.EventTypeCreated,
		ID:    id,
		Name:  req.Name,
		State: model.EventTypeCreated,
	})

	return &CreateResult{ID: id, Name: req.Name}, nil
}

func insertCommand(st *store.Store, id, name string, cfg *model.CommandConfig) error {
	if err := st.InsertCommandConfig(id, name, cfg); err != nil {
		return fmt.Errorf("insert config: %w", err)
	}
	if err := store.WriteCommandConfig(cfg.CommandDir, cfg); err != nil {
		return fmt.Errorf("materialize config: %w", err)
	}
	if err := st.InsertCommandState(id, model.EventTypeCreated, &model.CommandState{}); err != nil {
		return fmt.Errorf("insert state: %w", err)
	}
	return nil
}

func (s *Service) buildCommandConfig(req CreateRequest) *model.CommandConfig {
	restartPolicy := req.RestartPolicy
	if restartPolicy == "" {
		restartPolicy = model.RestartPolicyNo
	}
	stopSignal := req.StopSignal
	if stopSignal == "" {
		stopSignal = model.DefaultStopSignal
	} else {
		_, canonical, err := hrstr.ParseSignal(stopSignal)
		if err == nil {
			stopSignal = canonical
		}
	}

	dir := req.Dir
	if dir == "" {
		dir = s.cfg.DefaultWorkingDir
	}

	// Import the host environment as the base unless explicitly disabled, then
	// layer Env on top. Duplicate keys are resolved at exec time (os/exec keeps
	// the last occurrence), so a later Env entry overrides the inherited host
	// value. A nil ImportHostEnv defaults to true.
	importHostEnv := req.ImportHostEnv == nil || *req.ImportHostEnv
	injectEnv := req.InjectEnv == nil || *req.InjectEnv
	var env []string
	if importHostEnv {
		env = append(env, s.cfg.DefaultEnvironment...)
	}
	env = append(env, req.Env...)
	// AppendEnv is layered on last so callers can inject context vars (e.g. the
	// compose scale index) regardless of the host-env and Env layers.
	env = append(env, req.AppendEnv...)

	scrollbackBytes := req.ScrollbackBytes
	if scrollbackBytes == 0 {
		scrollbackBytes = s.cfg.DefaultScrollbackBytes
	}

	logDriver := req.LogDriver
	if logDriver == "" {
		logDriver = s.cfg.DefaultLogDriver
	}

	annotations := map[string]string(nil)
	if req.AutoRemove {
		annotations = map[string]string{store.AnnotationAutoRemove: "true"}
	}

	// A negative timeout is kept so ValidateCreate rejects it instead of it
	// silently falling back to the default.
	var stopTimeout *model.Duration
	if req.StopTimeout != 0 {
		d := model.Duration(req.StopTimeout)
		stopTimeout = &d
	}
	var stopCommand *model.StopCommand
	if len(req.StopCommand) > 0 {
		stopCommand = &model.StopCommand{Args: slices.Clone(req.StopCommand)}
	}

	return &model.CommandConfig{
		Argv:            append([]string(nil), req.Argv...),
		Dir:             dir,
		Env:             env,
		InjectEnv:       injectEnv,
		RestartPolicy:   restartPolicy,
		MaxRetries:      req.MaxRetries,
		StopSignal:      stopSignal,
		StopTimeout:     stopTimeout,
		StopCommand:     stopCommand,
		Tty:             req.Tty,
		ScrollbackBytes: scrollbackBytes,
		LogDriver:       logDriver,
		LogOpts:         maps.Clone(req.LogOpts),
		Labels:          maps.Clone(req.Labels),
		Annotations:     annotations,
		Hooks:           maps.Clone(req.Hooks),
		LifecycleHooks:  slices.Clone(req.LifecycleHooks),
		LifecycleContext: model.LifecycleContext{
			Labels:     maps.Clone(req.LifecycleContext.Labels),
			EnvAliases: maps.Clone(req.LifecycleContext.EnvAliases),
		},
	}
}
