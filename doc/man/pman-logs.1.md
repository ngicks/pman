# pman-logs(1)

## Name

`pman logs` - read a command's persistent log

## Synopsis

```text
pman logs [flags] ID|NAME
```

## Description

Reads records from the command's configured log driver. This differs from
`attach`: logs work for non-TTY commands, preserve stdout/stderr stream
identity, and do not accept input.

Records can be filtered by time range and limited from the head or tail after
filtering. Ordinary following ends with the active log stream. Sticky following
keeps watching across command restarts.

Commands using the `none` log driver have no persistent records to read.

## Options

- `-f, --follow`: continue reading live output after existing records.
- `--since TIME`: lower time bound. Accepts `now`, RFC3339, or a duration
  offset such as `-5m`.
- `--until TIME`: upper time bound. Accepts the same forms as `--since`.
- `--head N`: show at most the first N log lines after filtering.
- `--tail N`: show at most the last N log lines after filtering.
- `--sticky`: follow across command restarts and inject lifecycle meta lines.
- `--meta-prefix PREFIX`: prefix for sticky meta lines. Defaults to `#|`.

## Examples

```sh
pman logs --tail 100 api
pman logs --follow --since -5m api
pman logs --sticky worker
```

## See Also

[pman-attach(1)](./pman-attach.1.md), [pman-events(1)](./pman-events.1.md), [pman-capture-screen(1)](./pman-capture-screen.1.md)
