# pman-compose(1)

## Name

`pman compose` - reconcile and operate groups of managed commands

## Synopsis

```text
pman compose [selection flags] SUBCOMMAND [arguments...]
```

## Project Selection

Compose projects are identified by the pair `(effective workdir, project
name)`, not by project name alone. Commands created from a compose file carry
labels recording that pair, their service name, source file, and normalized
configuration hash. They also record normalized `after` metadata so project-only
lifecycle operations can reconstruct dependency order without loading the file.

- `-f, --file PATH`: load a specific file.
- `-f, --file PROJECT`: resolve a named file under pman's config `compose/`
  directory.
- no `-f, --file`: discover `cmd-compose.yaml` or `cmd-compose.yml` in the current
  directory when a subcommand needs a file; some read/lifecycle operations can
  instead select an already stored project.
- `-p, --project-name NAME`: override top-level `name:`.
- `-w, --workdir DIR`: override the effective work directory.

The effective workdir is a real path: pman resolves every symlink in it. A
project directory that is reached through a symlink is the same project as the
directory the symlink points to. pman resolves the directory of the compose file
the same way. It does not follow a compose file that is itself a symlink. For a
directory that no longer exists, pman resolves the part of the path that still
exists.

A different compose file cannot silently take ownership of the same
`(workdir, project)` pair. Use a different project name to resolve a collision.

## Options

- `--parallel N`: stop at most N replicas at once in `stop`, `down`, and
  `restart`. `-1` removes the limit. The default is 4. A replica holds its slot
  from its `stop_pre` hook through its `stop_post` hook. The limit counts the
  stops of one invocation. Several invocations may run at once. Each of them
  stops up to N replicas. `0` and values below `-1` fail the invocation before
  any replica stops. Every compose subcommand accepts the flag. Only `stop`,
  `down`, and `restart` read it.

## Environment

- `PMAN_COMPOSE_PARALLEL_LIMIT`: the limit that applies when `--parallel` is
  not given. It takes the same values as `--parallel`. An explicit `--parallel`
  overrides it.

## Compose File

The compose file format is documented in
[pman-compose(5)](./pman-compose.5.md). In short, a compose file declares a
project name, an effective work directory, an environment shared by every
command, command definitions, dependencies, and optionally a `mux:` dashboard
section.

```yaml
name: example
work_dir: .
env: ["LOG_LEVEL=info"]
commands:
  api:
    dir: .
    args: ["./api", "--listen", ":8080"]
    env: ["MODE=dev", "PATH"]
    env_file:
      - path: ${PMAN_COMPOSE_DIR}/.env
        required: false
    labels: {role: api}
    restart_policy: on-failure:5
    stop_signal: SIGTERM
    tty: false
    scrollback_bytes: 1048576
    log_driver: k8s-file
    log_opts: {max-size: 10MiB, max-file: "3"}
    after:
      db: {condition: started}
```

Arguments are argv entries, not shell source. Paths resolve relative to the
effective work directory. Interpolation uses `${VAR}`, `${VAR:-default}`,
`${PMAN_COMPOSE_DIR}`, and related compose-style forms.

The host environment is available while interpolating, but only values
declared by `env_file` or `env` are stored when a command declares environment
entries. The top-level `env_file` and `env` apply to every command, and a
command's own `env_file` and `env` override them. A bare `env` key such as
`PATH` copies its current value. This matters
for interactive shells and executables found through `PATH`.

## Reconciliation

`create` and `up` normalize each desired command and compare its configuration
hash with stored project commands:

- absent command: create it;
- matching hash: leave it unchanged;
- changed hash: stop if necessary, remove, and recreate it;
- stored command absent from the file: orphan; retained unless explicitly
  removed.

Dependency edges control start and stop ordering. Start includes recursive
dependencies of named commands and observes `after.condition`. Stop/down of a
named command includes recursive dependents and uses reverse dependency order.
Independent work runs concurrently and failures are aggregated where possible.
`--parallel` bounds how many replicas stop at once.

## Commands

[config](./pman-compose-config.1.md), [create](./pman-compose-create.1.md),
[up](./pman-compose-up.1.md), [start](./pman-compose-start.1.md),
[stop](./pman-compose-stop.1.md), [restart](./pman-compose-restart.1.md),
[down](./pman-compose-down.1.md), [scale](./pman-compose-scale.1.md),
[ps](./pman-compose-ps.1.md),
[status](./pman-compose-status.1.md), [ls](./pman-compose-ls.1.md),
[inspect](./pman-compose-inspect.1.md),
[logs](./pman-compose-logs.1.md), [events](./pman-compose-events.1.md),
[attach](./pman-compose-attach.1.md),
[send-keys](./pman-compose-send-keys.1.md),
[capture-screen](./pman-compose-capture-screen.1.md),
[signal](./pman-compose-signal.1.md), [wait](./pman-compose-wait.1.md),
[mux](./pman-compose-mux.1.md) (subcommands: `up`, `down`, `ls`, `cycle-scale`),
[resource](./pman-compose-resource.1.md) (subcommands: `get`, `set`, `unset`).

## See Also

[pman(1)](./pman.1.md), [pman-compose(5)](./pman-compose.5.md),
[pman-compose-up(1)](./pman-compose-up.1.md)
