# cmdman-start(1)

## Name

`cmdman start` - start a command in `created` state

## Synopsis

```text
cmdman start ID|NAME
```

## Description

Starts the stored command definition by spawning its detached monitor. This
command accepts exactly one target and is intended for newly created commands.
It does not modify the stored argv, environment, restart policy, or logging
configuration.

A command with lifecycle hooks runs `start_pre` before and `start_post` after
the start. A `start_pre` that fails under `on_error: fail` leaves the command
unstarted, and the failed hook command keeps its output for `cmdman logs`.
Hook output and failures go to standard error. See
[cmdman-lifecycle-hooks(5)](./cmdman-lifecycle-hooks.5.md).

The monitor runs as the `pmon` binary that `pmon_path`,
`CMDMAN_PMON_PATH` or a lookup on `PATH` finds. A missing binary fails the
start and leaves the command in its state. When the monitor links an older
`common` module than cmdman or speaks another protocol version, cmdman prints a
warning to standard error and does not fail the start. See [cmdman(1)](./cmdman.1.md).

A command whose previous run ended may still have its monitor shutting down.
The start waits up to 7 seconds for that monitor to exit before it runs any
hook. The start fails when the monitor is still there after that.

Starting an already running or otherwise ineligible command is an error. For a
stop-and-start operation on a running command, use `cmdman restart`.

## See Also

[cmdman-create(1)](./cmdman-create.1.md), [cmdman-restart(1)](./cmdman-restart.1.md),
[cmdman-lifecycle-hooks(5)](./cmdman-lifecycle-hooks.5.md)
