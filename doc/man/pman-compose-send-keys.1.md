# pman-compose-send-keys(1)

## Name

`pman compose send-keys` - send input to one or more compose service PTYs

## Synopsis

```text
pman compose [selection flags] send-keys [--scale N] [COMMAND...] -- KEY [KEY...]
```

## Description

Sends the same key sequence to selected compose services. The `--` separator is
mandatory: service names precede it and keys follow it. An empty service list
broadcasts to every command in the selected project.

Targets must have live PTYs (`tty: true`). Default key-name translation,
literal byte input, hexadecimal byte input, and sequence repetition behave like
direct `pman send-keys`. Outcomes are reported per replica so one failure
does not hide results for the other targets. A replica of a scaled command is
labeled `<command>-<index>`, and the replica of an unscaled command is labeled
by the command name.

## Selection Flags

Uses the compose selection flags documented in
[`pman compose`](./pman-compose.1.md): `-f, --file`,
`-p, --project-name`, and `-w, --workdir`.

## Options

- `-l, --literal`: send arguments literally, without translating key names.
- `-H, --hex`: treat arguments as hexadecimal byte values.
- `-N, --repeat-count N`: repeat the full key sequence N times. Defaults to 1.
- `--scale N`: send only to replica N (1-based) of exactly one COMMAND. N must
  name an existing replica.

## Examples

```sh
pman compose send-keys api worker -- C-c
pman compose send-keys --scale 2 worker -- Enter
pman compose send-keys -- Enter
pman compose send-keys --literal repl -- 'exit()' Enter
```

## See Also

[pman-send-keys(1)](./pman-send-keys.1.md),
[pman-compose-capture-screen(1)](./pman-compose-capture-screen.1.md),
[pman-compose-attach(1)](./pman-compose-attach.1.md)
