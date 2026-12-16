# pman-wait(1)

## Name

`pman wait` - wait for commands to reach a state

## Synopsis

```text
pman wait [--condition STATE] [--interval DURATION] [--ignore] ID|NAME...
```

## Description

Polls every target until it reaches the selected condition. Supported
conditions are `stopped`, `created`, `starting`, `running`, `exited`, and
`failed`; `stopped` is the default aggregate terminal condition.

One line is printed per target, preserving the result order. Terminal commands
print their exit code; conditions without an exit code print `0`. Missing or
unresolvable commands fail the operation by default.

This command is suitable for scripts coordinating detached commands:

```sh
id=$(pman run -- sh -c 'sleep 1; exit 7')
pman wait "$id"
```

## Options

- `-c, --condition STATE`: wait condition. Defaults to `stopped`.
- `-i, --interval DURATION`: polling interval. Defaults to `250ms`.
- `--ignore`: do not fail on missing command errors.

## See Also

[pman-inspect(1)](./pman-inspect.1.md), [pman-compose-wait(1)](./pman-compose-wait.1.md)
