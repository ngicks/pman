# pman-compose-stop(1)

## Name

`pman compose stop` - stop project commands without removing them

## Synopsis

```text
pman compose [selection flags] stop [--progress MODE] [--scale N] [--timeout DURATION]
    [COMMAND...]
```

## Description

Gracefully stops selected running commands using each stored command's stop
command, stop signal, and stop timeout. `--timeout` overrides the stop timeout.
Stored definitions remain available for a later `compose start`.

Naming a command also selects all recursive dependents, and stopping proceeds
in reverse dependency order. With no names, all declared project commands are
stopped. Orphans are not part of the declared graph and are not stopped by this
operation. When no compose file is loaded, dependency order is reconstructed
from stored compose labels.

Stop stops at most `--parallel` replicas at once. The default is 4. The limit
counts the stops of one invocation. Several invocations may run at once. Each
of them stops up to the limit.

Failures are aggregated rather than cancelling the remaining stops. pman
reports a command it could not stop as an error and exits non-zero with the
summary `error: <n> compose stop operation(s) failed`.

Each starting or running replica runs the `stop_pre` and `stop_post` hooks
stored on it around its stop. Stop needs no compose file to run them. A replica
that is already stopped runs no hooks. A hook that fails under
`on_error: fail` fails the stop of its command. The replica keeps running after
a failed `stop_pre` and stays stopped after a failed `stop_post`. See
[Lifecycle Hooks](./pman-compose.5.md#lifecycle-hooks).

A replica that the `SIGKILL` after the timeout ends counts as force-killed. The
progress output marks it on the replica's `stopped` record. In `json` mode
that record sets `forceKilled` to `true`. In `tty` mode a warning line follows
the replica's `Stopped` line:

```text
! force-killed after the grace period; detached processes may survive
```

A forced kill does not fail the stop.

## Selection Flags

Uses the compose selection flags documented in
[`pman compose`](./pman-compose.1.md): `-f, --file`,
`-p, --project-name`, and `-w, --workdir`.

## Options

- `--progress auto|tty|json|quiet`: progress output mode. `auto` chooses TTY
  output on terminals and JSON otherwise. Hook runs have records of their own;
  see [Progress Output](./pman-compose.5.md#progress-output).
- `--scale N`: stop only replica N (1-based) of exactly one COMMAND. N must name
  an existing replica. Its recursive dependents are still stopped in full.
- `-t, --timeout DURATION`: time each replica's stop waits after the stop
  signal before it sends `SIGKILL`. Give integer seconds or a Go duration such
  as `1m30s`. The value must be positive. When omitted, each replica waits its
  stored `stop_grace_period`, or 10 seconds when the command declares none. A
  replica with a `stop` command runs it first for at most the same time, so its
  stop can take up to twice the timeout before `SIGKILL`. A rejected value
  stops no replica and runs no hook.
- `--parallel N`: stop at most N replicas at once, or every replica at once
  with `-1`. `PMAN_COMPOSE_PARALLEL_LIMIT` sets the limit when the flag is not
  given. See [pman-compose(1)](./pman-compose.1.md#options).

## See Also

[pman-compose-start(1)](./pman-compose-start.1.md), [pman-compose-down(1)](./pman-compose-down.1.md)
