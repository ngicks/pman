---
description: "Distilled project overview: architecture, package map, conventions, and tooling for cmdman"
applyTo: "*"
---

# cmdman — Project Overview

> Companion to `base.local.instructions.md`. That file has the short pitch and the
> tooling rules; this file is the distilled architecture + code map. Where the two
> disagree, trust this one — `base` keeps only a coarse structure tree.

## What it is

A **daemonless** shell-command supervisor in Go. Self-description from `root.go`:
_"podman without pods, the tmux without terminals."_ It starts blocking commands in the
background, persists their config/state, and lets you control them over CLI and a TUI.

- Three Go modules, no root `go.mod`, Go `1.27.0`:
  - `cmdmanlib/` = `github.com/ngicks/cmdman/cmdmanlib`, the library: the Service, compose, mux,
    monitor, store, the IPC contract and the generic `pkg/` packages. It imports no cobra,
    bubbletea or lipgloss.
  - `cmdmancli/` = `github.com/ngicks/cmdman/cmdmancli`, the binary: cobra wiring, CLI
    presentation, the TUI and the e2e suite. Its `go.mod` requires `cmdmanlib` by
    pseudo-version, with no `replace`.
  - `pmon/` = `github.com/ngicks/cmdman/pmon`, the `pmon` monitor binary: pflag parsing
    in `cmd/pmon`, the rest in package `pmon/pmon`. It imports no cobra and nothing of
    `cmdmancli`. Its `go.mod` requires `cmdmanlib` at the same pseudo-version as `cmdmancli`.
  - The uncommitted `go.work` (created by `just work`) joins every module for local work.
- Two binaries: `cmdmancli/cmd/cmdman` → `bin/cmdman` and `pmon/cmd/pmon` →
  `bin/pmon` (`/bin` is gitignored).
- Version constants: `cmdmancli/internal/libver/libver.go`, `pmon/internal/libver/libver.go` and
  `cmdmanlib/internal/libver/libver.go` (currently `v0.1.3-devel`). `cmdman.Version()` in `cmdmanlib/cmdman` exposes the library's to
  other modules. `kama bump-libver` of the external kamacli module is the release tool: it finds a
  constant by its `//kama:textmod libver, format="ver"` directive, rewrites it, commits, tags
  `<module>/<version>`, then bumps to the next `-devel`. `just release <module> [flags]` runs it
  (e.g. `just release cmdmancli --release`; add `--dry-run` to preview).
- The bubbletea TUI in `cmdmancli/cmdman/tui` is functional end-to-end.

Paths below are relative to the module that holds them: `cmdman/monitor` means
`cmdmanlib/cmdman/monitor`, and `cmdman/cli` means `cmdmancli/cmdman/cli`.

## Runtime architecture — the mental model

There is **no central daemon**. Every supervised command gets its **own monitor process**.
Two process roles per command:

1. **Service / CLI** (short-lived): the `cmdman <verb>` invocation you type. Stateless across
   calls — everything it needs is on disk (SQLite + per-command dirs). Code: `cmdman`,
   the `Service` type in `cmdman/cmdman.go`.
2. **Monitor** (long-lived, detached): supervises one child command. Code: `Monitor` in the
   `cmdman/monitor` package (`mon*.go`).

**Spawn path** (`Service.Start` → `monitor/pmon.go`, `monitor/mon_spawn_posix.go`):

- The monitor is the separate `pmon` binary (`pmon` module). `Service.Start` first
  resolves it with `monitor.ResolvePmonPath`: `Config.PmonPath` (file key `pmon_path`, env
  `CMDMAN_PMON_PATH`) wins, else `exec.LookPath("pmon")`; the result is absolute. A miss
  fails the start with `monitor.ErrPmonNotFound`, before any lifecycle hook runs and before any
  state write, so the record keeps its state. There is no fallback to the cmdman binary.
- `SpawnMonitor` runs `monitor.PmonArgv`: `<pmon> --data-dir D --runtime-dir R [--config C]
  --id ID`, so the child resolves the same store and the same file-only settings. cmdmanlib
  owns this command line in one place. `SpawnMonitor` then **waits** for that process.
