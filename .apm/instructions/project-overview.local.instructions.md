---
description: "Distilled project overview: architecture, package map, conventions, and tooling for pman"
applyTo: "*"
---

# pman — Project Overview

> Companion to `base.local.instructions.md`. That file has the short pitch and the
> tooling rules; this file is the distilled architecture + code map. Where the two
> disagree, trust this one — `base` keeps only a coarse structure tree.

## What it is

A **daemonless** shell-command supervisor in Go. Self-description from `root.go`:
_"podman without pods, the tmux without terminals."_ It starts blocking commands in the
background, persists their config/state, and lets you control them over CLI and a TUI.

- Five Go modules, no root `go.mod`, Go `1.27.0`. Dependencies point one way:
  `pmancli` → `pmanlib` → `common`, `pmancli` → `common`, `pmon` → `common`, and
  `pmancli` and `pmon` → `libghostty-vt-go`.
  - `common/` = `github.com/ngicks/pman/common`, what pman and the monitor share: the
    model, the config, the log driver, the event log, the Cap'n Proto wire schema, the attach
    frame codec, the state file format, the PID lock, the pmon command line, the monitor client
    and the generic `pkg/` packages. It imports no SQLite, no cobra, no bubbletea and no lipgloss.
  - `pmanlib/` = `github.com/ngicks/pman/pmanlib`, the library: the Service, compose,
    lifecycle, mux, the store and `pmonctl`, pman's side of the monitor. It imports no cobra,
    bubbletea or lipgloss.
  - `pmancli/` = `github.com/ngicks/pman/pmancli`, the binary: cobra wiring, CLI
    presentation, the TUI and the e2e suite. Its `go.mod` requires `pmanlib` by
    pseudo-version.
  - `pmon/` = `github.com/ngicks/pman/pmon`, the `pmon` monitor binary: pflag parsing
    in `cmd/pmon`, the run in package `pmon/pmon`, the monitor in `pmon/monitor`. It imports
    `common`, `libghostty-vt-go` and third-party packages only; the import ban test (see
    Build) enforces it.
  - `libghostty-vt-go/` = `github.com/ngicks/pman/libghostty-vt-go`, libghostty-vt translated
    from WebAssembly to Go behind a small wrapper, package `ghosttyvt`. It is the terminal
    emulator of the monitor's screen mirror and of the TUI's terminal preview. It imports no
    other module.
  - `pmanlib`, `pmancli` and `pmon` require `common` by pseudo-version, and `pmancli` and
    `pmon` require `libghostty-vt-go` the same way. No `go.mod`
    carries a `replace` directive; `TestGoModIsInstallable` in the e2e suite enforces it for
    `pmancli` and `pmanlib`.
  - The uncommitted `go.work` (created by `just work`) joins every module for local work.
- Two binaries: `pmancli/cmd/pman` → `bin/pman` and `pmon/cmd/pmon` →
  `bin/pmon` (`/bin` is gitignored).
- Version constants: `<module>/internal/libver/libver.go` in each of the five modules
  (currently `v0.1.3-devel`). `common.Version()` (`common/version.go`) exposes common's
  version and `pman.Version()` (`pmanlib/pman/version.go`) the library's to other
  modules. `kama ver` of the external kamacli module (pinned in the `justfile`) is
  the release tool, run as `just ver <args>`. `just ver ls` lists the modules, the version in
  each constant, the highest tag and whether the module changed since that tag. `just ver bump`
  finds a constant by its `//kama:textmod libver, format="ver"` directive and releases the
  modules named, or every updated module and its dependents, dependencies first: it pins the
  in-repo dependencies, rewrites the constant, commits, tags `<module>/<version>`, bumps to the
  next `-devel` and pushes (e.g. `just ver bump --release`; add `--dry-run` to preview).
- The bubbletea TUI in `pmancli/pman/tui` is functional end-to-end.

Paths below are relative to the module that holds them: `pman/pmonctl` means
`pmanlib/pman/pmonctl`, `pman/cli` means `pmancli/pman/cli`, and `monitor/` means
`pmon/monitor/`. Packages of `common` are written with their module, e.g. `common/config`.

## Runtime architecture — the mental model

There is **no central daemon**. Every supervised command gets its **own monitor process**.
Two process roles per command:

1. **Service / CLI** (short-lived): the `pman <verb>` invocation you type. Stateless across
   calls — everything it needs is on disk (SQLite + per-command dirs). Code: `pman`,
   the `Service` type in `pman/pman.go`.
2. **Monitor** (long-lived, detached): the `pmon` binary, supervising one child command.
   Code: `Monitor` in the `pmon/monitor` package (`mon*.go`). It never opens SQLite: it
   records state in files that pman folds into the store.

**Spawn path** (`Service.Start` → `pman/pmonctl/pmon.go`, `pman/pmonctl/mon_spawn_posix.go`):

- The monitor is the separate `pmon` binary (`pmon` module). `Service.Start` first
  resolves it with `pmonctl.ResolvePmonPath`: `Config.PmonPath` (file key `pmon_path`, env
  `PMAN_PMON_PATH`) wins, else `exec.LookPath("pmon")`; the result is absolute. A miss
  fails the start with `pmonctl.ErrPmonNotFound`, before any lifecycle hook runs and before any
  state write, so the record keeps its state. There is no fallback to the pman binary.
- A start of an `exited` or `failed` command first waits up to `pmonctl.MonitorShutdownWait`
  for the previous monitor to release the PID lock (`pmonctl.AwaitMonitorExit`), before any
  lifecycle hook runs. A lock still held after that fails the start with
  `pmonctl.ErrMonitorShuttingDown`, unless the command is running by then.
- `SpawnMonitor` runs `pmonctl.PmonArgv`: `<pmon> --data-dir D --runtime-dir R
  --transient-store=BOOL [--config C] --id ID --name NAME [--exit-command PATH [--exit-command-arg=ARG]...]`, so the child
  resolves the same store and the same file-only settings. `common/pmoncmd` owns the flag
  names and `pmoncmd.Argv`; pman builds the argv with it, `pmon/cmd/pmon` parses it, and the
  daemon stage rebuilds it. The exit command is the argv of the `config.ReexecArgv.Cleanup`
  builder (`pman __cleanup --id ID` with the store flags and `--config`); without the builder the
  monitor gets none. `SpawnMonitor` then **waits** for that process.
- That first process is only the intermediate of a **double-fork**: `monitor.DaemonizeMonitor`
  (`monitor/daemonize_posix.go`) does `setsid`, re-execs its own `os.Executable()` (never a
  fresh PATH lookup) as the real daemon with stdio → `/dev/null` and the
  `__PMAN_INTERNAL_MONITOR_DAEMON` marker (`pmoncmd.EnvDaemon`) set, releases it (reparented
  to init), and exits; reaping the intermediate avoids a zombie and surfaces daemonization
  errors.
