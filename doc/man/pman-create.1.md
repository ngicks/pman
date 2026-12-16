# pman-create(1)

## Name

`pman create` - persist a command definition without starting it

## Synopsis

```text
pman create [flags] -- COMMAND [ARGS...]
```

## Description

Creates a command record in `created` state and prints its name, or its ID when
no name was supplied. No monitor or child process is started. Use `pman
start` later to launch the stored definition.

`COMMAND` and each argument are stored as an argv array and executed directly,
without shell parsing. Use an explicit shell such as `sh -c '...'` when shell
syntax is required.

The working directory, environment, restart policy, stop signal, stop timeout,
TTY choice, scrollback limit, log driver, labels, and argv are persisted.

With `--lifecycle-hooks`, the command stores lifecycle hooks that run around
its create, start, stop, and removal. Create runs `create_pre` before it stores
the command and `create_post` after. A `create_pre` that fails under
`on_error: fail` stores nothing. A `create_post` that fails that way leaves the
command created: pman prints its name and exits non-zero. Hook output and
failures go to standard error. See
[pman-lifecycle-hooks(5)](./pman-lifecycle-hooks.5.md).

With `--replace`, a command that already carries the given name is swapped for
the new definition in one step. The new command gets a new ID; the old record,
its exit history, and its command directory are removed, and the event log
records a `removed` event for the old ID and a `created` event for the new one.
pman refuses to replace a command in the `running` or `starting` state; stop
it first. An invalid new definition or any other failure before the swap leaves
the existing command unchanged. When no command carries the name, `--replace`
creates the command as usual.

A replaced command with lifecycle hooks is removed the way `pman rm` removes
it, before the create hooks of the new command run: its remove hooks and the
stored stop releases of its resources run. A remove hook that fails under
`on_error: fail` fails the replace, and a failed `remove_pre` keeps the old
command. The removal is not undone when the new command fails to be created.

## Options

- `-n, --name NAME`: assign a unique human-readable target name.
- `-w, --workdir DIR`: child working directory.
- `-E, --env KEY=VALUE`: stored environment entry; repeatable. Entries are
  layered on top of the imported host environment and override it.
- `--import-host-env`: import pman's creation-time environment as the base;
  default true. `--import-host-env=false` starts the command from an empty
  environment plus the `--env` entries, so include `PATH`, `HOME`, and similar
  variables when the command needs them.
- `--inject-env`: put `PMAN_DATA_DIR`, `PMAN_RUNTIME_DIR`,
  `PMAN_CMD_DATA_DIR`, `PMAN_CMD_ID`, and `PMAN_CMD_NAME` into the
  command's environment; default true. pman replaces inherited entries of
  those names with this command's own values. `PMAN_CMD_NAME` is empty when
  the command has no `--name`. `--inject-env=false` leaves the inherited
  entries untouched and adds none of the five. Use it when the command runs its
  own pman that must keep addressing an outer pman's command. The command's
  hooks always receive the five variables of the command they belong to.
- `-l, --label KEY=VALUE`: metadata used by `ls --label` and `rm --label`.
- `--restart no|on-failure[:N]|always`: monitor restart policy.
- `--stop-signal SIGNAL`: default signal used by `stop`.
- `--stop-timeout DURATION`: time a stop waits after the stop signal before it
  sends `SIGKILL`. Give integer seconds or a Go duration such as `1m30s`. The
  value must be positive. An unset timeout means 10 seconds. `--timeout` of
  [pman-stop(1)](./pman-stop.1.md) and
  [pman-restart(1)](./pman-restart.1.md) overrides it for one call. A
  command with a stop command runs it first for at most the same time, so its
  stop can take up to twice the timeout before `SIGKILL`. Only the `stop` key
  of [pman-compose(5)](./pman-compose.5.md) sets a stop command.
- `-t, --tty`: allocate a PTY; required for `attach` and `send-keys`.
- `--rm`: remove the command record after its terminal exit. pman runs no
  lifecycle hook for this removal, so `--rm` is rejected together with a
  lifecycle hook that declares a `resource` or sets a `stop_*` or `remove_*`
  event.
- `--scrollback-bytes N`: in-memory output replay limit for attaching clients.
- `--log-driver k8s-file|none` and `--log-opt KEY=VALUE`: persistent logging.
- `--replace`: replace the stopped command named by `--name` with this
  definition. Requires `--name`. The command it replaces runs its remove
  hooks.
- `--lifecycle-hooks FILE`: read lifecycle hooks from a YAML or JSON file, or
  from standard input with `-`. The file uses the syntax of the `hooks` key of
  [pman-compose(5)](./pman-compose.5.md). pman warns on standard error
  about each unknown key and ignores it.

## Examples

```sh
pman create --name worker --restart on-failure:5 -- ./worker
pman create --replace --name worker --restart always -- ./worker
pman create --name shell --tty --env TERM=xterm-256color -- /bin/zsh
pman create --name inner --inject-env=false -- ./entrypoint
pman create --name web --lifecycle-hooks hooks.yaml -- ./web
pman start worker
```

## See Also

[pman-run(1)](./pman-run.1.md), [pman-start(1)](./pman-start.1.md),
[pman-lifecycle-hooks(5)](./pman-lifecycle-hooks.5.md)