- That first process is only the intermediate of a **double-fork**: `DaemonizeMonitor` does
  `setsid`, re-execs its own `os.Executable()` (never a fresh PATH lookup) as the real daemon
  with stdio → `/dev/null` and the `__CMDMAN_INTERNAL_MONITOR_DAEMON` marker set, releases it
  (reparented to init), and exits; reaping the intermediate avoids a zombie and surfaces
  daemonization errors.
- The CLI then polls the SQLite store (`WaitForState`, every 50 ms) for the state to flip
  `starting` → `running`.
- Version check (`cmdman/cmdman_version_check.go`): after a start reaches `running`, the
  Service calls the monitor's `Version` RPC. A monitor whose cmdmanlib is older than the
  caller's (`golang.org/x/mod/semver`), or one answering `Unimplemented`, becomes a
  `cmdman.VersionSkew` handed to the `cmdman.WithVersionSkewHandler` service option and logged
  at warn. Any other RPC error (the monitor is already gone) is a debug log. The check never
  fails a start. The CLI wiring (`startingService` in `./cmd`) installs `cli.VersionSkewNotes`
  for `start` / `run` / `restart` and compose `up` / `start` / `restart` / `scale`, which print
  one stderr line per distinct skew after the verb ends. The TUI installs no handler.
- The multiplexer panes still re-exec `cmdman`: `mux.PaneArgvOpts{Config}` calls the
  `config.ReexecArgv` `Attach` / `Logs` builders, and frame components call `Widget`.
  `cli.ReexecArgv` fills them where `./cmd` loads the config. A missing builder fails with
  `config.ErrNoReexecArgv`.

**Monitor lifecycle** (`monitor/mon_run.go`, `monitor/mon.go`):

- `RunMonitor` opens the store, takes an exclusive `flock` on a PID file (dedupe guard),
  writes its PID + socket path into the state JSON, listens on a Unix socket, serves gRPC.
- `runLoop` re-reads config from disk each iteration (live edits apply on restart) and honors
  `RestartPolicy` (`no` / `on-failure[:N]` / `always`).
- `runOnce` wires the child: PTY (`creack/pty`) when `Tty`, else pipes; sets `Setsid` (its own
  session on both paths) and a `cmd.Cancel` hook that signals the whole **process group**. Hooks
  keep `Setpgid` and stay in the monitor's session. Output fans out to: ring buffer
  (scrollback) + log-driver file + a broadcaster (live streams).
- Stop (`Monitor.StopProcess`; from `cmdman stop` / `restart` / `rm --force`, the stop phase of
  compose stop / down / restart / recreate, and the TUI). The grace is `-t` when given, else
  `CommandConfig.StopTimeout` (`create --stop-timeout`, compose `stop_grace_period`), else 10 s
  (`stopTimeout` in `cmdman/cmdman_stop.go`). A command without a stop command gets the stop
  signal at once and SIGKILL one grace later. A command with `CommandConfig.StopCommand` (compose
  `stop:`) stops in two stages (`stopSequence` in `monitor/stop_command.go`): the monitor runs
  the stop command in the command's dir with the hook env plus `CMDMAN_MAIN_PID`, output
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
  `cmdman stop` stderr line; compose `stopped` progress records carry `forceKilled` (stop, down,
  recreate; restart and scale-down emit no `stopped` record); the TUI marks the row.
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
    than joined, so `cmd.Wait` returns at reap time on both paths. Three anomalies
    (`reader_detached`, `survivors_unreaped`, `force_killed`) surface as event attrs and
    `CommandState.Warnings`.
- Shutdown: SIGTERM → ctx cancel → signal child's process group → `grpcServer.GracefulStop()`
  → `wg.Wait()`.

**Stale cleanup** (`monitor/mon_clean.go`): `Service.List` flips DB entries whose monitor PID is
dead (`kill -0`) to `failed`. It re-reads the state after the probe, so a monitor that recorded
its run's end just before exiting is not marked dead. A monitor whose record is gone when it takes
its PID lock exits without running the command.

