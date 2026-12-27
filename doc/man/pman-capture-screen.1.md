# pman-capture-screen(1)

## Name

`pman capture-screen` - capture a snapshot of a running TTY command's screen

## Synopsis

```text
pman capture-screen [flags] ID|NAME
```

## Description

Writes a snapshot of a running command's terminal screen to standard output.
There is no capture buffer to hold the result: a capture always goes to stdout
and is redirected or piped like any other output.

Only a command created with a TTY has a screen to capture. A command without
one is rejected: it has only a byte stream, which is read back with
[`pman logs`](./pman-logs.1.md). A stopped command is rejected as well,
because the screen lives only in the monitor of the current run.

By default the capture covers the visible screen. `-S, --start-line` and
`-E, --end-line` share one line index space: `0` is the topmost visible row and
negative numbers reach into history, which is the terminal emulator's
scrollback. Out-of-range values are clamped to the lines that exist rather than
rejected. The history holds at least the latest 10,000 lines.

The alternate screen has no history of its own. While it is active, a capture
covers its rows, and negative line numbers reach into the history of the main
screen. With `-a`, there is no history to reach.

A crash of the terminal emulator makes the screen unavailable until the next
start of the command. [`pman inspect`](./pman-inspect.1.md) then lists the crash
under `warnings`.

Trailing unused positions at each line's end are trimmed unless `-N` is given.

## Options

- `-e, --escapes`: include escape sequences for text and background attributes.
- `-a, --alt-screen`: capture the alternate screen; errors when the command has
  none.
- `-q, --quiet`: with `-a`, succeed with empty output when there is no alternate
  screen.
- `-N, --preserve-trailing-spaces`: preserve trailing spaces at each line's end.
- `-S, --start-line N`: first line to capture. `0` is the top visible row,
  negative numbers reach into history, `-` is the start of history.
- `-E, --end-line N`: last line to capture. `-` is the bottom of the visible
  screen.

## Examples

```sh
pman capture-screen server
pman capture-screen -S -100 server
pman capture-screen -S - -E - server
pman capture-screen -e server > screen.ansi
```

## See Also

[pman-attach(1)](./pman-attach.1.md),
[pman-send-keys(1)](./pman-send-keys.1.md), [pman-logs(1)](./pman-logs.1.md),
[pman-compose-capture-screen(1)](./pman-compose-capture-screen.1.md)
