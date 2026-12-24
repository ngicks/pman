package healthcheck

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ngicks/pman/common/model"
)

// Probe is one run of a healthcheck test.
type Probe struct {
	Argv []string
	Dir  string
	Env  []string
	// Timeout bounds the probe. A probe still running at its end is killed,
	// along with its process group, and fails.
	Timeout time.Duration
	// OutputLimit is the number of bytes of output the result keeps. Zero
	// keeps all of it.
	OutputLimit int
}

// ProbeResult is the outcome of [RunProbe].
type ProbeResult struct {
	Start time.Time
	End   time.Time
	// ExitCode is the exit code of the probe, or -1 when it did not exit on
	// its own: it timed out, was killed by a signal or did not start.
	ExitCode int
	// Output is the combined stdout and stderr of the probe, cut at
	// [Probe.OutputLimit] bytes. A probe that did not start or timed
	// out gets the reason appended.
	Output string
	// TimedOut reports that the probe ran out of its timeout.
	TimedOut bool
}

// Passed reports whether the probe exited 0 within its timeout.
func (r ProbeResult) Passed() bool {
	return r.ExitCode == 0 && !r.TimedOut
}

// LogEntry returns r as it goes into [model.HealthState.Log].
func (r ProbeResult) LogEntry() model.HealthLogEntry {
	return model.HealthLogEntry{
		Start:    r.Start,
		End:      r.End,
		ExitCode: r.ExitCode,
		Output:   r.Output,
	}
}

// probeWaitDelay bounds how long RunProbe waits for the output pipe to close
// once the probe has exited. A process the probe left behind may hold the
// pipe open, and the probe's result does not depend on it.
const probeWaitDelay = 500 * time.Millisecond

// RunProbe runs p in a process group of its own and returns how it ended.
// Once the probe is over, the whole group is killed, so nothing it started
// outlives it. The error reports an empty argv or a cancelled ctx: a probe
// that fails to start is a failed probe.
//
// A program name without a slash is looked up in the PATH of p.Env, the one
// the command itself runs with, rather than in the PATH of this process. An
// Env without PATH falls back to the PATH of this process, as os/exec does.
func RunProbe(ctx context.Context, p Probe) (ProbeResult, error) {
	if len(p.Argv) == 0 || p.Argv[0] == "" {
		return ProbeResult{}, errors.New("healthcheck: probe needs a program name")
	}
	probeCtx, cancel := context.WithTimeout(ctx, p.Timeout)
	defer cancel()

	out := &cappedBuffer{limit: p.OutputLimit}
	cmd := exec.CommandContext(probeCtx, p.Argv[0], p.Argv[1:]...)
	if path, ok := envPath(p.Env); ok && !strings.Contains(p.Argv[0], "/") {
		cmd.Path, cmd.Err = lookPath(p.Argv[0], path, p.Dir)
	}
	cmd.Dir = p.Dir
	cmd.Env = p.Env
	cmd.Stdout = out
	cmd.Stderr = out
	cmd.WaitDelay = probeWaitDelay
	setProbeGroup(cmd)

	res := ProbeResult{Start: time.Now(), ExitCode: -1}
	if err := cmd.Start(); err != nil {
		res.End = time.Now()
		if ctx.Err() != nil {
			return ProbeResult{}, ctx.Err()
		}
		res.Output = fmt.Sprintf("start probe: %v", err)
		return res, nil
	}
	err := cmd.Wait()
	res.End = time.Now()
	killProbeGroup(cmd)

	if ctx.Err() != nil {
		return ProbeResult{}, ctx.Err()
	}
	res.Output = out.String()
	if probeCtx.Err() != nil && (cmd.ProcessState == nil || !cmd.ProcessState.Success()) {
		res.TimedOut = true
		res.Output += fmt.Sprintf("\nhealthcheck timed out after %s", p.Timeout)
		return res, nil
	}
	if cmd.ProcessState != nil {
		res.ExitCode = cmd.ProcessState.ExitCode()
	}
	var exitErr *exec.ExitError
	if err != nil && !errors.As(err, &exitErr) && !errors.Is(err, exec.ErrWaitDelay) {
		res.Output += fmt.Sprintf("\nwait probe: %v", err)
	}
	return res, nil
}

// envPath returns the value of the last PATH entry of env, the one os/exec
// hands to the child, and whether env has one.
func envPath(env []string) (string, bool) {
	for _, kv := range slices.Backward(env) {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			return v, true
		}
	}
	return "", false
}

// lookPath finds the executable file name in the directories of path. A
// relative directory is relative to dir, the directory the probe runs in.
func lookPath(name, path, dir string) (string, error) {
	for _, d := range filepath.SplitList(path) {
		if d == "" {
			d = "."
		}
		if !filepath.IsAbs(d) {
			d = filepath.Join(dir, d)
		}
		candidate := filepath.Join(d, name)
		if isExecutable(candidate) {
			return candidate, nil
		}
	}
	return "", &exec.Error{Name: name, Err: exec.ErrNotFound}
}

func isExecutable(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Mode().IsRegular() && fi.Mode().Perm()&0o111 != 0
}

// cappedBuffer keeps the first limit bytes written to it, or every byte when
// limit is zero. It accepts every
// write in full: an error would stop the copy from the probe's pipe, and a
// probe that writes more would then block on the full pipe until its timeout.
type cappedBuffer struct {
	mu    sync.Mutex
	limit int
	buf   []byte
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.limit == 0 {
		b.buf = append(b.buf, p...)
	} else if room := b.limit - len(b.buf); room > 0 {
		b.buf = append(b.buf, p[:min(room, len(p))]...)
	}
	return len(p), nil
}

func (b *cappedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.buf)
}
