# pman-compose(5)

## Name

`pman compose` file - define a project of managed commands

## Format

A compose file is a YAML document. `pman compose` discovers
`cmd-compose.yaml` or `cmd-compose.yml` in the current directory unless a file
is selected with `pman compose -f`.

```yaml
name: example
work_dir: .
env_file:
  - path: ${PMAN_COMPOSE_DIR}/shared.env
env:
  - LOG_LEVEL=info
commands:
  api:
    dir: services/api
    args: ["./api", "--listen", "${API_ADDR:-:8080}"]
    env_file:
      - path: ${PMAN_COMPOSE_DIR}/.env
      - path: .env.local
        required: false
    env:
      - MODE=dev
      - PATH
    labels:
      role: api
    restart_policy: on-failure:5
    stop_signal: SIGTERM
    stop_grace_period: 30s
    tty: false
    scrollback_bytes: 1048576
    log_driver: k8s-file
    log_opts:
      max-size: 10MiB
      max-file: "3"
    after:
      db:
        condition: started
mux:
  driver:
    name: tmux
  layouts:
    - name: main
      root:
        command: api
```

Unknown YAML fields are ignored with a warning.

## Top-Level Fields

- `name`: project name. Required unless `--project-name` is passed.
- `work_dir`: effective project work directory. Defaults to the current
  directory. `--workdir` overrides it. pman resolves symlinks in it. A relative
  value starts from the real path of the current directory.
- `env_file`: ordered list of dotenv files shared by every command. It takes
  the same items as the command field of the same name.
- `env`: ordered list of `KEY=VALUE` assignments or bare `KEY` entries shared
  by every command. It takes the same entries as the command field of the same
  name.
