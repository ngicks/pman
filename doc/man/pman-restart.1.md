# pman-restart(1)

## Name

`pman restart` - stop and start one or more commands

## Synopsis

```text
pman restart [--signal SIGNAL] [--timeout DURATION] [--ignore-errors] ID|NAME...
```

## Description

Performs an explicit stop followed by a start using the existing stored command
definition. It does not reread executable configuration or a compose file.
Use `pman compose up` to reconcile changed compose configuration.

The stop phase follows the same signal, timeout, stop command, process-group,
and `SIGKILL` rules as `pman stop`. The monitor records a forced kill as
[pman-stop(1)](./pman-stop.1.md) describes. `pman restart` writes no
stderr line for a forced kill. The next start resets `force_killed` in the
command's state. The event log still holds the forced kill, as
[pman-events(1)](./pman-events.1.md) describes. Targets are processed
independently and per-target failures are reported on stderr.

A command with lifecycle hooks runs its stop hooks around the stop phase and its
start hooks around the start phase. A stop hook that fails under
`on_error: fail` skips the start. A restart by the restart policy of the
command runs no hooks. See [pman-lifecycle-hooks(5)](./pman-lifecycle-hooks.5.md).

## Options

- `-s, --signal SIGNAL`: signal to send during the stop phase. When omitted,
  each command's stored stop signal is used.
- `-t, --timeout DURATION`: time to wait after the stop signal before sending
  `SIGKILL`. Give integer seconds or a Go duration such as `1m30s`. The value
  must be positive. A command with a stop command runs it first for at most the
  same time, so its stop can take up to twice the timeout before `SIGKILL`.
  When omitted, each command waits the stop timeout stored with it, or
  10 seconds when it has none, as in [pman-stop(1)](./pman-stop.1.md).
- `--ignore-errors`: exit 0 even when some targets failed. Failures are still
  printed.

## Exit Status

- `0`: pman restarted every target. A command that was not running is only
  started.
- `1`: at least one target failed. pman prints one line per failure in the
  form `restart <id>: <reason>`, then the summary
  `error: one or more restart operations failed`. `--ignore-errors` turns this
  exit into `0`.

Errors that abort the whole call keep their non-zero exit under
`--ignore-errors`. An unknown target, an unparsable `--signal` value, an
unparsable or non-positive `--timeout` value, and a store that cannot be opened
are such errors. A rejected `--signal` or `--timeout` value restarts no command.

## See Also

[pman-stop(1)](./pman-stop.1.md), [pman-compose-up(1)](./pman-compose-up.1.md),
[pman-lifecycle-hooks(5)](./pman-lifecycle-hooks.5.md)
