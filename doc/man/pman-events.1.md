# pman-events(1)

## Name

`pman events` - query or follow lifecycle events

## Synopsis

```text
pman events [flags]
```

## Description

Reads pman's global on-disk event log. By default it follows new events. When
following without time bounds, historical records are skipped so the stream
begins at the current end of the log.

Event types include command lifecycle states such as `created`, `starting`,
`running`, `exited`, and `failed`. A `health_status` event records a change of
the health status of a command with a healthcheck (see
[pman-healthcheck-run(1)](./pman-healthcheck-run.1.md)).

JSON or templates are the stable formats for scripted consumption.

## Event Attributes

An event carries an optional `attrs` map of string values. The map is absent
when the event has nothing extra to report.

- `signal`: the signal number. It appears on `stopped` and `signaled` events.
- `reason`: the literal `timeout`. It appears on a `stopped` event that the
  monitor records when a stop runs out its timeout and the `SIGKILL` that
  follows reaches the command. That event carries `signal` 9. The monitor
  records at most one such event per run, whether its own deadline or the
  `SIGKILL` of `pman stop` came first. The `stopped` event of the stop
  request itself carries no `reason`. `pman signal` records no such event.
  Neither does a stop with `--signal SIGKILL`, unless an earlier stop of the
  run is still waiting out its timeout.
- `restart_count`: the decimal restart counter. It appears on the `starting`
  event of a restart, never on the first start.
- `health_status`: the new health status, `healthy` or `unhealthy`. It appears
  on `health_status` events.
- `failing_streak`: the decimal count of consecutive failed probes. It appears
  on `health_status` events.

Four attributes describe an anomaly of a run. They appear on the
run's terminal `exited` or `failed` event and are absent when nothing went
wrong. No anomaly stops the run from ending. The monitor log carries the
same warning for the output reader, the screen and the survivors, and
[`pman inspect`](./pman-inspect.1.md) lists every anomaly under the
command's `warnings`.

- `force_killed`: the literal `true`. A stop ran out its timeout and ended the
  run with `SIGKILL`. The `stopped` event with `reason` `timeout` records the
  same `SIGKILL`. A process that started a session of its own is out of reach
  of that `SIGKILL` and may still run. `pman inspect` also shows
  `force_killed` as `true` in the command's state.
- `reader_detached`: the literal `true`. The monitor's output reader was still
  blocked one second after the survivor sweep finished. A leftover process that
  kept the terminal or the output pipe open is the usual cause. Trailing output
  may be missing from the log.
- `screen_crashed`: the literal `true`. The terminal emulator that mirrors the
  screen of a TTY command crashed during the run. The command itself was
  unaffected. `pman inspect` shows the warning from the crash on, while the
  command still runs.
- `survivors_unreaped`: a decimal count. It reports the processes still alive
  when the survivor sweep gave up after its 10 second bound. After a stop's
  `SIGKILL`, it reports the processes still alive 10 seconds later.

## Options

- `--no-follow`: read existing matching entries and exit.
- `--since TIME`: lower time bound. Accepts `now`, RFC3339, or a duration
  offset such as `-5m`.
- `--until TIME`: upper time bound. Accepts the same forms as `--since`.
- `--id ID`: filter by command ID. Repeatable.
- `--type TYPE`: filter by event type. Repeatable.
- `--format FORMAT`: built-in output, `json`, or a Go template.

## Examples

```sh
pman events
pman events --no-follow --since -1h --type failed
pman events --id COMMAND_ID --format json
pman events --type health_status
```

## See Also

[pman-logs(1)](./pman-logs.1.md), [pman-compose-events(1)](./pman-compose-events.1.md)
