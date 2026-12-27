# pman-inspect(1)

## Name

`pman inspect` - show a command's merged definition and runtime history

## Synopsis

```text
pman inspect [--format FORMAT] ID|NAME
```

## Description

Displays the persisted command definition together with current runtime state
and exit history. This is the authoritative way to verify the exact argv,
working directory, stored environment, labels, restart policy, stop signal,
stop timeout, stop command, monitor state, socket path, and recorded exits used
by pman.

The runtime state a live monitor serves carries `Cwd` beside the title, the
reported status and the bell: the working directory the command reports for
itself, from its latest OSC 7, OSC 9;9 or OSC 1337 `CurrentDir` report or from the configured directory the run
was seeded with. It answers where the command stands now rather than where its
definition says it starts, and is empty when nothing reported parsed as a path.

The state also carries `warnings`, a list of messages about anomalies of the
latest run:

- `output reader still blocked after 1s` reports a reader of the command's
  output that had not finished one second after the survivor sweep finished.
- `<n> survivor(s) still alive after sweep bound` reports processes the monitor
  could not reap.
- `the stop signal did not end the command within its grace period; resorted
  to SIGKILL; detached processes may survive` reports a stop that ran out its
  timeout and ended the run with `SIGKILL`.

- `the terminal emulator crashed; until the next start, screen capture is
  unavailable, attach replays raw output, and title, bell, notification and
  working directory reports are not picked up` reports a crash of the monitor's
  terminal emulator. The command keeps running, and the message appears at once.
  The other messages appear when the run ends.

The list is absent until an anomaly occurs, and the next start resets it.

The state sets `force_killed` to `true` when a stop ended the latest run with
the `SIGKILL` that follows its timeout. The field is absent otherwise, and the
next start resets it. [pman-events(1)](./pman-events.1.md) describes the
event attributes that record the same anomalies.

`Health` holds the health of the current run of a command that has a
healthcheck and is running. It carries `status` (`starting`, `healthy`, or
`unhealthy`), `failing_streak`, and `log`, the last probes (5 unless
`--health-max-log-count` says otherwise) with their start and end times, exit
code, and output. `startup` holds the progress of a startup probe: `passed`,
`successes`, and `failures`. `Health` is absent for a command without a
healthcheck and for a command that is not running. The template function
`health` renders the status of `.Health`, or `-` when it is absent:
`{{health .Health}}`. The definition carries the healthcheck itself under
`healthcheck`. See
[pman-healthcheck-run(1)](./pman-healthcheck-run.1.md).

Inspection does not require the command to be running.

## Options

- `--format FORMAT`: built-in output, `json`, or a Go template.

## See Also

[pman-ls(1)](./pman-ls.1.md), [pman-compose-inspect(1)](./pman-compose-inspect.1.md)
