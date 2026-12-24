# pman-compose-attach(1)

## Name

`pman compose attach` - attach to a compose service's managed PTY

## Synopsis

```text
pman compose [selection flags] attach [flags] SERVICE
```

## Description

Resolves `SERVICE` within the selected project and attaches to its PTY. The
service command must have `tty: true`.

Attach is sticky by default: after an exit it remains available for later
restarts and can request a restart through the sticky attach interface.

Detaching affects only the client; it does not stop the compose service.

The viewer reports the service command's working directory the same way
`pman attach` does — see the working-directory paragraph in
[pman-attach(1)](./pman-attach.1.md).

## Selection Flags

Uses the compose selection flags documented in
[`pman compose`](./pman-compose.1.md): `-f, --file`,
`-p, --project-name`, and `-w, --workdir`.

## Options

- `--no-stdin`: receive output only; do not forward local stdin to the PTY.
- `--sig-proxy`: forward local signals to the remote command. Defaults to true.
- `--detach-keys KEYS`: detach key sequence, default `ctrl-p,ctrl-q`.
  Extended key encodings of these keys are recognized. See
  [pman-attach(1)](./pman-attach.1.md).
- `--auto-exit`: exit when the command exits or is not running instead of using
  sticky attach behavior.

## See Also

[pman-attach(1)](./pman-attach.1.md), [pman-compose-send-keys(1)](./pman-compose-send-keys.1.md),
[pman-compose-capture-screen(1)](./pman-compose-capture-screen.1.md)