- `commands`: map from command name to command definition.
- `mux`: optional dashboard layout used by `pman compose mux`; see
  [pman-mux(5)](./pman-mux.5.md) and [Mux Section](#mux-section) below.

Project and command names must be 1 to 63 characters, must not start with `.`
or `-`, must not contain whitespace or path separators, and may contain only
`A-Za-z0-9._-`.

Paths are resolved relative to the effective `work_dir` after interpolation.
Absolute paths are cleaned and used as-is.

## Command Fields

- `dir`: working directory for the command. Defaults to the effective
  `work_dir`.
- `args`: argv array to execute. Required and not interpreted as shell source.
- `env_file`: ordered list of dotenv files.
- `env`: ordered list of `KEY=VALUE` assignments or bare `KEY` entries.
- `import_host_env`: whether the host environment is imported as the command's
  base environment. Defaults to `true`.
- `inject_env`: whether pman injects `PMAN_DATA_DIR`, `PMAN_RUNTIME_DIR`,
  `PMAN_TRANSIENT_STORE`, `PMAN_CMD_DATA_DIR`, `PMAN_CMD_ID`, and `PMAN_CMD_NAME`. Defaults to
  `true`. `PMAN_CMD_NAME` holds the replica's command name, such as
  `<workdir-hash>-<project>-web-1`, so it differs per replica.
- `labels`: user metadata. Keys starting with `pman.compose.` are reserved.
- `restart_policy`: `no`, `always`, `on-failure`, or `on-failure:N`.
- `stop_signal`: signal used by `pman stop` when no signal override is given.
- `stop_grace_period`: time a stop waits after the stop signal before it sends
  `SIGKILL`. Give integer seconds or a Go duration such as `1m30s`. The value
  must be positive. A stop waits 10 seconds when the key is absent. The
  `--timeout` option of `pman stop`, `pman restart`, `compose stop`,
  `compose down`, and `compose restart` overrides it for one invocation. The
  grace period also bounds the `stop` command, so the stop of a command with
  `stop` can take up to twice the grace period before `SIGKILL`.
- `stop`: argv run before the stop signal is sent. Write it as an argv list or
  as a mapping with `args`. The args are interpolated like `args`. A stop runs
  this command first, for at most `stop_grace_period`, in the command's `dir`.
  `PMAN_MAIN_PID` in its environment holds the pid of the command's own
  process; see [Environment](#environment). Once the stop command exits or
  runs out its time, pman kills its process group. pman then sends the stop
  signal when anything in the command's process group is still running, and
  `SIGKILL` one more `stop_grace_period` later.
  [pman-stop(1)](./pman-stop.1.md) describes the sequence.
- `tty`: whether the command runs behind a PTY.
- `scrollback_bytes`: scrollback buffer size in bytes. Must be non-negative.
- `log_driver`: `k8s-file` or `none`.
- `log_opts`: driver-specific logging options.
- `after`: dependency map keyed by another command name.
- `healthcheck`: probe that pman runs while the command runs. See
  [Healthchecks](#healthchecks).
- `hooks`: ordered list of lifecycle hook items. See
  [Lifecycle Hooks](#lifecycle-hooks).

Omitted runtime fields are left for pman service defaults. For current
defaults, see [pman-create(1)](./pman-create.1.md) and
[pman-run(1)](./pman-run.1.md).

## Environment

Interpolation uses the host environment plus compose path variables:

- `PMAN_COMPOSE_FILE`: absolute path of the compose file.
- `PMAN_COMPOSE_DIR`: real path of the directory containing the compose file.

These variables are interpolation-only unless explicitly copied into `env`.
`PMAN_COMPOSE_DIR` is the preferred way to reference files stored beside the
compose file, especially when `work_dir` points somewhere else.

Compose also exposes the project identity. These variables are available to
interpolation, except in `work_dir`, and pman injects them into the
environment of every command it creates:

- `PMAN_COMPOSE_WORK_DIR`: real path of the effective `work_dir`.
- `PMAN_COMPOSE_WORK_DIR_HASH`: hash of the effective `work_dir`. Every
  command name generated for the project starts with this hash.
- `PMAN_COMPOSE_PROJECT`: project name.

The hash and the project name together identify one project in one work
directory. Use them to name resources that must not collide with another copy
of the project, such as a podman network:

```yaml
commands:
  network:
    args:
      - podman
      - network
      - create
      - --ignore
      - net-${PMAN_COMPOSE_WORK_DIR_HASH}-${PMAN_COMPOSE_PROJECT}
```

Each replica of a command also receives these variables:

- `PMAN_COMPOSE_COMMAND`: command name under `commands`.
- `PMAN_COMPOSE_SCALE_INDEX`: 1-based replica index.
- `PMAN_COMPOSE_SCALE`: the command's replica count.

Injected variables are applied after `env`, so they override an `env` entry of
the same name. They are injected even when `inject_env` is `false`.

The `stop` command runs with the environment of its command. pman sets
`PMAN_DATA_DIR`, `PMAN_RUNTIME_DIR`, `PMAN_TRANSIENT_STORE`,
`PMAN_CMD_DATA_DIR`, `PMAN_CMD_ID`, and `PMAN_CMD_NAME` for the command even when `inject_env`
is `false`, and adds
this variable:

- `PMAN_MAIN_PID`: the pid of the command's own process. It is empty when
  that process has already exited.

pman interpolates `stop` args when it loads the compose file, so write `$$`
to pass a `$` through to the shell:

```yaml
stop: [sh, -c, 'kill -INT "$$PMAN_MAIN_PID"']
```

Environment values are layered per command:

- Host environment is the base interpolation context. Compose keeps it out of
  the merged `env_file` and `env` values. The service imports it into the
  created command at create time unless `import_host_env` is `false`.
- Top-level `env_file` entries are read in list order. Each file sees the host
  environment and earlier top-level `env_file` values.
- Top-level `env` entries are applied in list order and override top-level
  `env_file` values.
- Command `env_file` entries are read in list order and override the top-level
  values. Each file sees the host environment, the top-level values, and
  earlier command `env_file` values.
- Command `env` entries are applied in list order and override every earlier
  layer.
- `args` interpolation sees the final host plus command environment.

The top-level layer uses the same rules as the command fields. Its `env_file`
paths resolve relative to the effective `work_dir`. Its paths and values see
the host environment and the compose variables listed above. `work_dir` does
not see the top-level layer.

Every command stores the top-level values together with its own values. A
change that affects a command's merged environment or interpolated fields
changes its configuration hash. A top-level value that a command overrides
leaves that command unchanged. `pman compose config` prints the top-level values merged into
the `env` of each command and prints no top-level `env` or `env_file`.

```yaml
name: api
env_file:
  - path: ${PMAN_COMPOSE_DIR}/shared.env
env:
  - MODE=dev
commands:
  api:
    args: [./api]
    env:
      - MODE=debug
  worker:
    args: [./worker, --mode, "${MODE}"]
```

`api` runs with `MODE=debug`. `worker` runs with `MODE=dev`. Both receive the
values of `shared.env`.

An `env_file` item may be a mapping:

```yaml
env_file:
  - path: ${PMAN_COMPOSE_DIR}/.env
    required: false
```

`required` defaults to `true`. Missing optional files are skipped.

A bare `env` entry copies the value from the host environment or from the
`env_file` values merged so far when present. A bare command `env` entry also
sees the top-level values. If the key is not defined, it is skipped.

```yaml
env:
  - PATH
  - MODE=${MODE:-dev}
  - COMPOSE_DIR=${PMAN_COMPOSE_DIR}
```

Example using compose-relative files while running commands from a separate
workspace:

```yaml
name: api
work_dir: ${PMAN_COMPOSE_DIR}/../workspace
commands:
  api:
    dir: api
    args:
      - ./api
      - --config
      - ${PMAN_COMPOSE_DIR}/config/api.yaml
    env_file:
      - path: ${PMAN_COMPOSE_DIR}/env/api.env
```

## Interpolation

String fields that support interpolation include `work_dir`, command `dir`,
`args`, `env_file.path` and `env` values at both levels, `log_opts.path`,
`healthcheck.test` and `healthcheck.startup_test`, and the `args` of hook events.

Supported forms are compose-style variable expressions such as:

- `${VAR}`
- `${VAR:-default}`
- `${VAR-default}`
- `${VAR:?message}`
- `${VAR?message}`
- `${VAR:+replacement}`
- `${VAR+replacement}`

`$$` stands for a literal `$`.

## Dependencies

`after` declares command dependencies:

```yaml
commands:
  api:
    args: ["./api"]
    after:
      db:
        condition: started
```

Allowed conditions are:

- `completed`: dependency must stop before this command starts. This is the
  default.
- `running`: dependency must reach the running state.
- `completed_successfully`: dependency must stop with a zero exit code.
- `healthy`: every replica of the dependency must turn `healthy`. The
  dependency must have a healthcheck; a file whose dependency has none, or has
  a disabled one, is rejected. A replica that turns `unhealthy` or whose run
  ends before it turns `healthy` fails the dependent command.

A command cannot depend on itself. Dependency targets must exist, and cycles are
rejected.

`compose up` waits for the `healthy` condition without a timeout. Only a probe
moves a replica to `healthy`. When nothing fires the probes, `up` waits until a
`pman healthcheck run` of each replica passes or the verb is interrupted. That
happens with `interval: disable` and with the `none` value of the
`healthcheck_scheduler` config file key.

## Healthchecks

`healthcheck` gives a command a probe:

```yaml
commands:
  db:
    args: [./db]
    healthcheck:
      test: ["CMD", "pg_isready", "-h", "localhost"]
      interval: 10s
      timeout: 5s
      retries: 3
      start_period: 30s
      on_failure: restart
  api:
    args: [./api]
    after:
      db:
        condition: healthy
```

The keys are:

- `test`: the probe. Required unless `disable` is `true`. Write it in one of
  these forms:
  - `["CMD", PROGRAM, ARGS...]`: the probe argv.
  - `["CMD-SHELL", "COMMAND"]`: runs as `sh -c COMMAND`.
  - `["NONE"]`: the command gets no healthcheck.
  - a plain string: the same as `CMD-SHELL`.
- `interval`: time between two probes. Defaults to 30 seconds. `disable`
  schedules no timer. `pman healthcheck run` then probes the command only when
  you run it.
- `timeout`: time one probe may run before it fails. Defaults to 30 seconds.
- `retries`: consecutive failed probes that make the command `unhealthy`.
  Defaults to 3. The value must be at least 1.
- `start_period`: time after the start of a run during which a failed probe of
  a `starting` command does not count. Defaults to 0.
- `start_interval`: time between two probes while the command is `starting`
  within the start period. Defaults to `interval`. It has no effect without a
  `start_period`.
- `on_failure`: action on a command that turns `unhealthy`: `none` (default),
  `kill`, `stop`, or `restart`.
- `startup_test`: the startup probe, in the forms of `test`. It runs in place of
  `test` until it has passed, and the command stays `starting` meanwhile.
  `["NONE"]` sets no startup probe. The other `startup_*` keys require
  `startup_test`.
- `startup_interval`: time between two startup probes. Defaults to 30 seconds.
- `startup_timeout`: time one startup probe may run before it fails. Defaults to
  30 seconds.
- `startup_retries`: failed startup probes of a run that restart the command,
  whatever its restart policy. The default 0 never restarts it.
- `startup_success`: passed startup probes of a run that end the startup. The
  default 0 ends it at the first one.
- `max_log_count`: number of probes the health log keeps. Defaults to 5. 0 keeps
  every probe of the run.
- `max_log_size`: bytes of output the health log keeps of each probe. Defaults
  to 4096. 0 keeps the whole output.
- `disable`: `true` gives the command no healthcheck. It cannot be combined
  with a `test` other than `["NONE"]`.

Durations are integer seconds or a Go duration such as `1m30s`. Unknown keys
under `healthcheck` are ignored with a warning.

The probe runs in the command's `dir`. It gets the environment that the `stop`
command gets, and `PMAN_MAIN_PID` holds the pid of the command's process. pman
interpolates `test` and `startup_test` when it loads the compose file, so write `$$` for a variable
that the probe's shell reads when it runs:

```yaml
healthcheck:
  test: ["CMD-SHELL", 'kill -0 "$$PMAN_MAIN_PID"']
```

[pman-healthcheck-run(1)](./pman-healthcheck-run.1.md) describes the health
model, the on-failure actions, and the timers.

## Logging

`log_driver` may be:

- `k8s-file`: store Kubernetes-style log records.
- `none`: do not store command output.

For `k8s-file`, supported `log_opts` include:

- `path`: log file path. Relative paths resolve from `work_dir`.
- `max-size`: maximum log file size before rotation.
- `max-file`: number of rotated files to retain.

`none` does not accept log options.

## Reconciliation

`pman compose create` and `pman compose up` normalize each command and hash
the resulting configuration. Existing project commands are compared by stored
labels:

- absent command: create it;
- matching hash: leave it unchanged;
- changed hash: stop if needed, remove, and recreate it;
- stored command absent from the file: orphan.

Orphans are retained unless `--remove-orphan` is used or `compose down` removes
the selected project.

The hash covers `hooks` and the order of their items. Editing a hook therefore
recreates the command. The hash also covers `healthcheck`, so editing the
healthcheck recreates the command too. [Lifecycle Hooks](#lifecycle-hooks) lists the hooks a
recreate runs.

## Lifecycle Hooks

`hooks` lists items that run commands around the lifecycle steps of each
replica: create, start, stop, and remove. compose stores the hooks in the
configuration of each replica as its lifecycle hooks. The compose verbs listed
under [Verbs and Events](#verbs-and-events) and the plain `pman` verbs run
them. [pman-lifecycle-hooks(5)](./pman-lifecycle-hooks.5.md) describes
lifecycle hooks of any command.

```yaml
commands:
  web:
    args: [./web]
    hooks:
      - name: migrate
        create_post: [./migrate, up]
      - name: notify
        start_post:
          args: [./notify, started]
          on_error: continue
```

### Hook Items

An item has these fields:

- `name`: required. A hook name follows the rules for command names and must
  be unique within the command.
- `resource`: optional resource key. See [Resources](#resources).
- `create_pre`, `create_post`, `start_pre`, `start_post`, `stop_pre`,
  `stop_post`, `remove_pre`, `remove_post`: the events of the item. An item
  sets at least one event.

An event is either an argv list or a mapping:

```yaml
create_pre: [./prepare, --fast]
create_post:
  args: [./prepare, --check]
  on_error: ignore
```

- The argv list form uses `on_error: fail`.
- The mapping form takes `args` and `on_error`. `args` must not be empty.

`args` is argv and is not interpreted as shell source. Use `[sh, -c, CODE]` to
run shell code. Unknown keys in an item or in an event mapping are ignored with
a warning. `pman compose config` prints every event in the mapping form with
`on_error` filled in.

An event fails when its command exits with a non-zero code or ends without an
exit code. `on_error` decides what a failure does:

- `fail`: the default. The failure ends the operation for the replica with an
  error. A failing `create_pre`, `start_pre`, `stop_pre`, or `remove_pre`
  skips the step that follows it. A failing `create_post`, `start_post`,
  `stop_post`, or `remove_post` fails after its step has happened.
- `continue`: the operation goes on. Progress output reports the failure as a
  warning.
- `ignore`: the operation goes on. Progress output reports the failure as
  ignored. A failed release under `ignore` drops the resource value as if the
  release had worked.

The items that set an event run one after another in the order of the `hooks`
list. Different replicas can run their hooks at the same time. Interrupting the
compose verb stops the hook that is running.

### Resources

An item with `resource` acquires a resource for each replica and stores a value
for it. The resource key follows the rules for command names and must be unique
within the command. A resource item sets exactly one acquire event, at most one
release event, and no other event. The release event must match the acquire
event:

- An acquire at `create_pre` or `create_post` pairs with a release at
  `remove_pre` or `remove_post`.
- An acquire at `start_pre` or `start_post` pairs with a release at `stop_pre`
  or `stop_post`.

When the acquire event exits with code 0, pman takes the last line of its
stdout that is not blank, trims the surrounding white space, and stores the
result as the value of the resource for the replica. pman does not read
stderr. An acquire that prints nothing to stdout stores an empty value. Each
acquire replaces the value stored before it.

Both events find the stored value in `PMAN_COMPOSE_RESOURCE_VALUE` and
`PMAN_RESOURCE_VALUE`. The variables are empty when no value is stored. A release that exits with code 0
drops the value. A release that fails under `on_error: fail` or
`on_error: continue` keeps the value, and its error names the value.

pman never releases a resource on its own. A value is dropped by a release
event that exits with code 0, by a failed release under `on_error: ignore`, or
by [`pman compose resource unset`](./pman-compose-resource.1.md). A value
without a release event stays until `unset` drops it. Plain `pman stop`,
`pman restart`, and `pman rm` of a replica run its release events like the
compose verbs do. The hooks own whatever the value names, such as a directory
or a port.
[`pman compose down`](./pman-compose-down.1.md) runs the stored release
of a value whose replica is gone. It also runs the stored `stop_pre` or
`stop_post` release of a replica it removes without stopping it. A recreate
and the removal of a surplus replica run these stop releases the same way.

[`pman compose resource get`](./pman-compose-resource.1.md) prints a value.

### Intermediate Commands

The hooks of a replica create two kinds of pman commands: exec commands and
holders. Together they are the intermediates of the replica. In the names
below, `<replica>` is the pman command name of the replica. The `NAME` column
of `pman compose ps` shows it.

- An exec command runs one event of one item. Its name is
  `<replica>.hook.<item>.<event>`. It runs in the working directory of the
  replica with the environment of the replica, without a PTY, with
  `restart_policy: no` and the `k8s-file` log driver. pman removes it when
  the event succeeds. A failed event keeps it under every `on_error`. Read
  the failure with `pman logs <replica>.hook.<item>.<event>` or
  `pman inspect`. The next run of the same event for the same replica
  replaces it. A verb that removes the replica also removes every exec command
  of the replica that is not running. A recreate, the removal of a surplus
  replica, `--remove-orphan`, `compose down`, and `pman rm` all remove a
  replica.
- A holder keeps one resource value. Its name is `<replica>.res.<key>`. pman
  never starts it. A holder outlives its replica. A `remove_post` release and
  a later `compose down` still find the value.

Intermediates carry the labels `pman.lifecycle.intermediate` and
`pman.lifecycle.owner` that
[pman-lifecycle-hooks(5)](./pman-lifecycle-hooks.5.md) describes. compose
adds `pman.compose.hooks.project`, `pman.compose.hooks.workdir`,
`pman.compose.resource.command`, and `pman.compose.resource.scale-index`
in place of `pman.compose.project` and `pman.compose.workdir`. The compose
verbs that act on the commands of a project never select them. They appear in
these listings:

- `pman ls` lists holders and running exec commands. `pman ls --all` also
  lists the exec commands of failed events.
- [`pman compose ps`](./pman-compose-ps.1.md) lists both kinds under their
  project, with `KIND` and `OWNER` columns.
- [`pman compose ls`](./pman-compose-ls.1.md) counts them in
  `INTERMEDIATES`.

### Verbs and Events

Each replica runs the events of its own hooks. Each entry below lists the
events in the order they run, with the step between them.

- `compose create` and `compose up` run `create_pre`, create, `create_post` for
  every new replica.
- They recreate a changed replica in two parts. The old replica runs
  `stop_pre`, stop, `stop_post` when it is starting or running, and then
  `remove_pre`, removal, `remove_post`. An old replica that was neither
  starting nor running then runs its stored `stop_pre` or `stop_post`
  releases. The new replica runs `create_pre`, create, `create_post`.
- They remove a surplus replica of a scale-down the same way. It runs
  `stop_pre`, stop, `stop_post` when it is starting or running, and then
  `remove_pre`, removal, `remove_post`. A surplus replica that was neither
  starting nor running then runs its stored `stop_pre` or `stop_post`
  releases.
- With `--remove-orphan`, every stopped orphan runs `remove_pre`, removal,
  `remove_post`. A running orphan is skipped and runs no hooks.
- `compose start` and `compose up` run `start_pre`, start, `start_post` for
  every replica that is neither starting nor running. `compose up` does not
  start a replica whose create or recreate failed in the same run, and runs no
  start hooks for it.
- `compose stop` runs `stop_pre`, stop, `stop_post` for every starting or
  running replica.
- `compose restart` runs `stop_pre`, stop, `stop_post` for every starting or
  running replica. It then runs `start_pre`, start, `start_post` for every
  replica. A replica whose stop hook failed is not started.
- `compose down` runs `stop_pre`, stop, `stop_post` for every starting or
  running replica. A `stop_pre` or `stop_post` release that failed runs once
  more after every stop when its replica has stopped. Down then runs
  `remove_pre`, removal, `remove_post` for every replica. After the remove
  hooks, down runs the stored `stop_pre` or `stop_post` release of every
  replica it removed without stopping it.
  [pman-compose-down(1)](./pman-compose-down.1.md) describes the retry and
  the stored releases it runs.
- `compose scale` runs the hooks of `compose up` for the commands it names.

A replica that a verb leaves unchanged runs no hooks.

Each replica stores the hooks it was created with in its configuration. The
start, stop, and remove events always come from that copy. `compose start`,
`compose stop`, `compose restart`, and `compose down` therefore run them
without a compose file. A recreate runs the old hooks of the replica it
replaces. The create events come from the compose file.

Editing a hook changes the configuration hash. The next `compose create` or
`compose up` recreates the command. The old replica runs its stored stop and
remove events. The new replica runs the edited create events, and `compose up`
also runs its edited start events.

Plain `pman start`, `pman stop`, `pman restart`, and `pman rm` run
the stored hooks of a compose replica as they do for any command. See
[pman-lifecycle-hooks(5)](./pman-lifecycle-hooks.5.md). A restart by
`restart_policy` runs no hooks.

### Hook Environment

A hook command runs with the environment of its replica. That environment
includes `PMAN_COMPOSE_WORK_DIR`, `PMAN_COMPOSE_WORK_DIR_HASH`,
`PMAN_COMPOSE_PROJECT`, `PMAN_COMPOSE_COMMAND`,
`PMAN_COMPOSE_SCALE_INDEX`, and `PMAN_COMPOSE_SCALE`, as described under
[Environment](#environment). pman adds these variables:

- `PMAN_COMPOSE_HOOK_NAME` and `PMAN_LIFECYCLE_HOOK_NAME`: the `name` of
  the item.
- `PMAN_COMPOSE_HOOK_EVENT` and `PMAN_LIFECYCLE_HOOK_EVENT`: the event that
  runs, such as `start_pre`.
- `PMAN_COMPOSE_RESOURCE_KEY` and `PMAN_RESOURCE_KEY`: the `resource` key.
  pman sets them for a resource item only.
- `PMAN_COMPOSE_RESOURCE_VALUE` and `PMAN_RESOURCE_VALUE`: the stored value
  of the resource, empty when no value is stored. pman sets them for a
  resource item only.
- `PMAN_DATA_DIR`, `PMAN_RUNTIME_DIR`, and `PMAN_TRANSIENT_STORE`: the
  directories and the store selection of the pman that runs the hook. A `pman` started by the hook reaches the same store.
- `PMAN_CONF`: the absolute path of the configuration file. pman sets it
  when it runs with `--config`.
- `PMAN_CMD_ID`, `PMAN_CMD_NAME`, and `PMAN_CMD_DATA_DIR`: the ID, name,
  and data directory of the exec command. They do not name the replica.

pman interpolates hook `args` when it loads the compose file. Hook `args` see
the same variables as the `args` of the command. Apart from
`PMAN_COMPOSE_WORK_DIR`, `PMAN_COMPOSE_WORK_DIR_HASH`, and
`PMAN_COMPOSE_PROJECT`, the variables above do not exist at that time. `$PMAN_COMPOSE_RESOURCE_VALUE` in shell code
therefore becomes an empty string before the hook runs. Write `$$` to pass a
`$` through to the shell:

```yaml
remove_post: [sh, -c, 'rm -rf -- "$$PMAN_COMPOSE_RESOURCE_VALUE"']
```

An argv entry sees a variable only through interpolation. A hook that reads a
variable at run time needs a shell or a program that reads its environment.

### Progress Output

`compose create`, `compose up`, `compose start`, `compose stop`,
`compose restart`, `compose down`, and `compose scale` report every hook run in
their progress output. In `tty` mode, each hook run gets a line labeled
`<command> hook <item>.<event>`. The line shows the latest output of the hook
while it runs.

In `json` mode, a record of a hook run sets `hook`, `lifecycle`, `exec`, and
`scaleIndex` to the item name, the event, the exec command name, and the
replica index. Its `phase` is one of these values:

- `hook-running`: the hook command started.
- `hook-succeeded`: the hook exited with code 0.
- `hook-failed`: the hook failed under `on_error: fail`, or the verb was
  interrupted.
- `hook-warning`: the hook failed under `on_error: continue`, or under
  `on_error: fail` with `compose down --force`.
- `hook-ignored`: the hook failed under `on_error: ignore`.
- `hook-output`: one line of hook output. `line` holds the line, and `stream`
  holds `stdout` or `stderr`.

The record that ends a run carries `exitCode` when the hook exited, and
`error` when the hook failed.

`compose down` writes an `unreleased` record for each resource whose release
failed, after the rest of its progress output. It writes one whatever `on_error`
the release ran under, and writes none for a resource whose release worked on
the retry. The record sets `command` to the replica the resource is held for
and sets no `hook`, `lifecycle`, `exec`, or `scaleIndex`. It carries these
fields:

- `resource`: the resource key.
- `value`: the stored value of the resource. The field is left out when the
  value is empty.
- `error`: the error of the last run of the release.
- `retried`: `true` when down ran the release a second time and the retry
  failed too. The field is left out otherwise.

In `tty` mode each unreleased resource gets a line of its own:

```text
! <replica>: resource <key> (<value>) not released: <error>
```

The `on_error` of the release decides whether down fails.
[pman-compose-down(1)](./pman-compose-down.1.md) describes the releases
down runs and the retry.

A `stopped` record of a replica sets `forceKilled` to `true` when the stop ran
out the grace period and ended the replica with `SIGKILL`. In `tty` mode a
warning line follows the replica's `Stopped` line:

```text
! force-killed after the grace period; detached processes may survive
```

`compose stop`, `compose down`, and the recreate of a changed replica in
`compose create`, `compose up`, and `compose scale` write `stopped` records.
`compose restart` and the removal of a surplus replica write none, so their
progress output does not mark a forced kill. A forced kill does not fail the
verb. [pman-events(1)](./pman-events.1.md) describes the events that record
it in every case.

`compose up` reports the wait for a `healthy` dependency in the records of the
dependency's replicas. A `waiting` record starts the wait. A `healthy` record
ends it for a replica that turned `healthy`. An `unhealthy` record with `error`
ends it for a replica that turned `unhealthy` or whose run ended first, and
`compose up` fails. An `error` record ends it when `compose up` is interrupted
before the replica turned `healthy`. A replica that some command waits on for `healthy` gets a
`healthy` record in place of its `running` record.

`compose create` and `compose restart` write one result line per outcome to
standard output after their progress output. The other verbs write only
progress output.

### Example

```yaml
name: example
commands:
  web:
    scale: 2
    args: [./web]
    hooks:
      - name: scratch
        resource: scratch
        create_pre: [mktemp, -d]
        remove_post: [sh, -c, 'rm -rf -- "$$PMAN_COMPOSE_RESOURCE_VALUE"']
      - name: runlog
        resource: runlog
        start_pre:
          - sh
          - -c
          - 'echo "$$(pwd)/web-$$PMAN_COMPOSE_SCALE_INDEX-$$(date +%s).log"'
        stop_post:
          args: [sh, -c, 'gzip -- "$$PMAN_COMPOSE_RESOURCE_VALUE"']
          on_error: continue
      - name: notify
        start_post:
          args: [sh, -c, 'echo "web-$$PMAN_COMPOSE_SCALE_INDEX up" >> events.log']
          on_error: ignore
```

- Each replica of `web` gets a directory from `mktemp -d` before pman creates
  it. `remove_post` deletes the directory after pman removes the replica.
- Each start of a replica records a new log file path. `stop_post` compresses
  the file after the replica stops. A failed compression is reported as a
  warning and keeps the value until the next start replaces it.
- `notify` appends a line to `events.log` after each start. Its failure never
  fails the start.
- `./web` reads its own values with `pman compose resource get web scratch`
  and `pman compose resource get web runlog`.

## Mux Section

The optional `mux:` top-level field embeds a mux spec body (see
[pman-mux(5)](./pman-mux.5.md)). Leaves name compose services from the
same file's `commands:` map.

At file load time, `pman compose` applies the following static validation
rules to `mux:` leaves:

- **Unknown command**: every leaf `command` must name a key in `commands:`.
  A leaf referencing an unknown service is an error:
  ```
  mux: layout "<name>": leaf "<command>": unknown command
  ```
- **Pinned scale exceeds command scale**: a leaf with `scale: N` must satisfy
  `N <= commands.<command>.scale`. For example, pinning `scale: 3` on a command
  declared with `scale: 2` is rejected:
  ```
  mux: layout "<name>": leaf "<command>": scale 3 exceeds commands.<command>.scale 2
  ```
  A command without a `scale:` field in `commands:` normalizes to `scale: 1`.
- **Absent scale (cycle-scale target)**: a leaf with no `scale:` (or `scale: 0`)
  is a cycle-scale target and is never rejected by static validation. Live
  divergence (e.g. `pman compose scale web=5`) is handled at resolution time.

These rules are spec-vs-spec only. Live replica count changes after file load
are handled by the existing resolver, which errors on a missing live replica.

## See Also

[pman-compose(1)](./pman-compose.1.md), [pman-mux(5)](./pman-mux.5.md),
[pman-compose-mux(1)](./pman-compose-mux.1.md),
[pman-compose-resource(1)](./pman-compose-resource.1.md),
[pman-lifecycle-hooks(5)](./pman-lifecycle-hooks.5.md)
