package model

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode"
)

// LifecycleHook is one lifecycle hook of a command: commands that run around
// the Service verbs which create, start, stop and remove it. Each event it sets
// runs as a cmdman command of its own. Restarts the monitor makes under a
// restart policy run no lifecycle hook.
//
// The Lifecycle prefix keeps these apart from [Hook] and [HookSet], which react
// to the terminal sequences a monitor captures from a command's output.
//
// A hook with Resource set declares a resource. It sets exactly one acquire
// event (create_pre, create_post, start_pre or start_post) and at most one
// release event from the matching pair: remove_pre/remove_post for a create_*
// acquire, stop_pre/stop_post for a start_* acquire.
type LifecycleHook struct {
	Name     string                           `json:"name"`
	Resource string                           `json:"resource,omitzero"`
	Events   map[LifecycleEvent]LifecycleExec `json:"events"`
}

// LifecycleExec is the command one lifecycle hook runs for one event.
type LifecycleExec struct {
	Args    []string `json:"args"`
	OnError OnError  `json:"on_error,omitzero"`
}

// LifecycleContext adds to what the cmdman commands a command's lifecycle hooks
// create carry. It lets a layer on top of cmdman, such as compose, find those
// commands and give hooks the variables its users know.
type LifecycleContext struct {
	// Labels are set on every command the lifecycle hooks create: the command
	// each event runs as and the holder of each resource.
	Labels map[string]string `json:"labels,omitzero"`
	// EnvAliases maps a variable the hook commands get, such as
	// CMDMAN_LIFECYCLE_HOOK_NAME, to another name that carries the same value.
	EnvAliases map[string]string `json:"env_aliases,omitzero"`
}

// LifecycleEvent names a point in a command's lifecycle at which a lifecycle
// hook runs.
type LifecycleEvent string

const (
	LifecycleCreatePre  LifecycleEvent = "create_pre"
	LifecycleCreatePost LifecycleEvent = "create_post"
	LifecycleStartPre   LifecycleEvent = "start_pre"
	LifecycleStartPost  LifecycleEvent = "start_post"
	LifecycleStopPre    LifecycleEvent = "stop_pre"
	LifecycleStopPost   LifecycleEvent = "stop_post"
	LifecycleRemovePre  LifecycleEvent = "remove_pre"
	LifecycleRemovePost LifecycleEvent = "remove_post"
)

// LifecycleEvents returns every LifecycleEvent in declaration order.
func LifecycleEvents() []LifecycleEvent {
	return []LifecycleEvent{
		LifecycleCreatePre,
		LifecycleCreatePost,
		LifecycleStartPre,
		LifecycleStartPost,
		LifecycleStopPre,
		LifecycleStopPost,
		LifecycleRemovePre,
		LifecycleRemovePost,
	}
}

func (e LifecycleEvent) Validate() error {
	if slices.Contains(LifecycleEvents(), e) {
		return nil
	}
	return fmt.Errorf("unknown lifecycle event %q (allowed: %s)", e,
		JoinLifecycleEvents(LifecycleEvents()...))
}

// Acquires reports whether e can acquire a resource.
func (e LifecycleEvent) Acquires() bool {
	switch e {
	case LifecycleCreatePre, LifecycleCreatePost, LifecycleStartPre, LifecycleStartPost:
		return true
	default:
		return false
	}
}

// Releases returns the events that may release a resource acquired at e: the
// remove pair undoes a create, the stop pair undoes a start. It returns nil for
// an event that does not acquire.
func (e LifecycleEvent) Releases() []LifecycleEvent {
	switch e {
	case LifecycleCreatePre, LifecycleCreatePost:
		return []LifecycleEvent{LifecycleRemovePre, LifecycleRemovePost}
	case LifecycleStartPre, LifecycleStartPost:
		return []LifecycleEvent{LifecycleStopPre, LifecycleStopPost}
	default:
		return nil
	}
}

// IsStop reports whether e is stop_pre or stop_post.
func (e LifecycleEvent) IsStop() bool {
	return e == LifecycleStopPre || e == LifecycleStopPost
}

// IsRemove reports whether e is remove_pre or remove_post.
func (e LifecycleEvent) IsRemove() bool {
	return e == LifecycleRemovePre || e == LifecycleRemovePost
}

// JoinLifecycleEvents renders events for a message.
func JoinLifecycleEvents(events ...LifecycleEvent) string {
	return joinHookNames(events)
}

// OnError is what a failing lifecycle hook does to the verb it runs in. The
// zero value means OnErrorFail.
type OnError string

const (
	OnErrorFail     OnError = "fail"
	OnErrorContinue OnError = "continue"
	OnErrorIgnore   OnError = "ignore"
)

func (o OnError) Validate() error {
	switch o {
	case "", OnErrorFail, OnErrorContinue, OnErrorIgnore:
		return nil
	default:
		return fmt.Errorf("unknown on_error %q (allowed: fail, continue, ignore)", o)
	}
}

// Resolved returns o with the zero value replaced by OnErrorFail.
func (o OnError) Resolved() OnError {
	if o == "" {
		return OnErrorFail
	}
	return o
}

