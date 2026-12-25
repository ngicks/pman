package compose

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
)

// workdirHash returns the first 12 hex characters of sha256(realWorkDir).
// realWorkDir is in the form of [realpath.Resolve], so one directory has one
// hash whichever symlink it is reached through.
func workdirHash(realWorkDir string) string {
	sum := sha256.Sum256([]byte(realWorkDir))
	return hex.EncodeToString(sum[:])[:12]
}

// escapeName replaces every '-' in s with '--', making the component
// distinguishable from the separator '-' in the generated name.
func escapeName(s string) string {
	return strings.ReplaceAll(s, "-", "--")
}

// GenerateName returns the deterministic pman command base name for a compose
// command. Format: <workdir-hash>-<escaped-project>-<escaped-command>
// Every '-' in project or command is replaced by '--'; the workdir-hash is hex
// (never contains '-'), so the generated form is uniquely decomposable. The
// concrete per-replica command name is the base with a scale-index suffix; see
// [InstanceName].
func GenerateName(wdHash, project, command string) string {
	return wdHash + "-" + escapeName(project) + "-" + escapeName(command)
}

// GenerateProjectIdentity returns the opaque ownership identity string for a
// compose project's mux dashboard. Format: <workdir-hash>-<escaped-project>
//
// This is the prefix of [GenerateName] without the command segment. It is
// stable across commands and replicas within the same project: every dashboard
// window built for this (workdir, project) pair carries this identity,
// regardless of which layout or scale replica is active.
//
// The identity is passed as [mux.RunOptions.Identity] when building or cycling
// a compose mux dashboard, and as [mux.DownOptions.Identity] when tearing it
// down. Standalone mux uses a different default (the window name); only compose
// passes this value explicitly.
//
// wdHash must be the value returned by workdirHash for the project's real
// working directory; project is the resolved project name. Both match the
// inputs to [GenerateName], so the identity is always a strict prefix of any
// generated command name for this project. An empty project name is a name like
// any other here ("<wdHash>-"): the work directory alone still tells one
// unnamed project from another.
func GenerateProjectIdentity(wdHash, project string) string {
	return wdHash + "-" + escapeName(project)
}

// InstanceName returns the concrete pman command name for replica scaleIndex
// (1-based) of the command whose base name is base: "<base>-<scaleIndex>". The
// index is plain decimal (never contains '-'), so the suffix is always
// recoverable as the run of digits after the final '-'.
func InstanceName(base string, scaleIndex int) string {
	return base + "-" + strconv.Itoa(scaleIndex)
}

// stripScaleIndexSuffix is the inverse of [InstanceName]: it removes the
// "-<scaleIndex>" suffix from instanceName to recover the base generated name.
// When the suffix is absent (scaleIndex <= 0 or no match), instanceName is
// returned unchanged.
func stripScaleIndexSuffix(instanceName string, scaleIndex int) string {
	if scaleIndex <= 0 {
		return instanceName
	}
	return strings.TrimSuffix(instanceName, "-"+strconv.Itoa(scaleIndex))
}

// hashCanonical is the canonical struct used as hash input.
// Fields that affect runtime behavior are included; compose metadata (file path,
// project name, generated labels) are excluded so the hash reflects only the
// command's execution identity.
//
// Excluded fields:
//   - ComposeFile, Project (compose metadata, not runtime)
//   - GeneratedName (derived from WorkDir+Project+Command)
//   - reserved compose labels (added at plan time)
//
// Fields added after the format was first used are omitted when unset
// (stop_grace_period, stop, healthcheck), so a command that sets none of them keeps the hash
// it had before they existed and is not recreated.
type hashCanonical struct {
	Name            string            `json:"name"`
	Args            []string          `json:"args"`
	Dir             string            `json:"dir"`
	Env             []string          `json:"env"` // sorted KEY=VALUE; env_file + env: merged
	ImportHostEnv   bool              `json:"import_host_env"`
	InjectEnv       bool              `json:"inject_env"`
	RestartPolicy   string            `json:"restart_policy"`
	MaxRetries      int               `json:"max_retries,omitzero"`
	StopSignal      string            `json:"stop_signal"`
	StopGracePeriod time.Duration     `json:"stop_grace_period,omitzero"`
	Stop            []string          `json:"stop,omitzero"`
	Healthcheck     *hashHealthcheck  `json:"healthcheck,omitzero"`
	Tty             bool              `json:"tty"`
	ScrollbackBytes int               `json:"scrollback_bytes"`
	LogDriver       string            `json:"log_driver"`
	LogOpts         map[string]string `json:"log_opts,omitzero"`
	UserLabels      map[string]string `json:"user_labels,omitzero"`
	After           []hashAfterSpec   `json:"after,omitzero"`
	// Hooks keeps declaration order, so reordering the hooks: list counts as a
	// config change, as reordering args does.
	Hooks []hashLifecycleHook `json:"hooks,omitzero"`
}