- The CLI then polls (`pmonctl.WaitForState`, every 50 ms), folding the monitor's state files
  into the store at each poll, until the state flips `starting` → `running`.
- Version check (`pman/pman_version_check.go`): after a start reaches `running`, the
  Service calls the monitor's `version` method. It compares the `common` versions of both
  sides (`common.Version()`, `golang.org/x/mod/semver`) and the protocol versions
  (`wire.ProtocolVersion`). A monitor whose `common` is older than the caller's or no semantic
  version, one that speaks another protocol version, or one answering with an unimplemented
  exception (`pmonclient.ErrUnimplemented`) becomes a `pman.VersionSkew` handed to the
  `pman.WithVersionSkewHandler` service option and logged at warn. Any other error (the
  monitor is already gone) is a debug log. The check never
  fails a start. The CLI wiring (`startingService` in `./cmd`) installs `cli.StartNotes` for
  `start` / `run` / `restart` and compose `up` / `start` / `restart` / `scale`. It prints one
  stderr line per distinct skew after the verb ends, and one stderr line per distinct
  healthcheck timer error as it arrives (`cli.HealthcheckTimerNotes`; above the TTY progress
  block through `ttyReporter.Interrupt`), then names the other commands that failed with the
  same error after the verb ends. The TUI installs no handler.
- The multiplexer panes still re-exec `pman`: `mux.PaneArgvOpts{Config}` calls the
  `config.ReexecArgv` `Attach` / `Logs` builders, and frame components call `Widget`.
  `cli.ReexecArgv` fills them where `./cmd` loads the config. A missing builder fails with
  `config.ErrNoReexecArgv`.

**Monitor lifecycle** (`monitor/mon_run.go`, `monitor/mon.go`):

- `RunMonitor` takes an exclusive `flock` on the PID file (dedupe guard), then checks that the
  command's `config.json` still exists; a missing one means the command was removed, and the
  monitor exits without running it. It writes its PID into the PID file, listens on
  `pmon.sock` and `attach`, and writes `state.json` (`starting`, with the socket path). It takes
  the command name from `--name` and opens no store.
- State files (`common/monstate`, in `<data-dir>/commands/<id>/`): `state.json` is replaced
  atomically (temp file, then rename) on every change; `exits.jsonl` gets one line per run end
  before `state.json` changes. The event goes to the event log before `state.json` changes,
  and the run end is written before the PID lock is released. The `status` method answers from
  the monitor's memory.
- `runLoop` re-reads `config.json` each iteration (live edits apply on restart) and honors
  `RestartPolicy` (`no` / `on-failure[:N]` / `always`).
- `runOnce` wires the child: PTY (`creack/pty`) when `Tty`, else pipes; sets `Setsid` (its own
  session on both paths) and a `cmd.Cancel` hook that signals the whole **process group**. Hooks
  keep `Setpgid` and stay in the monitor's session. Output fans out to: ring buffer
  (scrollback) + log-driver file + a broadcaster of log lines (`subscribeLogs`) + the attach
  hub (raw attach clients).
- Stop (`Monitor.StopProcess`; from `pman stop` / `restart` / `rm --force`, the stop phase of
  compose stop / down / restart / recreate, and the TUI). The grace is `-t` when given, else
  `CommandConfig.StopTimeout` (`create --stop-timeout`, compose `stop_grace_period`), else 10 s
  (`stopTimeout` in `pman/pman_stop.go`). A command without a stop command gets the stop
  signal at once and SIGKILL one grace later. A command with `CommandConfig.StopCommand` (compose
  `stop:`) stops in two stages (`stopSequence` in `monitor/stop_command.go`): the monitor runs
  the stop command in the command's dir with the hook env plus `PMAN_MAIN_PID`, output
  discarded, bounded by the grace; kills and reaps the stop command's pgid; sends the stop signal
  only when the run's pgid still has members; and arms SIGKILL one more grace later. Such a stop
  takes up to 2x the grace, and the client waits 2x (`stopWait`). The first graceful stop begins
  the sequence and a later one leaves it be; a SIGKILL stop skips the stop command or kills it.
- Forced kill (`Monitor.forceKill`): the SIGKILL that follows a graceful stop (the monitor's
  deadline or the client's escalation) latches `forceKilled` when it reaches the run, and so does
  the in-stop await's SIGKILL by pid to a survivor in its own pgid (`noteSurvivorKilled`) while a
  graceful stop is in progress; a SIGKILL asked for in its own right latches nothing. The first latch appends one `stopped` event with
  `signal=9 reason=timeout`. The run end then records the `force_killed` anomaly and sets
  `CommandState.ForceKilled` (reset on the next start). `StopResult.ForceKilled` feeds the
  `pman stop` stderr line; compose `stopped` progress records carry `forceKilled` (stop, down,
  recreate; restart and scale-down emit no `stopped` record); the TUI marks the row.
- Adopted children (`monitor/children.go`, `monitor/adopted_linux.go`): the monitor is a subreaper
  (Linux), so every descendant whose parent exited becomes its child. A reaper driven by SIGCHLD
  waits on each adopted zombie, in any session, from before the first run until the streams have
  finished at shutdown. It signals nothing. `childRegistry` holds the pids the monitor started, because
  a foreign wait on one makes its `cmd.Wait` fail: start and wait on a process of the monitor through
  `childRegistry.start` / `childRegistry.wait`, never through `cmd.Start` / `cmd.Run` directly. The
  exit command is the exception; it starts after the reaper stopped. The run-end sweep claims the
  command's session from the reaper, because it signals by pid.
- Run end: the monitor is a subreaper (Linux). When the child exits, it handles what the run left
  in the command's session before the state flips. A process that made a session of its own (a
  detached daemon such as a shared multiplexer server) is always left alone.
  - Natural exit (crash, own exit): reap, SIGTERM by pid, 2 s, SIGKILL, reap, rescan until the
    session is empty; bounded at 10 s. Linux signals by pid only and never the process group.
    Other platforms (no subreaper, no `/proc`) probe the process group, SIGTERM it once when the
    probe finds a member, and SIGKILL it at the grace.
  - Stop: the sweep sends no signal on any platform. The stop already signalled whatever was left
    in the group, and a leftover of a wrapper that died first usually carries out the stop (podman
    waiting for its container). The monitor only reaps and waits. SIGKILL comes from the grace
    alone: the monitor escalates itself one grace after the stop signal, and the client sends its
    own when its wait runs out. An interrupted stop therefore still ends the command. After that
    SIGKILL the monitor kills each survivor in its own pgid inside the session; whatever is alive
    10 s later becomes `survivors_unreaped`. On platforms other than Linux the monitor cannot
    enumerate survivors, sends nothing after that SIGKILL, and reports no count. A stop during a
    natural-exit sweep ends that sweep's signalling at once. The grace is the single stop knob;
    wrappers do not need `exec`.
  - The output readers (pty or monitor-owned pipes) are detached after a bounded drain wait rather
    than joined, so `cmd.Wait` returns at reap time on both paths. Four anomalies
    (`reader_detached`, `survivors_unreaped`, `force_killed`, `screen_crashed`) surface as event
    attrs and `CommandState.Warnings`.
