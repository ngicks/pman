# pman-compose-wait(1)

## Name

`pman compose wait` - wait for project commands to reach a state

## Synopsis

```text
pman compose [selection flags] wait [flags] [COMMAND...]
```

## Description

Waits for selected compose services to reach `stopped`, `created`, `starting`,
`running`, `exited`, `failed`, or `healthy`. The default is `stopped`; the
default polling interval is 250ms. `healthy` behaves as it does for
[`pman wait`](./pman-wait.1.md): a replica without a healthcheck fails at once,
and a replica that turns `unhealthy` or whose run ends fails its wait. With no names, every command in the selected project is
waited on.

One outcome is printed per replica. A replica of a scaled command is labeled
`<command>-<index>`, and the replica of an unscaled command is labeled by the
command name. Missing services normally fail the operation, which is useful for
catching misspelled service names in automation.

## Selection Flags

Uses the compose selection flags documented in
[`pman compose`](./pman-compose.1.md): `-f, --file`,
`-p, --project-name`, and `-w, --workdir`.

## Options

- `--condition STATE`: wait condition. Defaults to `stopped`.
- `--interval DURATION`: polling interval. Defaults to `250ms`.
- `--ignore`: ignore commands that cannot be resolved.
- `--scale N`: wait only for replica N (1-based) of exactly one COMMAND. N must
  name an existing replica.

## See Also

[pman-wait(1)](./pman-wait.1.md), [pman-compose-up(1)](./pman-compose-up.1.md)