**TUI compose down job** (`cli/compose_down_job.go`, `cli/compose_down_follow.go`): `D` then `y`
in a widget launches a supervised command `<workdir-hash>-<project>.down` running
`cmdman compose down --progress json --close-windows` with the widget's environment, so the down
survives the widget. It carries `compose.LabelJob*` labels, never the project labels, and the TUI
hides it from command lists. Launches serialize on a flock at
`<runtime-dir>/compose-jobs/<name>.lock`: a running job, or one that ended after the request, is
reused; any other record is replaced only while the launcher holds its PID lock
(`monitor.HoldPIDLock`). Widgets follow the job's JSON log and exit event for the summary. A
`created` record whose job lock and PID lock are both free never ran: find reports it finished
and the follow ends with "compose down job did not start"; a failed start removes the record.

**Two kinds of hooks.** Keep them apart in code and docs.

- Output hooks (`model.HookSet`, `CommandConfig.Hooks`, config `default_hooks`, frame `hooks:`):
  the monitor reacts to bell / title / notification sequences in the output and runs an argv
  fire-and-forget with `CMDMAN_HOOK_EVENT/TITLE/BODY` (`monitor/hooks.go`).
- Lifecycle hooks (`model.LifecycleHook`, `CommandConfig.LifecycleHooks` + `LifecycleContext`,
  `cmdman create/run --lifecycle-hooks FILE`, compose `hooks:`): the `cmdman/lifecycle` package
  runs them around `Service.Create/Start/Stop/Remove/Restart` (`cmdman/cmdman_lifecycle.go` wires
  a `lifecycle.Backend` of the hook-free verbs, so hook commands fire no hooks of their own).
  Each event runs as an exec command `<owner>.hook.<hook>.<event>` (k8s-file, removed on
  success, kept on failure); a resource value lives in a never-started holder `<owner>.res.<key>`
  with acquire/release pairing; `rm` also runs the stored stop releases unless
  `LifecycleOption.KeepStopReleases`. Intermediates carry `cmdman.lifecycle.*` labels plus the
  owner's `LifecycleContext.Labels`; env `CMDMAN_LIFECYCLE_HOOK_NAME/EVENT`,
  `CMDMAN_RESOURCE_KEY/VALUE`, plus `LifecycleContext.EnvAliases`. Progress reaches callers
  through `LifecycleOption.Observer` (`cli.LifecycleHookPrinter` for plain verbs, compose maps
  it to progress events); a failed hook is a `*lifecycle.HookError`. Monitor restarts under
  `RestartPolicy` and `--rm` self-removal run no lifecycle hooks, so `ValidateCreate` rejects
  auto-remove with a resource or a `stop_*`/`remove_*` event. `Create` with `Replace` removes
  a hooked old command through the hooked remove path first (`removeReplaced`).
- Compose translates `hooks:` into `CreateRequest.LifecycleHooks` (part of the config hash), sets
  `LifecycleContext` (project/workdir/command/scale-index labels; `CMDMAN_COMPOSE_HOOK_*` and
  `CMDMAN_COMPOSE_RESOURCE_*` as env aliases) and orchestrates verbs: teardown permits, kept
  replicas, the down release retry and stranded releases stay in compose.

`run` = `create` + `start` (+ optional `--attach`). The hidden `cmdman tui __child` subcommand is
the TUI's popup child: the parent opens a multiplexer popup running it and the two talk over an
IPC socket. Cancellable stdio for `attach` / `logs` / `events` comes from the external
`github.com/ngicks/go-common/iopipe`.

## IPC — gRPC over a per-command Unix socket

- Proto: `cmdmanlib/api/schema/proto/cmdman/v1/cmdman.proto` (proto package `cmdman.v1`) →
  generated into `cmdmanlib/api/gen/proto/go/...` via **`buf generate`** (config in
  `cmdmanlib/api/buf.gen.yaml`).
- Socket: `<runtime-dir>/cmd/<id>/monitor.sock`; path is stored in `model.CommandState.SocketPath`
  so any CLI process discovers it without a registry. Transport uses `insecure` creds (local socket).