- Screen mirror (`monitor/terminal_screen.go`): `screenTracker` feeds a TTY command's output to a
  `ghosttyvt.Terminal`. It serves the attach replay and `captureScreen`, and its handlers latch
  title, bell, notification and cwd (`monitor/runtime_state.go`). A crash (`ghosttyvt.ErrTrapped`
  or a panic) disables it for the run and leaves the command alone. The monitor then logs a
  warning and writes the `screen_crashed` warning to `state.json` at once. The TUI's preview
  (`pman/tui/preview_term.go`) falls back to logs on a crash and says so in the status line.
- Shutdown (`monitor/serve.go`): SIGTERM → ctx cancel → signal child's process group → the run
  loop closes the output and state broadcasts → `stopServing` closes both listeners, waits up to
  `shutdownGrace` (5 s) for the streams to finish and their clients to hang up, closes the
  connections left → `wg.Wait()` joins the accept loops and the per-connection goroutines.
  `Close` then releases the PID lock and removes the sockets and the PID file.
- Exit command (`monitor/exit_command_posix.go`): after `Close`, a monitor that owned the run
  starts the `--exit-command` argv once, detached, and does not wait. A restart under the
  restart policy does not run it.

**The fold** (`pman/pmonctl/fold.go`, `store.FoldMonitorFiles` in `pman/store/fold.go`): the
state files are the truth and SQLite is a copy. A fold overwrites the `CommandState` row with
`state.json` and inserts every `exits.jsonl` line whose timestamp is not the instant of a stored
`CommandExitCode` row of the command, in one transaction; a repeated fold changes nothing. A fold
that has to write reads the files again after `BEGIN IMMEDIATE` and writes that read. A command without
`state.json` keeps its row; `created` is written by pman alone. Every Service read that needs
state folds first: `List` through `CleanStaleEntries`, the start wait through `WaitForState`,
and the stop waits, `wait`, `inspect` and `logs` through `Service.commandState` →
`pmonctl.FoldedCommandState`. A failed fold is logged and the row is read as it is.

**Auto-remove**: the monitor removes nothing. `pmonctl.FoldAndCleanup` removes the record and
its directories under the PID lock when a fold lands on `exited` for an auto-remove command. It
runs from the hidden `pman __cleanup --id ID` (`Service.FoldAndCleanup`), the exit command
pmon starts, and from every fold on read. `__cleanup` waits up to 7 s
(`pmonctl.MonitorShutdownWait`) for the PID lock; a fold on read only tries the lock and leaves
a busy one to a later fold. A failed or missing exit command leaves the work to the next fold.
`FoldedCommandState` reports a command without a record as a `*pmonctl.RemovedError`. The error
wraps `store.ErrCommandNotFound`. `ResolveID` returns the same sentinel for an unknown command.
`RemovedError.Final` holds the exited state that the read's own fold saw before the removal.
`wait` reads the exit code from it, and the stop path reads the forced kill from it.

**Stale cleanup** (`pman/pmonctl/mon_clean.go`): `Service.List` calls `CleanStaleEntries`. For
each `starting` or `running` command it probes the PID lock (`pidlock.Stale`; a lock nobody holds
or a missing PID file means a dead monitor), then takes the lock (`HoldPIDLock`), folds the state
files once more and marks the command `failed` ("monitor died unexpectedly") only when the state
is still `starting` or `running`. The second fold keeps a monitor that recorded its run's end
just before exiting from being marked dead. `MarkMonitorDied` (the stop path, when the socket is
unreachable) writes `state.json` too, so the next fold does not bring the old state back.

**Healthchecks** (podman's model; `pman/pman_healthcheck.go` = the run,
`pman/pman_healthcheck_timer.go` = timer scheduling, package `pman/healthcheck`): the
monitor runs no probe and the wire schema knows nothing of health. A timer driver fires
`pman healthcheck run ID` (`Service.HealthcheckRun`) every interval; that CLI process runs the
probe, records the result and carries out the on-failure action.

- Definition: `model.Healthcheck` on `CommandConfig.Healthcheck` (`Test` argv, `Interval`,
  `Timeout`, `StartPeriod`, `StartInterval`, `Retries`, `OnFailure`, `NoTimer`, `Startup`,
  `MaxLogCount`, `MaxLogSize`). `Startup` is a `model.StartupHealthcheck` (`Test`, `Interval`,
  `Timeout`, `Retries`, `Success`; 0 retries never restarts, 0 success means the first pass).
  `Create` fills the defaults: interval and timeout 30 s, also for `Startup`; retries 3;
  on-failure `none`; log count 5; log size 4096. The log limits are pointers because 0 means no
  limit. A zero `StartInterval` uses `Interval`. Sources:
  `create` / `run` `--health-cmd` (a JSON array is the argv, any other string `sh -c`),
  `--health-interval` (`disable` = `NoTimer`), `--health-timeout`, `--health-retries`,
  `--health-start-period`, `--health-on-failure`,
  `--health-start-interval`, `--health-startup-cmd` / `-interval` / `-timeout` / `-retries` /
  `-success`, `--health-max-log-count`, `--health-max-log-size`,
  `--no-healthcheck` or `--health-cmd none`
  (`cmd/pman/commands/zz_health_flags.go`); compose `healthcheck:`.
- Phases (`model.HealthPhase`, chosen by `healthcheck.Phase`): `startup` (startup probe not
  passed), `start` (`starting` within the start period, with a `StartInterval` other than
  `Interval`), `regular`. Each phase has its own timer unit and a command has one active timer.
  `Schedule` creates the timer of the wanted phase first and then stops the units of the others,
  the services last, because the caller may run inside one of them. A run that a timer fires gets
  the phase through the hidden `healthcheck run --phase P`, and switches the timer as its last
  step when the phase has changed. The recorded state chooses the probe, never the flag. After a
  restart under the restart policy the old timer stays until its next tick switches it.
