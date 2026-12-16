# pman-compose-up(1)

## Name

`pman compose up` - reconcile and start compose commands

## Synopsis

```text
pman compose [selection flags] up [--remove-orphan] [--progress MODE] [--mux] [--scale N]
    [COMMAND...]
```

## Description

Performs `compose create` followed by dependency-aware start. The operation is
detached: it returns after start processing and does not attach to command
output.

When command names are supplied, reconciliation targets those names and start
pulls in their recursive dependencies. Dependencies run in topological layers;
independent commands start concurrently. An `after` condition controls whether
a dependent waits for its prerequisite to start, complete, or complete
successfully.

Stopped stored project commands absent from the file can be removed during
reconciliation. Progress output can be selected explicitly for deterministic CI
logs.

Failures are aggregated so unrelated commands can still be attempted.

Up runs the hooks of [`compose create`](./pman-compose-create.1.md) and then
the hooks of [`compose start`](./pman-compose-start.1.md). A replica whose
create or recreate failed is not started. This includes a new replica whose
`create_post` failed under `on_error: fail` after its create. Up reports such
a replica as skipped with the failure. The start of its command fails and
blocks the commands that depend on it. Like `compose create`, up removes the
hook commands that the failed hooks of a removed replica left. See
[Lifecycle Hooks](./pman-compose.5.md#lifecycle-hooks).

## Selection Flags

Uses the compose selection flags documented in
[`pman compose`](./pman-compose.1.md): `-f, --file`,
`-p, --project-name`, and `-w, --workdir`.

## Options

- `--remove-orphan`: remove stopped orphan commands before reconciliation.
  Running orphans are skipped.
- `--progress auto|tty|json|quiet`: progress output mode. `auto` chooses TTY
  output on terminals and JSON otherwise. Hook runs have records of their own;
  see [Progress Output](./pman-compose.5.md#progress-output).
- `--mux`: after a successful up, open the multiplexer dashboard described by
  the compose file's `mux:` section, so one command both brings the project up
  and shows its layout. The dashboard opens at layout 0 instead of cycling, so
  re-running `up --mux` keeps the same layout; cycling stays with
  [`pman compose mux up`](./pman-compose-mux.1.md). A project whose file has
  no `mux:` section is brought up as usual and the dashboard is skipped with a
  warning.
- `--scale N`: create and start only replica N (1-based) of exactly one COMMAND.
  N must lie within the command's declared `scale`. Its `after` dependencies are
  still brought up in full, and surplus replicas left by a scale-down are kept.

## Examples

```sh
pman compose up
pman compose up api
pman compose up --scale 2 worker
pman compose --project-name preview up --remove-orphan
```

## See Also

[pman-compose-create(1)](./pman-compose-create.1.md), [pman-compose-start(1)](./pman-compose-start.1.md)