- Service `CommandMonitorService`:
  - `Attach` — bidi stream: scrollback replay + live stdout; receives stdin bytes / resize events.
  - `Subscribe` — server stream of structured `LogLine` records (used by `logs`).
  - `WriteStdin` / `Signal` / `Stop` (suppresses restart) / `Status`.
  - `Version` — the cmdmanlib version linked into the monitor and the monitor binary's own
    version (`monitor.WithBinaryVersion`); the Service's post-start version check reads it.

## Persistence — SQLite

- Driver: `modernc.org/sqlite` (pure-Go, **CGO-free**). WAL mode, busy-timeout, `foreign_keys=ON`.
- Schema (`store/schema.go`): `DBConfig`, `CommandConfig`(id, name, createdAt, JSON),
  `CommandState`(state, exitCode, JSON), `CommandExitCode`(append-only history).
- Domain blobs are `model.CommandConfig` / `model.CommandState` marshaled to the `JSON` columns.
- Migrations: embedded `NNNN_description.sql` files in `store/migration`, replayed as the whole
  chain for a fresh DB; the schema version is derived from the highest file
  (`migration.MaxVersion()`), so a schema change means adding a file. The user runs
  `cmdman migrate` when the on-disk schema is outdated.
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
cmdmanlib/                   module github.com/ngicks/cmdman/cmdmanlib
  api/                       gRPC/proto IPC contract (schema/ + buf-generated gen/)
  cmdman/                    Core "usecase" package — the Service
    cmdman_*.go              one file per Service verb (start/stop/restart/...)
    config.go                CmdmanConfig = config.Config type alias
    version.go               Version(): the library's version for other modules
    attach_session.go
    compose/                 docker-compose-like: spec, DAG (graph.go), plan, reconcile engine
    lifecycle/               per-command lifecycle hook engine: Runner over a hook-free
                             Backend, exec commands, resource holders, hook-file parsing
    config/                  canonical config: Config, generated ConfigPartial, Load, paths,
                             XDG, env; reexec.go = ReexecArgv, the pane re-exec argv builders
    eventlog/                append-only JSONL event log; inotify(linux)/poll watcher
    frame/                   frame defs: dock components (switcher, command) around
                             the screen edges; ordered carve of the remaining rectangle
    logdriver/               structured log Writer/Reader; k8sfile/ = podman k8s-file format
    model/                   domain types: CommandConfig, CommandState, EventType, RestartPolicy,
                             HookSet (output hooks), LifecycleHook (lifecycle hooks)
    monitor/                 Monitor: mon*.go = spawn/double-fork, run loop, gRPC server,
                             cleanup; pmon.go = pmon lookup + argv; broadcaster.go
                             ringbuffer.go hooks.go; stop_command.go = stop sequence;
                             *_posix.go = detach / pgid
    mux/                     cmdman's YAML layer: resolves command names → muxctl spec → Run
    store/                   SQLite config/state/exit-history store + migration/ chain
  internal/libver            the library's version constant, rewritten by the release tool
  pkg/flock/                 advisory file locks (posix flock; no-op error elsewhere)
  pkg/muxctl/                driver-agnostic terminal-multiplexer spec + Session/Pane interface
    tmux/                    concrete tmux driver (only driver implemented)
  pkg/hrstr/                 human-readable string/signal parsing
  pkg/loggerfactory/         slog logger construction from env/flags (pflag; cmdman and
                             pmon share it)
  pkg/stdcopy/               demux cmdman's framed log stream into io.Writer (docker-style)
  third_party/               patched charmbracelet/x ansi + vt copies (see its README.md);
                             outside internal/ because the TUI imports them too
cmdmancli/                   module github.com/ngicks/cmdman/cmdmancli
  cmd/cmdman/                Entry point. Thin cobra wiring ONLY (see conventions).
    main.go                  cmdsignals.NotifyContext + commands.Execute
    commands/                one file per subcommand; root.go composes them
  cmdman/cli/                CLI PRESENTATION layer (tables, progress, attach, templates, tui
                             launch, version); reexec.go = ReexecArgv, the pane builders
                             cmdmanlib re-execs; version_skew.go = VersionSkewNotes
  cmdman/tui/                bubbletea Model/Update/View dashboard (functional)
  internal/
    cmdsignals               ExitSignals + thin wrapper over go-common/atomicsignal
    gitinfo                  Git identity (repo URI, branch) of a working directory
    libver                   the binary's version constant, rewritten by the release tool
    templateutil             shared text/template helpers: FuncMap/FuncDocs/FuncHelp
    versioninfo              build version info: versions, VCS, Go version, build settings
  e2e/cmdman/                black-box tests: TestMain builds cmdman and pmon, puts
                             pmon on PATH, drives cmdman as a subprocess