- Timers: `healthcheck.Scheduler` (`Schedule(ctx, Timer{CommandId, Phase, Interval, Argv, Env})`,
  `Unschedule(ctx, id)`, both idempotent). Drivers: `systemd` (transient
  `pman-healthcheck-<id>[-startup|-start]` timer units via `systemd-run`, `--user` unless
  uid 0, one `--setenv` per `Env` entry; `Unschedule` stops the timer with a
  blocking `systemctl stop`, so
  a `Schedule` right after it does not see the old timer active, and the service with
  `--no-block`, because a run unschedules its own unit from inside that service) and `None`.
  `Env` is `PATH`, `HOME`, `XDG_*` and `PMAN_*` of `Config.DefaultEnvironment`, with
  `PMAN_TRANSIENT_STORE` set to the store the config selects.
  `healthcheck.NewScheduler(cfg.HealthcheckScheduler)` picks one; `pmanService` in `./cmd`
  installs it on every Service with `pman.WithHealthcheckScheduler`. Without the option, or with
  `None`, a start does no timer work at all. The argv is `config.ReexecArgv.Healthcheck`
  (`cli.healthcheckArgv`: `pman [--config C] --data-dir D --runtime-dir R
  --transient-store=BOOL healthcheck run --phase P ID`; `C` is the absolute path of `--config`, else of `$PMAN_CONF`).
- `Start` (and the start inside `Restart`) schedules once the command runs, unless `NoTimer`. A
  failed schedule never fails the start: it is logged and handed to
  `pman.WithHealthcheckTimerFailureHandler`. `Stop` and `Remove` unschedule before the stop, so
  a run fired during the stop grace cannot restart the command, and schedule again when the
  stop fails; the `__cleanup` of a removed command unschedules; a restart under the restart
  policy keeps the timer. A `healthcheck run`
  that finds its command not running (and not `starting`) or gone unschedules itself. One that
  finds no database does the same without creating a store.
- State: `model.HealthState` (`Status` `starting`/`healthy`/`unhealthy`, `FailingStreak`, the
  `Startup` progress, the last `MaxLogCount` probes in `Log`, output capped at `MaxLogSize`
  bytes) lives in the `CommandHealth` table, not in
  `CommandState`, because the fold overwrites `CommandState` from `state.json`.
  `Store.UpdateCommandHealth` is a read-modify-write in one `BEGIN IMMEDIATE` transaction, so
  concurrent probe runs serialize.
- Run scoping: a stored health belongs to the run whose `StartedAt`, `MonitorPID` and
  `RestartCount` it records (`HealthState.BelongsTo`). Any other run reads as `starting`
  (`healthcheck.Current`). A command without a healthcheck or that is not running has no health.
- Transitions (`healthcheck.Next`): a pass makes `healthy` and resets the streak; a fail adds to
  the streak and a streak of `Retries` makes `unhealthy`; a fail of a `starting` command within
  `StartPeriod` of the run's start is logged and counts for nothing. A status change appends a
  `health_status` event (attrs `health_status`, `failing_streak`). `healthcheck.NextStartup`
  handles a startup probe: it only counts and logs, and the status stays `starting`. Startup
  passes and failures add up over the run. `Startup.Retries` failures restart the command through
  `healthcheckAction`.
- On-failure: every probe that records `unhealthy` acts again, as podman does. Just before it
  acts, `healthcheckAction` folds the state again and acts only while the recorded health still
  `BelongsTo` the current run, so a run replaced by a stop or a restart since the probe started
  gets no action. A stop in progress is still the current run, so the guard does not cover the
  stop grace; unscheduling before the stop does. `kill` = SIGKILL through the monitor's stop,
  `stop` = the hooked stop, both suppress the restart policy and then unschedule; `restart` =
  `Service.Restart`, whatever the policy. That restart leaves the timer to `healthcheckAction`,
  which schedules it after the start hooks: a phase switch ends the process that asks for it.
- Readers: `InspectOutput.Health`, `store.CommandEntry.Health` (filled by `Service.List`; `ls`
  HEALTH column, template func `health`), `compose.CommandStatus.Health` (`compose ps` HEALTH,
  template func `healthStatus`), the TUI row mark `unhealthy`. `wait --condition healthy`
  (`pman.WaitConditionHealthy`) fails at once without a healthcheck and fails on `unhealthy` or
  a run end (`ErrUnhealthy`, `ErrRunEnded`). Compose `after: condition: healthy` makes `up`
  wait, with no timeout, for every replica of the dependency (`PhaseWaiting` →
  `PhaseHealthy` / `PhaseUnhealthy`, `PhaseError` when the context ends the wait); a dependency
  without a healthcheck is a normalize error.
- `healthcheck run` exits 0 on a passed probe; otherwise it prints the status and returns
  `cli.ExitCodeError{Code: 1}`.

**TUI compose down job** (`cli/compose_down_job.go`, `cli/compose_down_follow.go`): `D` then `y`
in a widget launches a supervised command `<workdir-hash>-<project>.down` running
`pman compose down --progress json --close-windows` with the widget's environment, so the down
survives the widget. It carries `compose.LabelJob*` labels, never the project labels, and the TUI
hides it from command lists. Launches serialize on a flock at
`<runtime-dir>/compose-jobs/<name>.lock`: a running job, or one that ended after the request, is
reused; any other record is replaced only while the launcher holds its PID lock
(`pmonctl.HoldPIDLock`). Widgets follow the job's JSON log and exit event for the summary. A
`created` record whose job lock and PID lock are both free never ran: find reports it finished
and the follow ends with "compose down job did not start"; a failed start removes the record.

**Two kinds of hooks.** Keep them apart in code and docs.

- Output hooks (`model.HookSet`, `CommandConfig.Hooks`, config `default_hooks`, frame `hooks:`):
  the monitor reacts to bell / title / notification sequences in the output and runs an argv
  fire-and-forget with `PMAN_HOOK_EVENT/TITLE/BODY` (`monitor/hooks.go`).
