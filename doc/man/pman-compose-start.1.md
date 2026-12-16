# pman-compose-start(1)

## Name

`pman compose start` - start existing project commands in dependency order

## Synopsis

```text
pman compose [selection flags] start [--progress MODE] [--scale N] [COMMAND...]
```

## Description

Starts previously created project commands without reconciling changed compose
definitions. Use `compose up` when the file may have changed.

Named targets pull in recursive dependencies and start according to
`after.condition`; independent commands run concurrently. When no compose file
is loaded, dependency order is reconstructed from stored compose labels.

Already starting or running commands are treated as successful. Failures are
aggregated rather than immediately cancelling unrelated starts.

Start runs `start_pre` before and `start_post` after the start of each
replica. The hooks come from the copy stored in the configuration of the
replica, also when a compose file is loaded. Already starting or running replicas run
no hooks. A hook that fails under `on_error: fail` fails the start
of its command and blocks the commands that depend on it. The replica stays
unstarted after a failed `start_pre` and keeps running after a failed
`start_post`. See [Lifecycle Hooks](./pman-compose.5.md#lifecycle-hooks).

## Selection Flags

Uses the compose selection flags documented in
[`pman compose`](./pman-compose.1.md): `-f, --file`,
`-p, --project-name`, and `-w, --workdir`.

## Options

- `--progress auto|tty|json|quiet`: progress output mode. `auto` chooses TTY
  output on terminals and JSON otherwise. Hook runs have records of their own;
  see [Progress Output](./pman-compose.5.md#progress-output).
- `--scale N`: start only replica N (1-based) of exactly one COMMAND. N must name
  an existing replica. Its dependencies are still started in full.

## See Also

[pman-compose-up(1)](./pman-compose-up.1.md), [pman-compose-stop(1)](./pman-compose-stop.1.md)
