# pman-start(1)

## Name

`pman start` - start a command in `created` state

## Synopsis

```text
pman start ID|NAME
```

## Description

Starts the stored command definition by spawning its detached monitor. This
command accepts exactly one target and is intended for newly created commands.
It does not modify the stored argv, environment, restart policy, or logging
configuration.

A command with lifecycle hooks runs `start_pre` before and `start_post` after
the start. A `start_pre` that fails under `on_error: fail` leaves the command
unstarted, and the failed hook command keeps its output for `pman logs`.
Hook output and failures go to standard error. See
[pman-lifecycle-hooks(5)](./pman-lifecycle-hooks.5.md).

The monitor runs as the `pmon` binary that `pmon_path`,
`PMAN_PMON_PATH` or a lookup on `PATH` finds. A missing binary fails the
start and leaves the command in its state. When the monitor links an older
`common` module than pman or speaks another protocol version, pman prints a
warning to standard error and does not fail the start. See [pman(1)](./pman.1.md).

A command whose previous run ended may still have its monitor shutting down.
The start waits up to 7 seconds for that monitor to exit before it runs any
hook. The start fails when the monitor is still there after that.

Starting an already running or otherwise ineligible command is an error. For a
stop-and-start operation on a running command, use `pman restart`.

## See Also

[pman-create(1)](./pman-create.1.md), [pman-restart(1)](./pman-restart.1.md),
[pman-lifecycle-hooks(5)](./pman-lifecycle-hooks.5.md)