pmon/                        module github.com/ngicks/cmdman/pmon
  cmd/pmon/           Entry point: pflag parsing + signal.NotifyContext only
  pmon/                      Run: config.Load, logger into ctx, monitor.DaemonizeMonitor;
                             PrintVersion for --version
  internal/libver            pmon's version constant, rewritten by the release tool
doc/man/                     man pages, written as markdown
```

Plans and the issue backlog live in the repository's beads (`bd`) database, shared by every
worktree; there is no plan directory in the tree.

**`mux` design principle** (`muxctl/doc.go`): the multiplexer is a **disposable viewer** —
closing/rebuilding a session must never stop a supervised process. Driver autodetect:
`$TMUX`→tmux, `$ZELLIJ`→zellij (errors: not implemented), else tmux.

## CLI surface

Top-level: `attach capture-screen config create events inspect logs ls migrate mux restart rm run send-keys
signal start status stop tui version wait compose` (+ hidden `tui __child`). The monitor is no
subcommand: it is the `pmon` binary (flags `--data-dir`, `--runtime-dir`, `--config`,
`--id`, `--log`, `--log-level`, `--version`).
Root carries the persistent flags `--config`, `--data-dir`, `--runtime-dir`.
`config` prints the resolved configuration (indented JSON, or `--format` template).
`status` has `get` / `set` / `delete` subcommands.
`compose` subcommands mirror the verbs plus `up down config ps scale mux resource`; `resource`
has `get` / `set` / `unset` subcommands. `stop`, `restart`, and `compose stop` / `down` /
`restart` take `-t, --timeout DURATION` (integer seconds or a Go duration, positive; unset =
each command's stored stop timeout, else 10 s); `create` / `run` store one with
`--stop-timeout` and read lifecycle hooks with `--lifecycle-hooks FILE`. The compose group
carries a persistent `--parallel N` (default 4, `-1`
unlimited, per invocation) that only `stop` / `down` / `restart` read. Most listing/inspect
commands support `--format` Go templates: the generic helpers live in `internal/templateutil`
(`FuncMap`), and `cli/template.go` copies that map and adds its own entries on top.

## Conventions / codex

**Layering (enforced by `go-design-preference`):**

- `./cmd` parses flags/args and calls a service — **no business logic, no presentation**.
- Presentation (tables, color, progress, tty detection, prompts) lives in `cmdman/cli`.
- Services are programmatic-caller-first; the CLI is a wrapper. Services never import `./cmd`.
- `main`/`Run` return errors; never `os.Exit` from business code (only `main.go` exits).

**Go idioms used throughout:**

- Context first param; never stored in a struct. Cancellable work takes `ctx`.
- Errors are values: wrap with `fmt.Errorf("...: %w", err)`; `errors.Join` for cleanup; no panic
  for normal failures.
- Concurrency: prefer `golang.org/x/sync/errgroup` / `semaphore` / `singleflight` over hand-wired
  `sync.WaitGroup`+`chan struct{}`. (`Monitor.wg` is a deliberate exception: per-RPC goroutines are
  joined by the supervisor _after_ `GracefulStop`, to avoid a stream-handler deadlock.)
- Small interfaces defined at the consumer (`compose.cmdmanSvc`, `cli.AttachSession`,
  `tui.Backend`), not at the implementer.
- Generics for fan-out (`broadcaster[T]`); non-blocking send drops slow consumers.
- DI over package globals; config flows in. `cmdman/config` owns the canonical model:
  `Config` (aliased as `cmdman.CmdmanConfig`) is the materialized value type. `ConfigPartial` is
  its partial variant (every field an `und.Und`: undefined = absent), generated by kama's partial
  generator from the `//kama:partial*` directives on `Config` (`cmdmanlib/kama.yaml`, the
  `go:generate` line in `cmdman/config/doc.go`; checked-in `*.kama_partial.go`, never hand-edited).
  Every layer is a `ConfigPartial` and `ConfigPartial.Merge` is the one merge primitive.
  `config.Load(config.LoadOption{Path, Flags})` merges
  **defaults < config file < environment < flags** and validates once. The `./cmd` wiring
  defines `--data-dir` / `--runtime-dir` with the generated `RegisterFlags` and passes
  `FromFlagSet(cmd.Flags())`, which takes only the flags the user set, so an unset flag never
  clobbers a lower layer. `default_hooks` merges key by key (`//kama:partial:merge append`).
  The generator has no field-level exclude, so `DefaultEnvironment`, `ConfigPath` and `Reexec`
  ride in `ConfigPartial` as `json:"-"` fields that no layer defines.
  - Config file: JSON with **snake_case** keys — `data_dir`, `runtime_dir`, `default_working_dir`,
    `default_scrollback_bytes`, `default_log_driver`, `event_watcher_kind`, `default_hooks`,
    `default_frame`, `pmon_path`. Resolution: `--config` → `$CMDMAN_CONF` →
    `<user config dir>/cmdman/config.json`. Decoded with `encoding/json` (v1); a top-level
    `null` counts as absent.
  - Env layer (caarlos0/env, `CMDMAN_` prefix, env tags on `Config` copied onto the partial, a
    `FuncMap` entry for `und.Und[string]`): only `CMDMAN_DATA_DIR` / `CMDMAN_RUNTIME_DIR` /
    `CMDMAN_PMON_PATH`; an empty variable is absent; every other field is file-only.
    `pmon_path` has no flag; `Validate` does not stat it, because every verb loads the config
    and only a start needs the binary.
  - `CMDMAN_COMPOSE_PARALLEL_LIMIT` is no config field. The compose CLI wiring
    (`cmd/cmdman/commands/zz_compose_parallel_flag.go`) reads it with `os.LookupEnv` when
    `--parallel` is unset and hands the value to `compose.WithParallelLimit`.
  - `Config.ConfigPath` carries the `--config` value as provenance so a process that starts a
    cmdman process (the pmon monitor, the TUI popup child) can forward `--config` — a
    child inherits the environment but not the flags.

