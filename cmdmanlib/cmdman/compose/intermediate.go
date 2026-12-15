package compose

import (
	"context"
	"fmt"
	"strconv"

	"github.com/ngicks/cmdman/cmdmanlib/cmdman"
	"github.com/ngicks/cmdman/cmdmanlib/cmdman/lifecycle"
	"github.com/ngicks/cmdman/common/model"
)

// Labels compose adds to the intermediate commands of a replica: the cmdman
// commands its lifecycle hooks create besides the replica itself (see
// [lifecycle.LabelIntermediate]). cmdman sets them on every intermediate from
// the replica's [model.LifecycleContext].
//
// Intermediates never carry [LabelProject] or [LabelWorkdir], by which every
// compose verb selects the commands of a project, so no verb mistakes one for a
// replica. They name their project with [LabelHooksProject] and
// [LabelHooksWorkdir] instead.
const (
	// LabelHooksProject is the compose project the owning replica belongs to.
	LabelHooksProject = "cmdman.compose.hooks.project"
	// LabelHooksWorkdir is the canonical work directory of that project.
	LabelHooksWorkdir = "cmdman.compose.hooks.workdir"
	// LabelResourceCommand is the compose command name of the owning replica.
	LabelResourceCommand = "cmdman.compose.resource.command"
	// LabelResourceScaleIndex is the 1-based scale index of the owning replica.
	LabelResourceScaleIndex = "cmdman.compose.resource.scale-index"
)

// Variables a hook of a compose replica gets besides the generic ones of
// [lifecycle], each with the same value as the generic variable it aliases.
const (
	// ENV_CMDMAN_COMPOSE_HOOK_NAME aliases
	// [lifecycle.ENV_CMDMAN_LIFECYCLE_HOOK_NAME].
	ENV_CMDMAN_COMPOSE_HOOK_NAME = "CMDMAN_COMPOSE_HOOK_NAME"
	// ENV_CMDMAN_COMPOSE_HOOK_EVENT aliases
	// [lifecycle.ENV_CMDMAN_LIFECYCLE_HOOK_EVENT].
	ENV_CMDMAN_COMPOSE_HOOK_EVENT = "CMDMAN_COMPOSE_HOOK_EVENT"
	// ENV_CMDMAN_COMPOSE_RESOURCE_KEY aliases [lifecycle.ENV_CMDMAN_RESOURCE_KEY].
	ENV_CMDMAN_COMPOSE_RESOURCE_KEY = "CMDMAN_COMPOSE_RESOURCE_KEY"
	// ENV_CMDMAN_COMPOSE_RESOURCE_VALUE aliases
	// [lifecycle.ENV_CMDMAN_RESOURCE_VALUE].
	ENV_CMDMAN_COMPOSE_RESOURCE_VALUE = "CMDMAN_COMPOSE_RESOURCE_VALUE"
)

// lifecycleContext returns the lifecycle context of replica scaleIndex of the
// compose command command: the labels that tie its intermediates to the
// project and the replica, and the compose names of the hook variables.
func lifecycleContext(project, workDir, command string, scaleIndex int) model.LifecycleContext {
	return model.LifecycleContext{
		Labels: map[string]string{
			LabelHooksProject:       project,
			LabelHooksWorkdir:       workDir,
			LabelResourceCommand:    command,
			LabelResourceScaleIndex: strconv.Itoa(scaleIndex),
		},
		EnvAliases: map[string]string{
			lifecycle.ENV_CMDMAN_LIFECYCLE_HOOK_NAME:  ENV_CMDMAN_COMPOSE_HOOK_NAME,
			lifecycle.ENV_CMDMAN_LIFECYCLE_HOOK_EVENT: ENV_CMDMAN_COMPOSE_HOOK_EVENT,
			lifecycle.ENV_CMDMAN_RESOURCE_KEY:         ENV_CMDMAN_COMPOSE_RESOURCE_KEY,
			lifecycle.ENV_CMDMAN_RESOURCE_VALUE:       ENV_CMDMAN_COMPOSE_RESOURCE_VALUE,
		},
	}
}

