# pman-run(1)

## Name

`pman run` - create and start a managed command

## Synopsis

```text
pman run [create flags] [--attach] -- COMMAND [ARGS...]
```

## Description

Performs `pman create` followed by `pman start`. By default, it prints the
command name or generated ID after the monitor reaches the running state. The
managed process continues independently after `pman run` exits.

Attaching after start is only possible when the running command exposes a live
PTY. The default detach sequence is `Ctrl-P`, `Ctrl-Q`.

All creation flags have the same persistence and environment semantics as
`pman create`.

With `--lifecycle-hooks`, `pman run` runs the create hooks and then the start
hooks of the command. A create hook that fails under `on_error: fail` leaves
the command unstarted. See [pman-lifecycle-hooks(5)](./pman-lifecycle-hooks.5.md).

With `--health-cmd`, the command gets a healthcheck as with `pman create`.
The start schedules its healthcheck timer once the command runs. A timer that
cannot be scheduled leaves the command running, and `pman run` prints a warning
to standard error. See [pman-healthcheck-run(1)](./pman-healthcheck-run.1.md).

With `--replace`, `pman run` replaces the stopped command of the same name as
`pman create --replace` does, then starts the replacement. A running or
starting command of that name makes `pman run --replace` fail without
touching it.

## Options

`pman run` accepts every option documented by
[`pman create`](./pman-create.1.md), plus:

- `--attach`: attach after the command reaches running. This only opens an
  attach session when the command has a PTY, so pair it with `--tty` for
  interactive commands.

## Examples

```sh
pman run --name api --restart always -- ./api
pman run --replace --name api --restart always -- ./api
pman run --name repl --tty --attach -- python
pman run --name web --health-cmd 'curl -fsS http://localhost:8080/health' -- ./web
```

## See Also

[pman-create(1)](./pman-create.1.md), [pman-attach(1)](./pman-attach.1.md),
[pman-healthcheck-run(1)](./pman-healthcheck-run.1.md),
[pman-lifecycle-hooks(5)](./pman-lifecycle-hooks.5.md)