- Lifecycle hooks (`model.LifecycleHook`, `CommandConfig.LifecycleHooks` + `LifecycleContext`,
  `pman create/run --lifecycle-hooks FILE`, compose `hooks:`): the `pman/lifecycle` package
  runs them around `Service.Create/Start/Stop/Remove/Restart` (`pman/pman_lifecycle.go` wires
  a `lifecycle.Backend` of the hook-free verbs, so hook commands fire no hooks of their own).
  Each event runs as an exec command `<owner>.hook.<hook>.<event>` (k8s-file, removed on
  success, kept on failure); a resource value lives in a never-started holder `<owner>.res.<key>`
  with acquire/release pairing; `rm` also runs the stored stop releases unless
  `LifecycleOption.KeepStopReleases`. Intermediates carry `pman.lifecycle.*` labels plus the
  owner's `LifecycleContext.Labels`; env `PMAN_LIFECYCLE_HOOK_NAME/EVENT`,
  `PMAN_RESOURCE_KEY/VALUE`, plus `LifecycleContext.EnvAliases`. Progress reaches callers
  through `LifecycleOption.Observer` (`cli.LifecycleHookPrinter` for plain verbs, compose maps
  it to progress events); a failed hook is a `*lifecycle.HookError`. Monitor restarts under
  `RestartPolicy` and the auto-remove of `--rm` run no lifecycle hooks, so `ValidateCreate` rejects
  auto-remove with a resource or a `stop_*`/`remove_*` event. `Create` with `Replace` removes
  a hooked old command through the hooked remove path first (`removeReplaced`).
- Compose translates `hooks:` into `CreateRequest.LifecycleHooks` (part of the config hash), sets
  `LifecycleContext` (project/workdir/command/scale-index labels; `PMAN_COMPOSE_HOOK_*` and
  `PMAN_COMPOSE_RESOURCE_*` as env aliases) and orchestrates verbs: teardown permits, kept
  replicas, the down release retry and stranded releases stay in compose.

`run` = `create` + `start` (+ optional `--attach`). The hidden `pman tui __child` subcommand is
the TUI's popup child: the parent opens a multiplexer popup running it and the two talk over an
IPC socket. Cancellable stdio for `attach` / `logs` / `events` comes from the external
`github.com/ngicks/go-common/iopipe`.

## IPC — Cap'n Proto control and raw attach frames over per-command Unix sockets

- Sockets: `<runtime-dir>/cmd/<id>/pmon.sock` (control) and `<runtime-dir>/cmd/<id>/attach`
  (raw attach stream), from `config.Config.PmonSocketPath` / `AttachSocketPath`. The control
  socket path is stored in `model.CommandState.SocketPath`, so any CLI process discovers it
  without a registry.
- Schema: `common/wire/pmon.capnp` (`capnproto.org/go/capnp/v3`), generated into
  `common/wire/pmon.capnp.go` by `go generate ./wire` in `common`. `wire.ProtocolVersion`
  versions the schema and the attach frame together.
- Client: `common/pmonclient`. `Dial` opens one RPC connection and bootstraps the `Monitor`
  capability; `DialAttach` opens one attach connection.
