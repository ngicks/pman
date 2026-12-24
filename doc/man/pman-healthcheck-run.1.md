# pman-healthcheck-run(1)

## Name

`pman healthcheck run` - probe a running command once and record its health

## Synopsis

```text
pman healthcheck run ID|NAME
```

## Description

Runs the healthcheck probe of a running command once, records the result in
the command's health, and carries out the command's on-failure action when the
command turns unhealthy. A command with a startup probe gets that probe instead
until its startup is over. `healthcheck run` exits 0 when the probe passed. Otherwise it prints
the command's health status to standard output and exits 1. The status is
`starting` or `unhealthy`, or `healthy` when a failed probe leaves a healthy
command's failing streak below the retries.

A command gets a healthcheck from the `--health-*` flags of
[pman-create(1)](./pman-create.1.md) and [pman-run(1)](./pman-run.1.md), or
from the `healthcheck` key of [pman-compose(5)](./pman-compose.5.md). A
command without a healthcheck, a command that is not running, and an unknown
command are errors, and `healthcheck run` exits 1 with a message.

## Health

The health of a command belongs to its current run. A run starts `starting`.
A probe that passes makes the command `healthy` and resets its failing streak.
A probe that fails adds one to the failing streak, and a streak that reaches the
retries makes the command `unhealthy`. While the command is still `starting`, a
probe that fails within the start period after the run started is recorded but
does not count. Every new run starts `starting` again. A restart under the
restart policy starts a new run too. A command that is not running has no health.

A probe passes when it exits 0 within its timeout. pman runs the probe argv in
the command's working directory with the environment of a stop command. That
environment holds the command's environment, the `PMAN_*` variables that
describe the command, and `PMAN_MAIN_PID`. `PMAN_MAIN_PID` holds the PID of the
command's process. pman looks up a
program name without a slash in the `PATH` of that environment. The probe runs
in a process group of its own, and a probe that runs out of its timeout gets `SIGKILL` on its
whole group. The health keeps the last 5 probes with their exit code and the
first 4096 bytes of their combined output. `--health-max-log-count` and
`--health-max-log-size` (compose `max_log_count` and `max_log_size`) change
these limits, and 0 removes a limit. pman rewrites the whole health of the
command at every probe, so an unlimited log makes each probe of a long run
slower than the one before.

A change of the health status appends a `health_status` event to the event log
(see [pman-events(1)](./pman-events.1.md)).

## Startup Probe

A startup probe holds the regular probe back until a slow command has started.
The `--health-startup-cmd` flag of `create` and `run` and the `startup_test` key
of compose set it.

Each run begins with the startup probe. The command stays `starting` while the
startup lasts. The startup is over once `--health-startup-success` startup
probes have passed. The regular probe runs from then on, and its first pass
makes the command `healthy`.

A failed startup probe does not add to the failing streak. pman restarts the
command as [pman-restart(1)](./pman-restart.1.md) does, whatever its restart
policy and its on-failure action, once `--health-startup-retries` startup probes
have failed. The new run begins with the startup probe again.

Passes and failures add up over the run. A failure between two passes does not
start the count over, and neither does a pass between two failures.

The start period counts from the start of the run, not from the end of the
startup.

## On-Failure Actions

The `--health-on-failure` flag of `create` and `run` and the `on_failure` key
of compose choose what happens to a command that turns unhealthy:

- `none`: the command keeps running. This is the default.
- `kill`: pman sends `SIGKILL` to the command. The restart policy does not
  start it again.
- `stop`: pman stops the command as [pman-stop(1)](./pman-stop.1.md) does.
  The restart policy does not start it again.
- `restart`: pman restarts the command as
  [pman-restart(1)](./pman-restart.1.md) does, whatever its restart policy.

Every probe that finds the command unhealthy carries out the action again. A
probe carries out no action when the command was stopped or restarted while the
probe ran. The run that turned unhealthy has ended by then.

When the action fails, `healthcheck run` prints the health status and the error
and exits 1.

## Timers

A timer runs `pman healthcheck run` for each running command with a
healthcheck, once every interval. The interval depends on the phase of the
healthcheck:

- During the startup, the timer fires every `--health-startup-interval`.
- While the command is `starting` within the start period, the timer fires every
  `--health-start-interval`.
- Otherwise the timer fires every `--health-interval`.

A command has one timer at a time. The probe that a timer fires replaces the
timer when the command has moved on to another phase. The first probe of the new
phase comes one interval of that phase later. The end of the start period
therefore takes effect at the next probe, up to one start interval late.

A restart under the restart policy starts a new run without a new timer. The
timer of the earlier run stays until its next probe, which finds the new run and
replaces the timer. The startup interval and the start interval therefore take
effect up to one `--health-interval` after such a restart. `pman restart` has no
such delay.

A start schedules the timer once the command
runs. Stopping or removing the command removes the timer before the command
stops. A probe fired during the stop therefore cannot restart the command. A
stop that fails schedules the timer of the still running command again. A timer
that finds its command not running removes itself. That last run of
`pman healthcheck run` exits 1 like any run on a command that is not running.
Its systemd service unit may then stay in the failed state. pman resets a
failed unit of the command before it schedules the next timer. A healthcheck with
`--health-interval disable` (compose `interval: disable`) gets no timer.

The `healthcheck_scheduler` key of the pman config file chooses what keeps the
timers:

- `systemd` (default): each timer is a transient systemd timer unit named
  `pman-healthcheck-<id>`, created with `systemd-run`. The timer of the startup
  is named `pman-healthcheck-<id>-startup`, and the timer of the start interval
  `pman-healthcheck-<id>-start`. pman talks to the user's
  service manager, or to the system's when it runs as root. pman removes a
  timer by stopping the timer unit and waiting for that stop. pman also asks
  the service manager to stop the service unit of a probe in progress and does
  not wait for that stop. The probe therefore may still run for a moment after
  the timer is gone.
- `none`: pman keeps no timer. Only an explicit `pman healthcheck run` probes a
  command.

A start whose timer cannot be scheduled still succeeds. `start`, `run`,
`restart`, and the compose verbs that start commands print a warning to
standard error as soon as the start finds the failure. The compose verbs print
one warning per distinct error at once. After they finish, they name the other
commands that failed with the same error.

The timer runs pman with the `--data-dir`, `--runtime-dir`, and
`--transient-store` values of the process that started the command, and with the
absolute path of its config file as `--config` when that path came from
`--config` or `$PMAN_CONF`. The timer passes on the `PATH`, `HOME`, `XDG_*`, and
`PMAN_*` variables of that process's environment. It does not pass on the other
variables. It sets `PMAN_TRANSIENT_STORE` to the store of the command.

Each probe writes to the state database. The transient store of
[pman(1)](./pman.1.md) keeps the writes of a frequent healthcheck off the disk
when the runtime directory is on a tmpfs.

## Examples

```sh
pman run --name web --health-cmd 'curl -fsS http://localhost:8080/health' \
  --health-interval 10s -- ./web
pman run --name db --health-cmd pg_isready --health-startup-cmd 'test -S /run/db.sock' \
  --health-startup-interval 1s --health-startup-retries 60 -- ./db
pman healthcheck run web
pman inspect --format '{{health .Health}}' web
```

## See Also

[pman-create(1)](./pman-create.1.md), [pman-run(1)](./pman-run.1.md),
[pman-wait(1)](./pman-wait.1.md), [pman-inspect(1)](./pman-inspect.1.md),
[pman-compose(5)](./pman-compose.5.md)
