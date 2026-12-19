# pman-wait(1)

## Name

`pman wait` - wait for commands to reach a state

## Synopsis

```text
pman wait [--condition STATE] [--interval DURATION] [--ignore] ID|NAME...
```

## Description

Polls every target until it reaches the selected condition. Supported
conditions are `stopped`, `created`, `starting`, `running`, `exited`, `failed`,
and `healthy`; `stopped` is the default aggregate terminal condition.

`healthy` waits until the current run of the target turns `healthy` (see
[pman-healthcheck-run(1)](./pman-healthcheck-run.1.md)). A target without a
healthcheck fails at once. A target that turns `unhealthy`, or whose run exits
or fails while pman waits, fails the wait. A target that has not started yet is
waited for. Only a probe makes a command `healthy`, so the wait does not end
while nothing runs the probes of the target.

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

[pman-inspect(1)](./pman-inspect.1.md), [pman-compose-wait(1)](./pman-compose-wait.1.md),
[pman-healthcheck-run(1)](./pman-healthcheck-run.1.md)
