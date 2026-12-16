# pman-send-keys(1)

## Name

`pman send-keys` - write key input to a managed PTY

## Synopsis

```text
pman send-keys ID|NAME KEY [KEY...]
pman send ID|NAME KEY [KEY...]
```

## Description

Writes input to a running command's PTY without opening an interactive attach
session. The target must have a PTY.

In the default mode, tokens such as `Enter`, `Tab`, `Escape`, `C-c`, and
ordinary text are translated to terminal bytes.

## Options

- `-l, --literal`: send arguments literally, without translating key names.
- `-H, --hex`: treat arguments as hexadecimal byte values.
- `-N, --repeat-count N`: repeat the full key sequence N times. Defaults to 1.

## Examples

```sh
pman send-keys repl 'print(1)' Enter
pman send-keys server C-c
pman send-keys --literal editor ':wq' Enter
pman send-keys --hex app 03
```

## See Also

[pman-attach(1)](./pman-attach.1.md), [pman-capture-screen(1)](./pman-capture-screen.1.md),
[pman-compose-send-keys(1)](./pman-compose-send-keys.1.md)