// Validate checks one hook on its own. Name and resource key uniqueness across
// the hooks of a command is checked by [ValidateLifecycleHooks], which sees all
// of them.
func (h LifecycleHook) Validate() error {
	// Name and Resource end up inside generated cmdman command names.
	if err := validateLifecycleName("hook", h.Name); err != nil {
		return err
	}
	if len(h.Events) == 0 {
		return fmt.Errorf("hook %q: no lifecycle event is set", h.Name)
	}
	for _, ev := range slices.Sorted(maps.Keys(h.Events)) {
		if err := ev.Validate(); err != nil {
			return fmt.Errorf("hook %q: %w", h.Name, err)
		}
		exec := h.Events[ev]
		if len(exec.Args) == 0 {
			return fmt.Errorf("hook %q: %s: args is empty", h.Name, ev)
		}
		if err := exec.OnError.Validate(); err != nil {
			return fmt.Errorf("hook %q: %s: %w", h.Name, ev, err)
		}
	}
	if h.Resource == "" {
		return nil
	}
	if err := validateLifecycleName("resource", h.Resource); err != nil {
		return fmt.Errorf("hook %q: %w", h.Name, err)
	}
	return h.validateResourceEvents()
}

func (h LifecycleHook) validateResourceEvents() error {
	var acquires, releases []LifecycleEvent
	for _, ev := range LifecycleEvents() {
		if _, ok := h.Events[ev]; !ok {
			continue
		}
		if ev.Acquires() {
			acquires = append(acquires, ev)
		} else {
			releases = append(releases, ev)
		}
	}
	switch len(acquires) {
	case 0:
		return fmt.Errorf(
			"hook %q: resource %q: no acquire event; set exactly one of %s",
			h.Name, h.Resource, JoinLifecycleEvents(
				LifecycleCreatePre, LifecycleCreatePost, LifecycleStartPre, LifecycleStartPost),
		)
	case 1:
	default:
		return fmt.Errorf(
			"hook %q: resource %q: more than one acquire event (%s); set exactly one",
			h.Name, h.Resource, JoinLifecycleEvents(acquires...),
		)
	}
	acquire := acquires[0]
	allowed := acquire.Releases()
	for _, ev := range releases {
		if !slices.Contains(allowed, ev) {
			return fmt.Errorf(
				"hook %q: resource %q: %s cannot release a resource acquired at %s (allowed: %s)",
				h.Name, h.Resource, ev, acquire, JoinLifecycleEvents(allowed...),
			)
		}
	}
	if len(releases) > 1 {
		return fmt.Errorf(
			"hook %q: resource %q: more than one release event (%s); set at most one",
			h.Name, h.Resource, JoinLifecycleEvents(releases...),
		)
	}
	return nil
}

// ValidateLifecycleHooks validates every hook of one command and rejects
// duplicate hook names and duplicate resource keys, which would map two hooks
// onto the same generated cmdman command name.
func ValidateLifecycleHooks(hooks []LifecycleHook) error {
	names := make(map[string]struct{}, len(hooks))
	resources := make(map[string]string, len(hooks))
	for i, h := range hooks {
		if h.Name == "" {
			return fmt.Errorf("hooks[%d]: name is required", i)
		}
		if err := h.Validate(); err != nil {
			return err
		}
		if _, dup := names[h.Name]; dup {
			return fmt.Errorf("hook %q: name is used by more than one hook", h.Name)
		}
		names[h.Name] = struct{}{}
		if h.Resource == "" {
			continue
		}
		if other, dup := resources[h.Resource]; dup {
			return fmt.Errorf(
				"hook %q: resource %q is already declared by hook %q",
				h.Name, h.Resource, other,
			)
		}
		resources[h.Resource] = h.Name
	}
	return nil
}

// ValidateAutoRemoveLifecycleHooks rejects the hooks that can never run on a
// command that removes itself when it exits. The monitor removes such a
// command without any lifecycle hook, so a stop_* or remove_* event never runs
// and a resource is never released.
func ValidateAutoRemoveLifecycleHooks(hooks []LifecycleHook) error {
	for _, h := range hooks {
		if h.Resource != "" {
			return fmt.Errorf(
				"hook %q: resource %q is never released on an auto-remove command: "+
					"its monitor removes it on exit without running lifecycle hooks",
				h.Name, h.Resource,
			)
		}
		for _, ev := range LifecycleEvents() {
			if _, ok := h.Events[ev]; !ok || (!ev.IsStop() && !ev.IsRemove()) {
				continue
			}
			return fmt.Errorf(
				"hook %q: %s never runs on an auto-remove command: "+
					"its monitor removes it on exit without running lifecycle hooks",
				h.Name, ev,
			)
		}
	}
	return nil
}

// validateLifecycleName applies the cmdman command name rule to a part of a
// generated command name: [A-Za-z0-9._-], at most 63 characters, not starting
// with '.' or '-'.
func validateLifecycleName(kind, name string) error {
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("%s name must not be empty", kind)
	}
	if len(name) > 63 {
		return fmt.Errorf("%s name %q exceeds maximum length of 63 characters", kind, name)
	}
	if name[0] == '.' || name[0] == '-' {
		return fmt.Errorf("%s name %q must not start with '.' or '-'", kind, name)
	}
	for _, r := range name {
		switch {
		case unicode.IsSpace(r):
			return fmt.Errorf("%s name %q must not contain whitespace", kind, name)
		case r == '/' || r == '\\':
			return fmt.Errorf("%s name %q must not contain path separators", kind, name)
		case !isLifecycleNameChar(r):
			return fmt.Errorf(
				"%s name %q contains invalid character %q (allowed: [A-Za-z0-9._-])",
				kind, name, r,
			)
		}
	}
	return nil
}

func isLifecycleNameChar(r rune) bool {
	return (r >= 'A' && r <= 'Z') ||
		(r >= 'a' && r <= 'z') ||
		(r >= '0' && r <= '9') ||
		r == '.' || r == '_' || r == '-'
}
