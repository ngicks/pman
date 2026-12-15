package lifecycle

import (
	"fmt"
	"iter"
	"maps"
	"slices"

	"go.yaml.in/yaml/v4"

	"github.com/ngicks/cmdman/common/model"
)

// ParseHooks decodes a YAML (or JSON) list of hooks written in the syntax of
// [RawHook] and normalizes it with [NormalizeHooks], leaving arguments as they
// are. Unknown keys are returned, not rejected, so the caller can warn about
// each.
func ParseHooks(data []byte) ([]model.LifecycleHook, []UnknownField, error) {
	var raw []RawHook
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return nil, nil, fmt.Errorf("decode lifecycle hooks: %w", err)
	}
	return NormalizeHooks(raw, nil)
}

// RawHook is the YAML shape of one lifecycle hook, the syntax of one item of a
// compose command's hooks: list. A nil event field means the item does not set
// that event.
type RawHook struct {
	Name       string   `yaml:"name" json:"name"`
	Resource   string   `yaml:"resource" json:"resource"`
	CreatePre  *RawExec `yaml:"create_pre" json:"create_pre"`
	CreatePost *RawExec `yaml:"create_post" json:"create_post"`
	StartPre   *RawExec `yaml:"start_pre" json:"start_pre"`
	StartPost  *RawExec `yaml:"start_post" json:"start_post"`
	StopPre    *RawExec `yaml:"stop_pre" json:"stop_pre"`
	StopPost   *RawExec `yaml:"stop_post" json:"stop_post"`
	RemovePre  *RawExec `yaml:"remove_pre" json:"remove_pre"`
	RemovePost *RawExec `yaml:"remove_post" json:"remove_post"`
	// Unknown captures unrecognized item keys so the caller can warn about
	// them.
	Unknown map[string]any `yaml:",inline" json:"-"`
}

// RawExec is the YAML shape of one hook event: either an argv list or a
// mapping with args and on_error; see [RawExec.UnmarshalYAML].
type RawExec struct {
	Args    []string      `yaml:"args" json:"args"`
	OnError model.OnError `yaml:"on_error" json:"on_error"`
	// Unknown captures unrecognized keys of the mapping form so the caller can
	// warn about them.
	Unknown map[string]any `yaml:",inline" json:"-"`
}

// UnknownField is one key [NormalizeHooks] did not recognize.
type UnknownField struct {
	// Hook is the name of the hook the key is in.
	Hook string
	// Event is the event the key is in, empty for a key of the hook itself.
	Event model.LifecycleEvent
	Field string
}

func (f UnknownField) String() string {
	if f.Event == "" {
		return fmt.Sprintf("hook %q: unknown field %q", f.Hook, f.Field)
	}
	return fmt.Sprintf("hook %q: %s: unknown field %q", f.Hook, f.Event, f.Field)
}

// UnmarshalYAML accepts either a sequence, read as the argv list with the
// default on_error, or a mapping with the [RawExec] fields.
func (e *RawExec) UnmarshalYAML(node *yaml.Node) error {
	switch node.Kind {
	case yaml.SequenceNode:
		var args []string
		if err := node.Decode(&args); err != nil {
			return err
		}
		*e = RawExec{Args: args}
		return nil
	case yaml.MappingNode:
		type rawExec RawExec
		var r rawExec
		if err := node.Decode(&r); err != nil {
			return err
		}
		*e = RawExec(r)
		return nil
	default:
		return fmt.Errorf(
			"line %d: hook event must be an argv list or a mapping with args and on_error",
			node.Line,
		)
	}
}

// Events yields the event fields h sets, in [model.LifecycleEvents] order.
func (h RawHook) Events() iter.Seq2[model.LifecycleEvent, *RawExec] {
	return func(yield func(model.LifecycleEvent, *RawExec) bool) {
		for _, f := range [...]struct {
			event model.LifecycleEvent
			exec  *RawExec
		}{
			{model.LifecycleCreatePre, h.CreatePre},
			{model.LifecycleCreatePost, h.CreatePost},
			{model.LifecycleStartPre, h.StartPre},
			{model.LifecycleStartPost, h.StartPost},
			{model.LifecycleStopPre, h.StopPre},
			{model.LifecycleStopPost, h.StopPost},
			{model.LifecycleRemovePre, h.RemovePre},
			{model.LifecycleRemovePost, h.RemovePost},
		} {
			if f.exec != nil && !yield(f.event, f.exec) {
				return
			}
		}
	}
}

// NormalizeHooks turns raw into validated hooks. subst rewrites every
// argument, as compose interpolates variables; nil leaves arguments as they
// are. An omitted on_error resolves to [model.OnErrorFail], so the short argv
// form and an explicit on_error: fail compare equal. unknown lists the keys
// raw carries that no field takes, item keys before event keys and each group
// in sorted order.
func NormalizeHooks(
	raw []RawHook,
	subst func(string) (string, error),
) (hooks []model.LifecycleHook, unknown []UnknownField, err error) {
	if len(raw) == 0 {
		return nil, nil, nil
	}
	hooks = make([]model.LifecycleHook, 0, len(raw))
	for i, rh := range raw {
		if rh.Name == "" {
			return nil, nil, fmt.Errorf("hooks[%d]: name is required", i)
		}
		for _, k := range slices.Sorted(maps.Keys(rh.Unknown)) {
			unknown = append(unknown, UnknownField{Hook: rh.Name, Field: k})
		}
		events := make(map[model.LifecycleEvent]model.LifecycleExec)
		for ev, exec := range rh.Events() {
			for _, k := range slices.Sorted(maps.Keys(exec.Unknown)) {
				unknown = append(unknown, UnknownField{Hook: rh.Name, Event: ev, Field: k})
			}
			args := slices.Clone(exec.Args)
			if subst != nil {
				for j, arg := range args {
					v, err := subst(arg)
					if err != nil {
						return nil, nil, fmt.Errorf(
							"hook %q: %s: args[%d] interpolation: %w", rh.Name, ev, j, err)
					}
					args[j] = v
				}
			}
			events[ev] = model.LifecycleExec{Args: args, OnError: exec.OnError.Resolved()}
		}
		hooks = append(hooks, model.LifecycleHook{
			Name:     rh.Name,
			Resource: rh.Resource,
			Events:   events,
		})
	}
	if err := model.ValidateLifecycleHooks(hooks); err != nil {
		return nil, nil, err
	}
	return hooks, unknown, nil
}