**Logging (project-specific — see `go-cmdman-review-checklist`):**

- In service/library code, **never** `slog.Default()`. Derive from ctx:
  `contextkey.ValueSlogLoggerDefault(ctx)` (from `github.com/ngicks/go-common/contextkey`).
- A function that logs takes `ctx` first; goroutines log via the captured `ctx`.
- Reuse `contextkey` helpers (`WithSlogLogger`, `AppendSlogAttrs`, …); don't hand-roll a context key.
- Prefer `WarnContext`/`InfoContext`. `root.go` injects the logger into the command context.

**Cross-platform build tags:**

- `//go:build !plan9 && !windows && !wasm` → `*_posix.go` (setsid/setpgid/pty, flock).
- `//go:build linux` / `!linux` → inotify vs poll event watcher
  (`cmdman/config/config_{linux,other}.go`).
- `unix` / `windows` / `plan9` variants for file identity (`eventlog/file_ident_*.go`).

**YAML / compose decoding:** uses `go.yaml.in/yaml/v4`. Capture unknown keys with an inline
catch-all (`Unknown map[string]any` `yaml:",inline"`) on raw structs; emit **one warning per stray
key** (sorted order) during `Normalize` — never silently drop, never hard-fail. Removed keys
(e.g. `auto_remove`) are warned, not special-cased into errors.

**Compose operation naming:** aggregate result `<Op>Result`, per-target `<Verb>Outcome`, options
`<Op>Option` — no redundant domain prefix (`WaitResult`, not `ComposeWaitResult`). Declaration
order per op file: `<Op>Option` → `<Op>Result` → `<Verb>Outcome` → methods.

## Build / test / lint / codegen

