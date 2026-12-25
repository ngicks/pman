# pman(1)

## Name

`pman` - run commands under detached monitors and control them later

## Synopsis

```text
pman [global flags] COMMAND [arguments...]
pman --version
```

## Description

pman stores a command definition, starts a detached monitor for it, and
exposes later lifecycle operations through the CLI. The monitor owns the child
process, captures output, tracks state and exit history, and optionally exposes
a PTY for interactive commands. Closing the terminal that invoked pman does
not stop the managed command.

A command can be addressed by its generated ID or by a unique name supplied at
creation time. Compose-managed commands additionally carry project, work
directory, compose-file, and service-name labels.

## Monitor Binary

The monitor of each command runs as a separate binary, `pmon`. pman
runs the binary that the `pmon_path` config file key or the `PMAN_PMON_PATH`
environment variable names. A relative path resolves against the working
directory of the pman process that starts the command. With neither set,
pman looks up `pmon` on `PATH`. A start that finds no runnable binary
fails before any lifecycle hook runs, and the command keeps its state. A set
path that names no runnable binary is an error even when `PATH` holds one.

`pmon` links the `common` module of pman and nothing else of pman. It
opens no database. It records the command's state in files that pman reads
into its database.

Once a started command runs, pman asks its monitor for the `common` version
the monitor links and for the protocol version it speaks. When that version is
older than the one pman links, when the protocol versions differ, or when the
monitor does not report its version, `start`, `run`, `restart` and the compose
verbs that start commands print a warning to standard error after they finish.
The start still succeeds. A monitor that links a newer `common` causes no
warning. `pmon --version` prints the version of `pmon` and of the `common`
module it links.

When a monitor exits, it starts pman once more as its exit command. That
pman process reads the monitor's state files into the database and removes a
command created with `--rm` whose run exited. When the exit command fails or
cannot run, the next pman verb that reads the command's state does the same
work.

## State Model

The principal states are `created`, `starting`, `running`, `exited`, and
`failed`. `create` stops at `created`; `start` launches its monitor. A normal
process exit becomes `exited`, even when its exit code is non-zero. Failures to
launch or supervise the process become `failed`.

Restart policies are enforced by the detached monitor. Explicit `stop` requests
do not trigger policy-based restart.

A command can carry lifecycle hooks: commands that pman runs before and after
`create`, `start`, `stop`, `restart`, `rm`, and `run`, and the compose verbs
that call them. A restart by the restart policy runs no lifecycle hook. See
[pman-lifecycle-hooks(5)](./pman-lifecycle-hooks.5.md).

When the command's own process exits, the monitor deals with the processes the
command left in its own session before it changes the state. The monitor treats
them differently after a natural exit and after a stop. In both cases it leaves
alone a process that made a session of its own. A program that deliberately
detached to outlive the run, such as a shared terminal-multiplexer server, is
never swept, and a restart does not tear it down. The sweep does not affect
hooks the monitor runs.

On Linux the monitor adopts every descendant of the command whose own parent
exited, including one that made a session of its own. While the monitor runs, it
reaps each adopted process when that process exits. An exited `conmon` of a
container therefore does not stay as a zombie.

After a crash or a normal exit, the monitor runs a full sweep. On Linux the
monitor reaps the leftovers, sends `SIGTERM` to each one by PID, waits
2 seconds, sends `SIGKILL`, reaps again, and rescans until the session is empty.
The sweep gives up after 10 seconds. It signals individual PIDs only and never
signals the process group. Other platforms offer the monitor no subreaper and no
`/proc`. The monitor cannot enumerate the leftovers there. On those platforms
the sweep probes the command's process group, sends it `SIGTERM` once when the
probe finds a member, and sends it `SIGKILL` after the 2 second grace period. A
restart therefore never stacks a run's in-session leftovers on top of the new
run.

A stop comes from `pman stop`, `pman restart`, `pman rm --force`, the
stop phase of a compose verb, or the TUI. The `stop` key of
[pman-compose(5)](./pman-compose.5.md) sets a stop command. When the
command has a stop command, the monitor runs it first, for at most the stop's
timeout. The monitor then sends the configured stop signal to the command's
process group when anything in that group still runs, and sends `SIGKILL` one
timeout later. A command without a stop command gets the stop signal at once.
[pman-stop(1)](./pman-stop.1.md) describes the sequence.