// resourceRef addresses one resource of one replica by what its holder
// records, so a holder stays reachable once its replica is gone.
type resourceRef struct {
	Project    string
	WorkDir    string
	Command    string
	ScaleIndex int
	Key        string
}

// selector returns the labels that find the holder of r.
func (r resourceRef) selector() map[string]string {
	return map[string]string{
		lifecycle.LabelIntermediate: lifecycle.IntermediateHolder,
		LabelHooksProject:           r.Project,
		LabelHooksWorkdir:           r.WorkDir,
		LabelResourceCommand:        r.Command,
		LabelResourceScaleIndex:     strconv.Itoa(r.ScaleIndex),
		lifecycle.LabelResourceKey:  r.Key,
	}
}

// replicaName returns the cmdman command name of the replica r belongs to,
// derived the way [Normalize] and [InstanceName] derive it.
func (r resourceRef) replicaName() string {
	return InstanceName(GenerateName(workdirHash(r.WorkDir), r.Project, r.Command), r.ScaleIndex)
}

// holderEntry converts a stored holder for [lifecycle.DecodeHolder].
func holderEntry(e cmdmanEntry) lifecycle.Entry {
	le := lifecycle.Entry{ID: e.ID, Name: e.Name, State: e.State}
	if e.ConfigJSON != nil {
		le.Labels = e.ConfigJSON.Labels
		le.Dir = e.ConfigJSON.Dir
		le.Env = e.ConfigJSON.Env
	}
	return le
}

// decodeHolder reads a holder back from its stored entry.
func decodeHolder(e cmdmanEntry) (lifecycle.Holder, error) {
	if e.ConfigJSON == nil {
		return lifecycle.Holder{}, fmt.Errorf("resource holder %q has no stored config", e.Name)
	}
	h, err := lifecycle.DecodeHolder(holderEntry(e))
	if err != nil {
		return lifecycle.Holder{}, err
	}
	if _, err := strconv.Atoi(h.Context.Labels[LabelResourceScaleIndex]); err != nil {
		return lifecycle.Holder{}, fmt.Errorf(
			"resource holder %q: %s: %w", e.Name, LabelResourceScaleIndex, err)
	}
	return h, nil
}

// holderRef returns the compose address of the holder h, which
// [decodeHolder] has read.
func holderRef(h lifecycle.Holder) resourceRef {
	labels := h.Context.Labels
	index, _ := strconv.Atoi(labels[LabelResourceScaleIndex])
	return resourceRef{
		Project:    labels[LabelHooksProject],
		WorkDir:    labels[LabelHooksWorkdir],
		Command:    labels[LabelResourceCommand],
		ScaleIndex: index,
		Key:        h.Key,
	}
}

// holderDisplay labels the replica h is held for in progress events and
// outcomes, from what h records. The replica itself may be gone.
func holderDisplay(h lifecycle.Holder) (display string, scaleIndex int) {
	ref := holderRef(h)
	scale := 1
	if raw, ok := h.EnvValue(ENV_CMDMAN_COMPOSE_SCALE); ok {
		if n, err := strconv.Atoi(raw); err == nil && n > 1 {
			scale = n
		}
	}
	if scale > 1 {
		return fmt.Sprintf("%s-%d", ref.Command, ref.ScaleIndex), ref.ScaleIndex
	}
	return ref.Command, ref.ScaleIndex
}

// removeIntermediate removes the cmdman command id. It refuses one that is
// running, so a live process never loses its monitor's record.
func (s *Service) removeIntermediate(ctx context.Context, id string) error {
	results, err := s.svc.Remove(ctx, cmdman.RemoveRequest{Targets: []string{id}})
	if err != nil {
		return err
	}
	for _, r := range results {
		if r.Err != nil {
			return r.Err
		}
	}
	return nil
}
