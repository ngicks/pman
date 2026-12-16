# pman-compose-logs(1)

## Name

`pman compose logs` - merge logs from project commands

## Synopsis

```text
pman compose [selection flags] logs [flags] [COMMAND...]
```

## Description

Reads logs for selected project services and merges their records into one
stream. Each rendered line identifies its originating compose command. With no
names, all project commands are selected.

Records are selected per command and then merged for display. Compose logs has
no sticky-across-restart mode.

## Selection Flags

Uses the compose selection flags documented in
[`pman compose`](./pman-compose.1.md): `-f, --file`,
`-p, --project-name`, and `-w, --workdir`.

## Options

- `--follow`: continue reading live output after existing records.
- `--since RFC3339`: lower time bound.
- `--until RFC3339`: upper time bound.
- `--head N`: return only the first N records per command.
- `--tail N`: return only the last N records per command.
- `--scale N`: read only replica N (1-based) of exactly one COMMAND. N must name
  an existing replica.

## Examples

```sh
pman compose logs --tail 50
pman compose logs --follow api worker
pman compose logs --scale 2 worker
```

## See Also

[pman-logs(1)](./pman-logs.1.md), [pman-compose-events(1)](./pman-compose-events.1.md), [pman-compose-capture-screen(1)](./pman-compose-capture-screen.1.md)
