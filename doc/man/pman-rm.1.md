# pman-rm(1)

## Name

`pman rm` - remove command records and their persisted command data

## Synopsis

```text
pman rm [--force] [--label KEY=VALUE] [--ignore-errors] [ID|NAME...]
```

## Description

Removes stopped commands from pman's store. Successful removals print the
removed IDs. Targets may be selected explicitly, by repeatable labels, or by a
combination of both.

Starting and running commands are rejected by default. Forced removal stops
such a command first, the way [pman-stop(1)](./pman-stop.1.md) does with
its defaults. pman sends the command's stop signal to its process group, waits
up to the command's stored stop timeout, or 10 seconds when it has none, then
sends `SIGKILL`. A command with a stop command runs it before the stop signal,
for at most the same timeout. The monitor sweeps the processes the command left
in its session, as [pman(1)](./pman.1.md) describes, and pman removes the
command once it has stopped.

When pman cannot reach the monitor, or the stop fails, pman kills the
monitor with `SIGKILL` and removes the command anyway. Processes the command
started can then outlive the removal. Interrupting `rm` while it waits for the
stop leaves the command in the store.

A command with lifecycle hooks runs `remove_pre` before and `remove_post` after
the removal. A `remove_pre` that fails under `on_error: fail` keeps the
command. Forced removal of a running command stops it without the stop hooks.
After the removal, rm runs the stored `stop_pre` or `stop_post` release of
every resource the command still holds, and removes the hook commands its
failed hooks left. See [pman-lifecycle-hooks(5)](./pman-lifecycle-hooks.5.md).

Per-target errors are reported without preventing other selected commands from
being attempted.

## Options

- `-l, --label KEY=VALUE`: select commands matching a label. Repeatable.
- `-f, --force`: stop starting and running commands through their monitor,
  then remove them. pman kills the monitor with `SIGKILL` only when it cannot
  reach the monitor or the stop fails.
- `--ignore-errors`: exit 0 even when some targets failed. Failures are still
  printed.

## Examples

```sh
pman rm completed-job
pman rm --label role=worker
pman rm --force stuck-command
```

## Exit Status

- `0`: pman removed every selected command.
- `1`: at least one target failed. pman prints one line per failure in the
  form `rm <id>: <reason>`, then the summary
  `error: one or more rm operations failed`. `--ignore-errors` turns this exit
  into `0`.

Errors that abort the whole call keep their non-zero exit under
`--ignore-errors`. A named target that no command matches, a selection that
resolves to no command at all, a malformed `--label` value, and a store that
cannot be opened are such errors.

## See Also

[pman-stop(1)](./pman-stop.1.md), [pman-compose-down(1)](./pman-compose-down.1.md),
[pman-lifecycle-hooks(5)](./pman-lifecycle-hooks.5.md)