- Tasks: the root `justfile` loops over `cmdmanlib cmdmancli pmon`. Run `just work` once per
  checkout; then `just build` (every module + `bin/cmdman` + `bin/pmon`), `just test`, `just e2e`, `just fmt`,
  `just lint`, `just vet`, `just check`, `just generate`, `just tidy`.
- `go` commands run inside a module directory, never at the root (there is no root `go.mod`).
- Build the binaries: `cd cmdmancli && go build -o ../bin/cmdman ./cmd/cmdman` and
  `cd pmon && go build -o ../bin/pmon ./cmd/pmon`.
- cmdmancli and pmon require cmdmanlib by pseudo-version. A change to cmdmanlib builds through
  `go.work` at once; publishing it means pushing the cmdmanlib commit and bumping both
  requirements.
- Unit tests live beside code (`_test.go`, often external `_test` package). Run `go test ./...`
  in each module.
- E2E (`cmdmancli/e2e/cmdman`): `TestMain` builds both binaries into a temp dir, prepends the
  pmon dir to the test process's PATH, and drives cmdman as a subprocess. Add e2e coverage whenever existing tests don't cover a new case.
- Lint/format: **golangci-lint** (`.golangci.yaml`) — staticcheck (all but ST1003), govet
  (gopls-mirrored analyses), modernize, gocritic, `lll` line-length **100**, `goimports`+`golines`.
  One root `.golangci.yaml` serves every module; run `golangci-lint` inside each module. The hk
  pre-commit hook (`hk.pkl` + `.hk/*.pkl`) formats, lints and vets the modules holding staged
  files; nothing runs the linters after each edit, so run them by hand.
- Proto regen: `buf generate` from `cmdmanlib/api` (needs `protoc-gen-go`, `protoc-gen-go-grpc`).
- Config partial regen: `go generate ./cmdman/config` in `cmdmanlib` runs `kama run` of kamacli
  at a pinned pseudo-version with `cmdmanlib/kama.yaml`.
- sqlc regen: `go generate ./cmdman/store` in `cmdmanlib` (or `go tool sqlc generate` from that
  dir) — `schema/schema.sql` is sqlc's parser input, kept in sync with `migration/` by `TestSchemaSQLMatchesMigrationChain`; don't hand-edit `gen/query/`.
- Release: `just release <module> [flags]`, a thin wrapper over
  `go run github.com/ngicks/kama/kamacli/cmd/kama@<pseudo-version> bump-libver [flags] <module>`
  from the repository root; the tag is `<module>/<version>`. There is no in-repo release command.
  Release order: cmdmanlib, then bump the requirement in cmdmancli and pmon, then pmon, then
  cmdmancli. Ship cmdman and pmon built from the same cmdmanlib release, or starts warn.
- APM primitives: `apm.yml` / `apm.lock.yaml`; `AGENTS.md` and `.claude/rules/*.local.md` are
  generated (`apm compile`) from `.apm/instructions/*.instructions.md` — edit the sources, then
  recompile; don't hand-edit the outputs.

## Skills to invoke when editing

- **`go-edit-cobra`** — any create/edit under `cmdmancli/cmd/**` (Cobra structure, naming, helpers).
- **`go-cmdman-review-checklist`** + `go-review-checklist` + `go-check-outdated-patterns` — after
  editing Go in this repo.
- Use **context7** for third-party library specifics (bubbletea, cobra, compose-go, grpc, modernc/sqlite).

## Gotchas

- Backward compatibility is **not** a concern — the app was never deployed (`BackfillDefaults` exists
  only for older local DBs).
- `cmdman start` needs a built `pmon` on PATH or named by `pmon_path` /
  `CMDMAN_PMON_PATH`; a `go run` of cmdman alone cannot start commands. The pane builders of
  `cli.ReexecArgv` still re-exec `os.Executable()`, so tests/dev must run the built cmdman.
- Go forbids importing another module's `internal/` packages. A package more than one module
  needs lives in an exported cmdmanlib path (`pkg/flock`, `pkg/loggerfactory`, `third_party/`).
- Config drift in compose is detected via a `LabelConfigHash` label, not by re-reading the file —
  changing a command's config triggers `ActionRecreate`.
