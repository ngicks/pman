# pman-compose-inspect(1)

## Name

`pman compose inspect` - inspect stored commands in a compose project

## Synopsis

```text
pman compose [selection flags] inspect [--format FORMAT] [--scale N] [COMMAND...]
```

## Description

Resolves service names within the selected project and returns the same merged
definition, runtime state, labels, and exit history available from `pman
inspect`. With no service names, every stored command in the project is
inspected.

This operation reads stored command state. It does not imply that the current
compose file still declares every returned command, so it can expose orphans.
Use `compose config` to inspect current desired configuration.

## Selection Flags

Uses the compose selection flags documented in
[`pman compose`](./pman-compose.1.md): `-f, --file`,
`-p, --project-name`, and `-w, --workdir`.

## Options

- `--format FORMAT`: built-in output, `json`, or a Go template.
- `--scale N`: inspect only replica N (1-based) of exactly one COMMAND. N must
  name an existing replica.

## See Also

[pman-inspect(1)](./pman-inspect.1.md), [pman-compose-config(1)](./pman-compose-config.1.md)