After a stop, the sweep sends no signal of its own on any platform. The stop
already delivered the configured stop signal to whatever was left in the
process group. A leftover of a wrapper shell that exited first is usually the
process that carries out the stop. Podman waiting for its container is one
example. The monitor only reaps the leftovers and waits for them. `SIGKILL`
comes from the stop's timeout alone. The monitor sends it on its own once the
timeout after the stop signal expires. The client sends one too when its own
wait runs out. An interrupted `pman stop` therefore still ends the command.
A signal to the process group cannot reach a survivor that runs in a process
group of its own inside the command's session. After the `SIGKILL` went out,
the monitor sends `SIGKILL` to each such survivor. The monitor reports the
processes still alive 10 seconds after that `SIGKILL` as `survivors_unreaped` on
the `exited` event and as a warning in the command state. On platforms other
than Linux the monitor cannot enumerate the survivors, sends nothing after the
stop's `SIGKILL`, and reports no count. A stop that arrives while a natural-exit
sweep is in progress ends that sweep's own signalling at once.

The stop's timeout is the single setting for how long a stop waits before
`SIGKILL`. The stop's `--timeout` sets it. Without `--timeout`, the stop waits
the stop timeout stored with the command, or 10 seconds when it has none. A
command with a stop command spends up to one timeout on the stop command and up
to one more after the stop signal, so its stop can take up to twice the timeout
before `SIGKILL`. The timeout also covers the survivors of a wrapper that
exited early. A stop adds no other grace period. A wrapper script does not need
`exec` to stop correctly. Using `exec` in a wrapper script remains good hygiene.

A stop that runs out its timeout and ends the command with the `SIGKILL` that
follows records a forced kill. The event log, the command state, the stderr of
`pman stop`, the `stopped` records of the compose progress output, and the TUI
show it. [pman-stop(1)](./pman-stop.1.md) describes the record.

## Reported Status

Separate from the state model above, a command can report about itself: one of
`working`, `waiting`, or `done`, plus an optional free-form detail. That is the
command's own word, not pman's observation of it.

pman puts `PMAN_CMD_ID` into the environment of every command it supervises,
so a supervised command addresses itself by passing no argument at all; from
outside, name the command by ID or name. Creating a command with
`--inject-env=false` suppresses that injection, so the command keeps the
`PMAN_CMD_ID` value of an outer pman. Reads and writes reach the command's
monitor over its per-command Unix socket, so the status is per-run state: it is
cleared when the command restarts and gone once it exits. Writing requires a
running monitor and fails without one; reading a command that has none reports
nothing rather than failing.

## Healthchecks

A command can carry a healthcheck: a probe argv that pman runs while the
command runs. Each probe that passes or fails moves the health of the current
run between `starting`, `healthy`, and `unhealthy`. A timer outside pman runs
`pman healthcheck run` for the command every interval, and that pman process
runs the probe, records the result, and carries out the on-failure action. The
monitor runs no probe. The `healthcheck_scheduler` config file key chooses the
timer driver: `systemd` (default) or `none`. The `--health-*` flags of
[pman-create(1)](./pman-create.1.md) and the `healthcheck` key of
[pman-compose(5)](./pman-compose.5.md) define a healthcheck.
[pman-healthcheck-run(1)](./pman-healthcheck-run.1.md) describes the health
model, the on-failure actions, and the timers.

## Storage And Runtime Directories

`--data-dir` selects persistent state: command definitions, the state database,
and command data directories. `--runtime-dir` selects ephemeral state: the IPC
endpoints used to communicate with live monitors, and the event log. Every
command that needs to address the same pman installation must use the same
pair, and the same `--transient-store` setting.

Each command keeps these files:

```text
<runtime-dir>/cmd/<id>/pmon.sock      control socket of the monitor
<runtime-dir>/cmd/<id>/attach         raw output and input stream socket for attach
<runtime-dir>/cmd/<id>/pid            PID file the monitor locks while it lives
<data-dir>/commands/<id>/config.json  command definition
<data-dir>/commands/<id>/state.json   state the monitor records
<data-dir>/commands/<id>/exits.jsonl  exit history, one line per run end
```

The monitor writes `state.json` and `exits.jsonl`, and pman copies them into
the state database. Both files are private to pman and `pmon`, and their
format may change between versions.