// hashHealthcheck mirrors [model.Healthcheck] field by field, so a change to
// the model's JSON shape cannot move the digest by itself.
type hashHealthcheck struct {
	Test        []string      `json:"test"`
	Interval    time.Duration `json:"interval,omitzero"`
	Timeout     time.Duration `json:"timeout,omitzero"`
	StartPeriod time.Duration `json:"start_period,omitzero"`
	Retries     int           `json:"retries,omitzero"`
	OnFailure   string        `json:"on_failure,omitzero"`
	NoTimer     bool          `json:"no_timer,omitzero"`

	StartInterval time.Duration           `json:"start_interval,omitzero"`
	Startup       *hashStartupHealthcheck `json:"startup,omitzero"`
	MaxLogCount   *int                    `json:"max_log_count,omitzero"`
	MaxLogSize    *int                    `json:"max_log_size,omitzero"`
}

// hashStartupHealthcheck mirrors [model.StartupHealthcheck].
type hashStartupHealthcheck struct {
	Test     []string      `json:"test"`
	Interval time.Duration `json:"interval,omitzero"`
	Timeout  time.Duration `json:"timeout,omitzero"`
	Retries  int           `json:"retries,omitzero"`
	Success  int           `json:"success,omitzero"`
}

type hashAfterSpec struct {
	Name      string `json:"name"`
	Condition string `json:"condition"`
}

type hashLifecycleHook struct {
	Name     string `json:"name"`
	Resource string `json:"resource,omitzero"`
	// encoding/json sorts map keys, so the event order is deterministic.
	Events map[string]hashLifecycleExec `json:"events"`
}

type hashLifecycleExec struct {
	Args    []string `json:"args"`
	OnError string   `json:"on_error"`
}

// Hash computes the config hash for a normalized command.
// Returns a string of the form "sha256:<64-hex-chars>".
// The hash is computed over a small canonical struct that excludes compose
// metadata (file path, project name) and generated labels.
func Hash(cmd Command) (string, error) {
	var logOpts map[string]string
	if len(cmd.LogOpts) > 0 {
		logOpts = cmd.LogOpts
	}

	var userLabels map[string]string
	if len(cmd.Labels) > 0 {
		userLabels = cmd.Labels
	}

	var afterList []hashAfterSpec
	if len(cmd.After) > 0 {
		afterList = make([]hashAfterSpec, len(cmd.After))
		for i, a := range cmd.After {
			afterList[i] = hashAfterSpec{Name: a.Name, Condition: string(a.Condition)}
		}
		slices.SortFunc(afterList, func(a, b hashAfterSpec) int {
			return strings.Compare(a.Name, b.Name)
		})
	}

	var hooks []hashLifecycleHook
	if len(cmd.Hooks) > 0 {
		hooks = make([]hashLifecycleHook, len(cmd.Hooks))
		for i, h := range cmd.Hooks {
			events := make(map[string]hashLifecycleExec, len(h.Events))
			for ev, e := range h.Events {
				events[string(ev)] = hashLifecycleExec{
					Args:    e.Args,
					OnError: string(e.OnError.Resolved()),
				}
			}
			hooks[i] = hashLifecycleHook{Name: h.Name, Resource: h.Resource, Events: events}
		}
	}

	var stop []string
	if len(cmd.Stop) > 0 {
		stop = cmd.Stop
	}

	var healthcheck *hashHealthcheck
	if hc := cmd.Healthcheck; hc != nil {
		healthcheck = &hashHealthcheck{
			Test:        hc.Test,
			Interval:    time.Duration(hc.Interval),
			Timeout:     time.Duration(hc.Timeout),
			StartPeriod: time.Duration(hc.StartPeriod),
			Retries:     hc.Retries,
			OnFailure:   string(hc.OnFailure),
			NoTimer:     hc.NoTimer,

			StartInterval: time.Duration(hc.StartInterval),
			MaxLogCount:   hc.MaxLogCount,
			MaxLogSize:    hc.MaxLogSize,
		}
		if s := hc.Startup; s != nil {
			healthcheck.Startup = &hashStartupHealthcheck{
				Test:     s.Test,
				Interval: time.Duration(s.Interval),
				Timeout:  time.Duration(s.Timeout),
				Retries:  s.Retries,
				Success:  s.Success,
			}
		}
	}

	envCopy := make([]string, len(cmd.Env))
	copy(envCopy, cmd.Env)
	slices.Sort(envCopy)

	canon := hashCanonical{
		Name:            cmd.Name,
		Args:            cmd.Args,
		Dir:             cmd.Dir,
		Env:             envCopy,
		ImportHostEnv:   cmd.ImportHostEnv,
		InjectEnv:       cmd.InjectEnv,
		RestartPolicy:   string(cmd.RestartPolicy),
		MaxRetries:      cmd.MaxRetries,
		StopSignal:      cmd.StopSignal,
		StopGracePeriod: cmd.StopGracePeriod,
		Stop:            stop,
		Healthcheck:     healthcheck,
		Tty:             cmd.Tty,
		ScrollbackBytes: cmd.ScrollbackBytes,
		LogDriver:       string(cmd.LogDriver),
		LogOpts:         sortedMapCopy(logOpts),
		UserLabels:      sortedMapCopy(userLabels),
		After:           afterList,
		Hooks:           hooks,
	}

	data, err := json.Marshal(canon)
	if err != nil {
		return "", fmt.Errorf("marshal hash input: %w", err)
	}

	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

// sortedMapCopy returns a new map with the same contents as m (for deterministic
// JSON marshaling — Go's encoding/json already sorts map keys, but we make a
// copy to avoid aliasing).
func sortedMapCopy(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	maps.Copy(out, m)
	return out
}
