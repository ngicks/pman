# pman-stop(1)

## Name

`pman stop` - gracefully stop one or more running commands

## Synopsis

```text
pman stop [--signal SIGNAL] [--timeout DURATION] [--ignore-errors] ID|NAME...
```

## Description

Sends a termination signal to each selected command's process group and waits
for shutdown. If the command does not stop before the timeout, pman sends
`SIGKILL`.

A starting or running command with lifecycle hooks runs `stop_pre` before and
`stop_post` after the stop. A `stop_pre` that fails under `on_error: fail`
leaves the command running. A command that is stopped already runs no stop
hook. Hook output and failures go to standard error. See
[pman-lifecycle-hooks(5)](./pman-lifecycle-hooks.5.md).

A command with a stop command stops in three steps. The `stop` key of
[pman-compose(5)](./pman-compose.5.md) stores a stop command.

1. The stop command runs first, for at most the timeout. It runs in the
   command's working directory and gets the command's environment with
   `PMAN_DATA_DIR`, `PMAN_RUNTIME_DIR`, `PMAN_TRANSIENT_STORE`, `PMAN_CMD_DATA_DIR`,
   `PMAN_CMD_ID`, and `PMAN_CMD_NAME` set for the command. `PMAN_MAIN_PID` holds the pid of the
   command's own process. It is empty when that process has already exited.
   pman discards the output of the stop command.
2. The stop command exits or the timeout runs out. pman then kills the
   process group of the stop command. A stop command that fails or runs out the
   timeout only produces a warning in the monitor's log.
3. pman sends the stop signal when the command's process or another member of
   its process group is still running. `SIGKILL` follows one more timeout later.
   pman sends no stop signal when nothing is left.

Such a stop waits up to twice the timeout before `SIGKILL`. The monitor carries
out every step on its own clock, so an interrupted `pman stop` keeps the same
schedule. A second stop does not start the sequence over, and its timeout does
not change the schedule of the first. The second `pman stop` still escalates
on its own timeout: it waits twice that timeout and then sends `SIGKILL`. That
`SIGKILL` ends the command and kills a stop command that is still running. The
command then counts as force-killed. A stop with `--signal SIGKILL` skips
the stop command, kills a stop command that is still running, and sends
`SIGKILL` at once.

The timeout is the only escalation to `SIGKILL`. It also applies to survivors of
a wrapper script that exited early. The monitor sends `SIGKILL` on its own once
the timeout after the stop signal expires. An interrupted `pman stop`
therefore still ends the command. A signal to the process group cannot reach a
survivor that runs in a process group of its own inside the command's session.
After the `SIGKILL` went out, the monitor sends `SIGKILL` to each such survivor.
The monitor reports the processes still alive 10 seconds after that `SIGKILL`
as `survivors_unreaped` on the `exited` event and as a warning in the command
state. On platforms other than Linux the monitor cannot enumerate the
survivors, sends nothing after the stop's `SIGKILL`, and reports no count.
[pman-events(1)](./pman-events.1.md) describes the `survivors_unreaped`
attribute.

A command that the `SIGKILL` after the timeout ends counts as force-killed.
`pman stop` writes one line per such command to stderr:

```text
stop <id>: force-killed after the grace period; detached processes may survive
```

The line is a warning. The command counts as handled, and the exit status does
not change. The monitor records the forced kill as a `stopped` event with
`reason` `timeout`, as `force_killed` on the `exited` event, and in the
command's state. A stop with `--signal SIGKILL` writes no such line, unless an
earlier stop of the command is still waiting out its timeout.

The whole process group is targeted, so child processes launched by a shell are
normally stopped with their parent. A stop request suppresses monitor restart
policies. Multiple targets are attempted independently; per-target failures are
written to stderr.

## Options

- `-s, --signal SIGNAL`: signal to send before waiting. When omitted, the
  command's stored stop signal is used.
- `-t, --timeout DURATION`: time to wait after the stop signal before sending
  `SIGKILL`. Give integer seconds or a Go duration such as `1m30s`. The value
  must be positive. A command with a stop command runs it first for at most the
  same time, so its stop can take up to twice the timeout before `SIGKILL`.
  When omitted, each command waits the stop timeout stored with it by
  `--stop-timeout` of [pman-create(1)](./pman-create.1.md) or
  `stop_grace_period` of [pman-compose(5)](./pman-compose.5.md). A command
  with no stored stop timeout waits 10 seconds.
- `--ignore-errors`: exit 0 even when some targets failed. Failures are still
  printed.

## Examples

```sh
pman stop api worker
pman stop --signal HUP --timeout 30 server
pman stop --timeout 1m30s db
```

## Exit Status

- `0`: pman handled every target. A command that had already stopped counts
  as handled.
- `1`: at least one target failed. pman prints one line per failure in the
  form `stop <id>: <reason>`, then the summary
  `error: one or more stop operations failed`. `--ignore-errors` turns this
  exit into `0`.

Errors that abort the whole call keep their non-zero exit under
`--ignore-errors`. An unknown target, an unparsable `--signal` value, an
unparsable or non-positive `--timeout` value, and a store that cannot be opened
are such errors. A rejected `--signal` or `--timeout` value stops no command.

## See Also

[pman-signal(1)](./pman-signal.1.md), [pman-restart(1)](./pman-restart.1.md),
[pman-lifecycle-hooks(5)](./pman-lifecycle-hooks.5.md)