- `Monitor` methods: `version` (`libraryVersion` = the monitor's `common` version,
  `binaryVersion` from `monitor.WithBinaryVersion`, `protocolVersion`), `status` (from the
  monitor's memory), `stop` (suppresses restart), `signal`, `writeStdin`, `resize`, `ptySize`,
  `captureScreen`, `setReportedStatus` / `getReportedStatus` / `deleteReportedStatus`,
  `subscribeLogs`, `watchRuntimeState`.
- Streams are calls on a sink capability the client passes in: `LogSink` (`offset`, `line`,
  `done`) for `logs`, `RuntimeStateSink` (`state`, `done`) for the TUI's live rows. The `-> stream`
  methods give no backpressure on their own, so the monitor sets a
  `flowcontrol.NewFixedLimiter(streamFlowLimit)` (1 MiB) on every sink. Each control connection
  gets its own server object, and the streaming or blocking handlers call `call.Go()`, so a
  stalled subscriber holds up no other call (`monitor/mon_server.go`).
- Attach stream (`common/attachframe`, `monitor/attach_server.go`): a frame is a 2-byte
  big-endian header, the top bit naming the stream and the low 15 bits the payload size
  (`MaxPayload` = 32767), then the payload. Monitor to client: stream 0 is stdout, stream 1
  stderr. Client to monitor: stream 0 is stdin; stream 1 makes the monitor close the
  connection. An empty payload ends its stream. On connect the monitor replays the scrollback
  and the terminal state, then sends live output. A client whose queue passes 16 MiB, or whose
  socket stays full for 10 s, is dropped (`pmonclient.ErrAttachCut` on the client). Resize is the
  control call `resize`; a viewer that sizes its own emulator calls `ptySize` before it connects
  (`Service.OpenAttachSession`).
- Errors (`pmonclient`): a missing socket, a refused connection or a disconnected exception
  wrap `ErrMonitorUnavailable`; an unimplemented exception wraps `ErrUnimplemented`; a `failed`
  exception becomes `*RemoteError` with the monitor's message. `captureScreen` reports an
  unavailable screen in its `unavailableReason` result.

## Persistence — SQLite

- Two separate stores exist: the persistent one, and the transient one that `Config.TransientStore`
  selects (`--transient-store`, `PMAN_TRANSIENT_STORE`, `transient_store`). Every path inside a
  store derives from `Config.DataRoot()` and `Config.RuntimeRoot()`: `DataDir` and `RuntimeDir`,
  or `<RuntimeDir>/transient/data` and `<RuntimeDir>/transient`. `<data-dir>` and `<runtime-dir>`
  in this file mean these roots. Never join a store path to `DataDir` or `RuntimeDir` directly.
- `config.Load` leaves `DataDir` and `RuntimeDir` as configured. Every re-exec forwards the
  configured dirs plus an explicit `--transient-store=true|false`; the environment of commands,
  hooks and probes carries the same three values. Forwarding a root instead would nest the
  transient dir twice. `Service.openStore` creates the transient root with mode 0700.
- SQLite (`<data-dir>/commands.db`) holds the command configs and, for state, a copy of the
  monitor's state files (see the fold above). The monitor reads each command's config from
  `<data-dir>/commands/<id>/config.json`. The schema has no column for the files.
- Driver: `modernc.org/sqlite` (pure-Go, **CGO-free**). WAL mode, busy-timeout, `foreign_keys=ON`.
- Schema (`store/schema.go`): `DBConfig`, `CommandConfig`(id, name, createdAt, JSON),
  `CommandState`(state, exitCode, JSON), `CommandExitCode`(append-only history),
  `CommandHealth`(status, failingStreak, JSON; the health of the current run, see Healthchecks).
- Domain blobs are `model.CommandConfig` / `model.CommandState` marshaled to the `JSON` columns.
- Migrations: embedded `NNNN_description.sql` files in `store/migration`, replayed as the whole
  chain for a fresh DB; the schema version is derived from the highest file
  (`migration.MaxVersion()`), so a schema change means adding a file. The user runs
  `pman migrate` when the on-disk schema is outdated.
- `ResolveID` accepts exact name → exact id → unambiguous id-prefix.
- Search: `Store.SearchCommands(ctx, SearchQuery)` (`store/search*.go`) filters on config JSON,
  state JSON and plain columns. Typed predicates (`Eq`, `Ne`, `Exists`, `HasPrefix`, `Lt`, `In`,
  `Has`, …) are ANDed, and `AnyOf` adds OR-groups. The query also orders and pages results. One
  static sqlc query (`schema/query/search.sql`) receives the predicates as a JSON parameter and
  expands them with `json_each`. A `Field` path is a literal key/index list. The store quotes
  every key, and callers never escape dotted label keys.

## Package map (current/accurate)

```
justfile                     tasks over every module; `just work` creates go.work
common/                      module github.com/ngicks/pman/common
  version.go                 Version(): common's version, compared by the skew check
  attachframe/               2-byte frame codec of the attach socket
  config/                    canonical config: Config, generated ConfigPartial, Load, paths,
                             XDG, env; reexec.go = ReexecArgv (Cleanup / Healthcheck /
                             Attach / Logs / Widget argv builders); socket and PID file paths
  eventlog/                  append-only JSONL event log; inotify(linux)/poll watcher
  logdriver/                 structured log Writer/Reader; k8sfile/ = podman k8s-file format
  model/                     domain types: CommandConfig, CommandState, EventType, RestartPolicy,
                             HookSet (output hooks), LifecycleHook (lifecycle hooks),
                             Healthcheck / HealthState
  monstate/                  state.json / exits.jsonl format, atomic writer, reader; private
                             to pman and pmon
  pidlock/                   Hold / Stale: take or probe the flock on a monitor's PID file
  pmonclient/                client of the monitor: Dial / Client (Cap'n Proto) and
                             DialAttach / AttachStream; error mapping
  pmoncmd/                   pmon's binary name, flag names, Argv, daemon env marker
  wire/                      pmon.capnp + capnpc-go output; ProtocolVersion
  internal/libver            common's version constant, rewritten by the release tool
  pkg/flock/                 advisory file locks (posix flock; no-op error elsewhere)
  pkg/hrstr/                 human-readable string/signal parsing
  pkg/loggerfactory/         slog logger construction from env/flags (pflag; pman and
                             pmon share it)
pmanlib/                     module github.com/ngicks/pman/pmanlib
  pman/                      Core "usecase" package — the Service
    pman_*.go                one file per Service verb (start/stop/restart/...)
    config.go                PmanConfig = config.Config type alias
    version.go               Version(): the library's version for other modules
    attach_session.go
    compose/                 docker-compose-like: spec, DAG (graph.go), plan, reconcile engine
    lifecycle/               per-command lifecycle hook engine: Runner over a hook-free
                             Backend, exec commands, resource holders, hook-file parsing
    healthcheck/             Scheduler interface + systemd / None drivers, NewScheduler;
                             the probe runner (RunProbe); Current / Next health transitions
    frame/                   frame defs: dock components (switcher, command) around
                             the screen edges; ordered carve of the remaining rectangle
    mux/                     pman's YAML layer: resolves command names → muxctl spec → Run
    pmonctl/                 pman's side of the monitor: pmon.go = ResolvePmonPath +
                             PmonArgv; mon_spawn*.go = SpawnMonitor, WaitForState;
                             fold.go = FoldedCommandState, FoldAndCleanup, auto-remove;
                             mon_clean.go = CleanStaleEntries, MarkMonitorDied, HoldPIDLock
      pmontest/              builds pmon from the sibling pmon module and runs it in tests
    store/                   SQLite config/state/exit-history store + migration/ chain;
                             fold.go = FoldMonitorFiles
  internal/libver            the library's version constant, rewritten by the release tool
  pkg/muxctl/                driver-agnostic terminal-multiplexer spec + Session/Pane interface
    tmux/                    concrete tmux driver (only driver implemented)
  pkg/realpath/              Resolve: the symlink-free form of every directory used as identity
  pkg/stdcopy/               demux pman's framed log stream into io.Writer (docker-style)
pmancli/                     module github.com/ngicks/pman/pmancli
  cmd/pman/                  Entry point. Thin cobra wiring ONLY (see conventions).
    main.go                  cmdsignals.NotifyContext + commands.Execute
    commands/                one file per subcommand; root.go composes them
  pman/cli/                  CLI PRESENTATION layer (tables, progress, attach, templates, tui
                             launch, version); reexec.go = ReexecArgv, the pane, cleanup
                             and healthcheck builders pmanlib re-execs; version_skew.go =
                             VersionSkewNotes; healthcheck.go = HealthcheckTimerNotes,
                             PrintHealthcheckRun
  pman/tui/                  bubbletea Model/Update/View dashboard (functional)
  internal/
    cmdsignals               ExitSignals + thin wrapper over go-common/atomicsignal
    gitinfo                  Git identity (repo URI, branch) of a working directory
    libver                   the binary's version constant, rewritten by the release tool
    templateutil             shared text/template helpers: FuncMap/FuncDocs/FuncHelp
    versioninfo              build version info: versions, VCS, Go version, build settings
  e2e/pman/                  black-box tests: TestMain builds pman and pmon, puts
                             pmon on PATH, drives pman as a subprocess
pmon/                        module github.com/ngicks/pman/pmon
  cmd/pmon/                  Entry point: pflag parsing + signal.NotifyContext only;
                             imports_test.go = the import ban
  pmon/                      Run: config.Load, logger into ctx, monitor.DaemonizeMonitor;
                             PrintVersion for --version (pmon and common versions)
  monitor/                   Monitor: mon.go mon_run.go = init, run loop, state files;
                             serve.go mon_server.go = Cap'n Proto server; attach_server.go
                             = attach socket; daemonize_posix.go = double-fork;
                             exit_command_posix.go; broadcaster.go ringbuffer.go hooks.go;
                             stop_command.go = stop sequence; orphans*.go = run-end sweep;
                             children.go adopted_*.go = reaper of adopted children;
                             terminal_screen.go = screen mirror; hook_filter.go = hooked
                             sequences withheld from viewers;
                             drivers.go registers k8sfile
  internal/libver            pmon's version constant, rewritten by the release tool
doc/man/                     man pages, written as markdown
```

Plans and the issue backlog live in the repository's beads (`bd`) database, shared by every
worktree; there is no plan directory in the tree.

**`mux` design principle** (`muxctl/doc.go`): the multiplexer is a **disposable viewer** —
closing/rebuilding a session must never stop a supervised process. Driver autodetect:
`$TMUX`→tmux, `$ZELLIJ`→zellij (errors: not implemented), else tmux.

## CLI surface

Top-level: `attach capture-screen config create events healthcheck inspect logs ls migrate mux restart
rm run send-keys signal start status stop tui version wait compose` (+ hidden `__cleanup` and
`tui __child`). `healthcheck` has the `run` subcommand.
`__cleanup --id ID` is pmon's exit command: it folds the command's state files and performs
auto-remove. The monitor is no subcommand: it is the `pmon` binary (flags `--data-dir`,
`--runtime-dir`, `--transient-store`, `--config`, `--id`, `--name`, `--exit-command`, `--exit-command-arg`
(repeatable), `--log`, `--log-level`, `--version`).
Root carries the persistent flags `--config`, `--data-dir`, `--runtime-dir`, `--transient-store`.
`config` prints the resolved configuration (indented JSON, or `--format` template).
`status` has `get` / `set` / `delete` subcommands.
`compose` subcommands mirror the verbs plus `up down config ps scale mux resource`; `resource`
has `get` / `set` / `unset` subcommands. `stop`, `restart`, and `compose stop` / `down` /
`restart` take `-t, --timeout DURATION` (integer seconds or a Go duration, positive; unset =
each command's stored stop timeout, else 10 s); `create` / `run` store one with
`--stop-timeout`, read lifecycle hooks with `--lifecycle-hooks FILE`, and take the `--health-*`
flags. The compose group
carries a persistent `--parallel N` (default 4, `-1`
unlimited, per invocation) that only `stop` / `down` / `restart` read. Most listing/inspect
commands support `--format` Go templates: the generic helpers live in `internal/templateutil`
(`FuncMap`), and `cli/template.go` copies that map and adds its own entries on top.

## Conventions / codex

**Layering (enforced by `go-design-preference`):**

- `./cmd` parses flags/args and calls a service — **no business logic, no presentation**.
- Presentation (tables, color, progress, tty detection, prompts) lives in `pman/cli`.
- Services are programmatic-caller-first; the CLI is a wrapper. Services never import `./cmd`.
- `main`/`Run` return errors; never `os.Exit` from business code (only `main.go` exits).

**Go idioms used throughout:**

- Context first param; never stored in a struct. Cancellable work takes `ctx`.
- Errors are values: wrap with `fmt.Errorf("...: %w", err)`; `errors.Join` for cleanup; no panic
  for normal failures.
- Concurrency: prefer `golang.org/x/sync/errgroup` / `semaphore` / `singleflight` over hand-wired
  `sync.WaitGroup`+`chan struct{}`. (`Monitor.wg` in `pmon/monitor` is a deliberate exception: it
  joins the accept loops and the per-connection goroutines, and `stopServing` waits on it only
  _after_ it has closed the listeners and the connections that end them.)
- Small interfaces defined at the consumer (`compose.pmanSvc`, `cli.AttachSession`,
  `tui.Backend`), not at the implementer.
- Generics for fan-out (`broadcaster[T]`); non-blocking send drops slow consumers.
- DI over package globals; config flows in. `common/config` owns the canonical model:
  `Config` (aliased as `pman.PmanConfig`) is the materialized value type. `ConfigPartial` is
  its partial variant (every field an `und.Und`: undefined = absent), generated by kama's partial
  generator from the `//kama:partial*` directives on `Config` (`common/kama.yaml`, run by
  `just kama -C common run`; checked-in `*.kama_partial.go`, never hand-edited).
  Every layer is a `ConfigPartial` and `ConfigPartial.Merge` is the one merge primitive.
  `config.Load(config.LoadOption{Path, Flags})` merges
  **defaults < config file < environment < flags** and validates once. The `./cmd` wiring
  defines `--data-dir` / `--runtime-dir` / `--transient-store` with the generated `RegisterFlags` and passes
  `FromFlagSet(cmd.Flags())`, which takes only the flags the user set, so an unset flag never
  clobbers a lower layer. `default_hooks` merges key by key (`//kama:partial:merge append`).
  The generator has no field-level exclude, so `DefaultEnvironment`, `ConfigPath` and `Reexec`
  ride in `ConfigPartial` as `json:"-"` fields that no layer defines.
  - Config file: JSON with **snake_case** keys — `data_dir`, `runtime_dir`, `transient_store`, `default_working_dir`,
    `default_scrollback_bytes`, `default_log_driver`, `event_watcher_kind`, `default_hooks`,
    `default_frame`, `pmon_path`, `healthcheck_scheduler` (`systemd` default, `none`).
    Resolution: `--config` → `$PMAN_CONF` →
    `<user config dir>/pman/config.json`. Decoded with `encoding/json` (v1); a top-level
    `null` counts as absent.
  - Env layer (caarlos0/env, `PMAN_` prefix, env tags on `Config` copied onto the partial, a
    `FuncMap` entry each for `und.Und[string]` and `und.Und[bool]`): only `PMAN_DATA_DIR` /
    `PMAN_RUNTIME_DIR` / `PMAN_TRANSIENT_STORE` / `PMAN_PMON_PATH`; an empty variable is absent; every other field is file-only.
    `pmon_path` has no flag; `Validate` does not stat it, because every verb loads the config
    and only a start needs the binary.
  - `PMAN_COMPOSE_PARALLEL_LIMIT` is no config field. The compose CLI wiring
    (`cmd/pman/commands/zz_compose_parallel_flag.go`) reads it with `os.LookupEnv` when
    `--parallel` is unset and hands the value to `compose.WithParallelLimit`.
  - `Config.ConfigPath` carries the `--config` value as provenance so a process that starts a
    pman process (the pmon monitor, the TUI popup child) can forward `--config` — a
    child inherits the environment but not the flags.

**Logging (project-specific — see `go-pman-review-checklist`):**

- In service/library code, **never** `slog.Default()`. Derive from ctx:
  `contextkey.ValueSlogLoggerDefault(ctx)` (from `github.com/ngicks/go-common/contextkey`).
- A function that logs takes `ctx` first; goroutines log via the captured `ctx`.
- Reuse `contextkey` helpers (`WithSlogLogger`, `AppendSlogAttrs`, …); don't hand-roll a context key.
- Prefer `WarnContext`/`InfoContext`. `root.go` injects the logger into the command context.

**Cross-platform build tags:**

- `//go:build !plan9 && !windows && !wasm` → `*_posix.go` (setsid/setpgid/pty, flock).
- `//go:build linux` / `!linux` → inotify vs poll event watcher
  (`common/config/config_{linux,other}.go`).
- `unix` / `windows` / `plan9` variants for file identity (`common/eventlog/file_ident_*.go`).

**YAML / compose decoding:** uses `go.yaml.in/yaml/v4`. Capture unknown keys with an inline
catch-all (`Unknown map[string]any` `yaml:",inline"`) on raw structs; emit **one warning per stray
key** (sorted order) during `Normalize` — never silently drop, never hard-fail. Removed keys
(e.g. `auto_remove`) are warned, not special-cased into errors.

**Compose operation naming:** aggregate result `<Op>Result`, per-target `<Verb>Outcome`, options
`<Op>Option` — no redundant domain prefix (`WaitResult`, not `ComposeWaitResult`). Declaration
order per op file: `<Op>Option` → `<Op>Result` → `<Verb>Outcome` → methods.

## Build / test / lint / codegen

- Tasks: the root `justfile` loops over `common pmanlib pmancli pmon libghostty-vt-go`. Run `just work` once per
  checkout; then `just build` (every module + `bin/pman` + `bin/pmon`), `just test`, `just e2e`, `just fmt`,
  `just lint`, `just vet`, `just check`, `just generate`, `just tidy`.
- `go` commands run inside a module directory, never at the root (there is no root `go.mod`).
- Build the binaries: `cd pmancli && go build -o ../bin/pman ./cmd/pman` and
  `cd pmon && go build -o ../bin/pmon ./cmd/pmon`.
- pmancli requires pmanlib by pseudo-version. A change to pmanlib builds through
  `go.work` at once; publishing it means pushing the pmanlib commit and bumping the
  requirement. pmanlib, pmancli and pmon require `common`, and pmancli and pmon require
  `libghostty-vt-go`, by pseudo-version the same way. A change that crosses modules takes one
  push per layer: `common` and `libghostty-vt-go`, then `pmanlib` and `pmon`, then `pmancli`.
- Workspace mode still reads the `go.mod` of a required version. Until a required commit is
  pushed, `go.work` needs `replace <module> <version> => ./<dir>` with that exact version.
- Unit tests live beside code (`_test.go`, often external `_test` package). Run `go test ./...`
  in each module.
- E2E (`pmancli/e2e/pman`): `TestMain` builds both binaries into a temp dir, prepends the
  pmon dir to the test process's PATH, and drives pman as a subprocess. Add e2e coverage whenever existing tests don't cover a new case.
- Service tests in pmanlib that need a live monitor use `pman/pmonctl/pmontest`: it builds
  pmon from the sibling `pmon` module and runs it in the foreground as its daemon stage
  (`TestMain` calls `pmontest.Main`).
- Import ban: `pmon/cmd/pmon/imports_test.go` fails when `go list -deps ./cmd/pmon` lists a
  package under one of its `bannedImportPrefixes`: the old transport, SQLite, cobra,
  `pmanlib` and `pmancli`.
- Run tests with `GOTMPDIR=/tmp TMPDIR=/tmp`: a long temp dir pushes the Unix socket paths past
  their length limit.
- Lint/format: **golangci-lint** (`.golangci.yaml`) — staticcheck (all but ST1003), govet
  (gopls-mirrored analyses), modernize, gocritic, `lll` line-length **100**, `goimports`+`golines`.
  One root `.golangci.yaml` serves every module; run `golangci-lint` inside each module. The hk
  pre-commit hook (`hk.pkl` + `.hk/*.pkl`) formats, lints and vets the modules holding staged
  files; nothing runs the linters after each edit, so run them by hand.
- libghostty-vt regen: `just generate-libghostty-vt` runs
  `libghostty-vt-go/internal/cmd/genvtwasm`, a thin main over `internal/genvtwasm`. It builds the
  pinned release with zig from the pinned nixpkgs and translates it with wasm2go into
  `libghostty-vt-go/internal/vtwasm`. The build needs about 300 MB in `$TMPDIR` or `-work-dir`. `just generate` does not run it.
- Wire regen: `go generate ./wire` in `common` runs the capnp schema compiler through
  `nix shell nixpkgs#capnproto` (so it needs `nix`) with `capnpc-go`, the tool pinned in
  `common/go.mod`.
- Config partial regen: `just kama -C common run` (part of `just generate`) runs `kama run`
  with `common/kama.yaml`.
- kama pin: the `kama` variable of the `justfile` is the only place naming the kamacli version.
  The `kama` recipe runs it (`just kama <args>`); `ver` and `generate` call that recipe. No
  `go:generate` directive and no comment repeats the version.
- sqlc regen: `go generate ./pman/store` in `pmanlib` (or `go tool sqlc generate` from that
  dir) — `schema/schema.sql` is sqlc's parser input, kept in sync with `migration/` by `TestSchemaSQLMatchesMigrationChain`; don't hand-edit `gen/query/`.
- Release: `just ver bump [flags] [<module>...]`, a thin wrapper over
  `kama ver bump` at the pinned version, from the repository root; the
  tag is `<module>/<version>`. There is no in-repo release command. The bump orders the modules
  itself: common and libghostty-vt-go, then pmanlib and pmon, then pmancli, each pinned to the
  releases before it, with one push per module. Ship pman and pmon built from the same
  common release, or starts warn.
- APM primitives: `apm.yml` / `apm.lock.yaml`; `AGENTS.md` and `.claude/rules/*.local.md` are
  generated (`apm compile`) from `.apm/instructions/*.instructions.md` — edit the sources, then
  recompile; don't hand-edit the outputs.

## Skills to invoke when editing

- **`go-edit-cobra`** — any create/edit under `pmancli/cmd/**` (Cobra structure, naming, helpers).
- **`go-pman-review-checklist`** + `go-review-checklist` + `go-check-outdated-patterns` — after
  editing Go in this repo.
- Use **context7** for third-party library specifics (bubbletea, cobra, compose-go, go-capnp, modernc/sqlite).

## Gotchas

- Backward compatibility is **not** a concern — the app was never deployed (`BackfillDefaults` exists
  only for older local DBs).
- `pman start` needs a built `pmon` on PATH or named by `pmon_path` /
  `PMAN_PMON_PATH`; a `go run` of pman alone cannot start commands. The pane builders of
  `cli.ReexecArgv` still re-exec `os.Executable()`, so tests/dev must run the built pman.
- Go forbids importing another module's `internal/` packages. A package more than one module
  needs lives in an exported `common` path (`pkg/flock`, `pkg/loggerfactory`, `pidlock`,
  `pmoncmd`).
- go-capnp v3 is an alpha release (`v3.1.0-alpha.2`). A `-> stream` method buffers without
  limit unless the sink has a flow limiter, and `flowcontrol.NewFixedLimiter` panics on one
  message larger than its limit.
- A work directory that is hashed, stored as a label or compared goes through `realpath.Resolve`
  (`pmanlib/pkg/realpath`) first. `os.Getwd` reports `$PWD`, so a shell that entered a directory
  through a symlink and a tmux popup opened there see different paths.
- Config drift in compose is detected via a `LabelConfigHash` label, not by re-reading the file —
  changing a command's config triggers `ActionRecreate`.