The event log is cleared with the runtime dir, e.g. on reboot, so
`events --since` cannot reach history recorded before it was cleared.

### Transient Store

`--transient-store` makes pman keep everything under the runtime directory:

```text
<runtime-dir>/transient/data/commands.db   state database
<runtime-dir>/transient/data/commands/     command data directories
<runtime-dir>/transient/cmd/               sockets and PID files
<runtime-dir>/transient/events.log         event log
```

A frequent healthcheck writes to the state database at every probe. The
transient store keeps these writes off the disk when the runtime directory is on
a tmpfs.

The transient store and the persistent store are separate. pman uses one of them
per invocation: `pman ls` lists the commands of the persistent store, and
`pman --transient-store ls` lists the commands of the transient store. The same
command name can exist in both.

`--data-dir` does not apply to the transient store. `--runtime-dir` moves it.

The transient store disappears when the runtime directory is cleared. A reboot
clears it only when the runtime directory is on a tmpfs. The default runtime
directory is `$XDG_RUNTIME_DIR/pman`. `XDG_RUNTIME_DIR` is usually on a tmpfs.
The default is `/tmp/pman` when `XDG_RUNTIME_DIR` is not set. `/tmp` can be on a
disk.

Any of these settings selects the transient store. A later one overrides an
earlier one:

1. `"transient_store": true` in the config file.
2. `PMAN_TRANSIENT_STORE=true` in the environment. An empty value counts as
   unset.
3. `--transient-store`. `--transient-store=false` selects the persistent store.

pman sets `PMAN_TRANSIENT_STORE` for the commands, hooks, and probes it runs. A
`pman` started by one of them reaches the store that holds the command.
`PMAN_DATA_DIR` and `PMAN_RUNTIME_DIR` keep the configured directories.
`PMAN_CMD_DATA_DIR` names the command's directory inside the selected store.

### Stored Environment

Commands persist the environment captured at creation time. Supplying one or
more explicit environment entries replaces the default inherited environment;
it is not an overlay applied at process start.

## Global Options

- `--data-dir DIR`: use an alternate persistent data directory.
- `--runtime-dir DIR`: use an alternate runtime/IPC directory.
- `--transient-store`: use the transient store under the runtime directory
  instead of the persistent store. Default false. See
  [Transient Store](#transient-store).
- `--log[=text|json]`: enable pman diagnostic logging.
- `--log-level LEVEL`: set diagnostic verbosity.
- `--version`: alias for `pman version`.

## Commands

Lifecycle: [create](./pman-create.1.md), [run](./pman-run.1.md),
[start](./pman-start.1.md), [stop](./pman-stop.1.md),
[restart](./pman-restart.1.md), [rm](./pman-rm.1.md),
[wait](./pman-wait.1.md), [signal](./pman-signal.1.md),
[healthcheck](./pman-healthcheck-run.1.md) (subcommand: `run`).

Interaction and observation: [attach](./pman-attach.1.md),
[send-keys](./pman-send-keys.1.md),
[capture-screen](./pman-capture-screen.1.md), [logs](./pman-logs.1.md),
[events](./pman-events.1.md), [inspect](./pman-inspect.1.md),
[ls](./pman-ls.1.md), [status](./pman-status.1.md) (subcommands: `set`,
`get`, `delete`), [mux](./pman-mux.1.md) (subcommands: `up`, `down`, `ls`,
`frame`),
[tui](./pman-tui.1.md) (subcommand group: `widget`).

Project management: [compose](./pman-compose.1.md).

File formats: [pman-compose(5)](./pman-compose.5.md),
[pman-mux(5)](./pman-mux.5.md), [pman-frame(5)](./pman-frame.5.md).

Maintenance: [migrate](./pman-migrate.1.md), [help](./pman-help.1.md),
[version](./pman-version.1.md).

## Examples

```sh
pman run --name server --restart always -- ./server --listen :8080
pman logs --follow server
pman stop server
pman start server
```

## See Also

[pman-compose(1)](./pman-compose.1.md), [pman-compose(5)](./pman-compose.5.md),
[pman-mux(5)](./pman-mux.5.md), [pman-frame(5)](./pman-frame.5.md),
[pman-lifecycle-hooks(5)](./pman-lifecycle-hooks.5.md),
[pman-run(1)](./pman-run.1.md)
