# pman-status(1)

## Name

`pman status` - read and write the status a command reports about itself

## Synopsis

```text
pman status set working|waiting|done [ID|NAME] [--detail TEXT]
pman status get [ID|NAME] [--format FORMAT]
pman status delete [ID|NAME]
```

## Description

A reported status is the command's own word about what it is doing, distinct
from the pman state model (`created`, `running`, `exited`, ...) which is
pman's observation of the process. It is one of `working`, `waiting`, or
`done`, plus an optional free-form detail. Case and surrounding space are
forgiven on input; anything outside that vocabulary is an error.

The status is held by the monitor of the current run and reaches it over the
command's per-command Unix socket. It is therefore per-run state: restarting the
command clears it, and it is gone once the command exits.

`ID|NAME` is optional because pman puts `PMAN_CMD_ID` into the environment
of a command it supervises, so a supervised command reports about itself with no
argument at all. A command created with `--inject-env=false` keeps the
`PMAN_CMD_ID` of an outer pman, so the argument-less form addresses that
outer command. Outside such a command, and with `PMAN_CMD_ID` unset, the
argument is required.

The project-wide read is [`pman compose status`](./pman-compose-status.1.md);
the `STATUS`, `BELL`, `DETAIL`, and `TITLE` columns of
[`pman ls`](./pman-ls.1.md) and
[`pman compose ps`](./pman-compose-ps.1.md) show the same values.

## Subcommands

### set

Set the status, replacing any previous one. `--detail` replaces the previous
detail, so omitting it on a later `set` clears it.

The command must be running: a status nobody can hold is a status that was lost,
so a command with no live monitor is an error rather than a silent no-op.

### get

Print the status. The default output is the status word alone, or the word and
its detail separated by a tab. A command that reported nothing prints nothing at
all, so empty output is itself the answer to "did it report".

Unlike `set` and `delete`, a command with no live monitor is not an error — one
that never started, has exited, or died mid-call reports nothing. Only an
unresolvable `ID|NAME` fails.

### delete

Clear the status. Like `set`, it needs a running monitor to talk to.

## Options

### set

- `--detail TEXT`: free-form detail shown beside the status. Omitting it on a
  later `set` clears the previous detail.

### get

- `--format FORMAT`: output format. Default plain text (above), `json`, or a Go
  `text/template` string. Template fields: `.Status`, `.Detail` (both strings,
  omitted from JSON when empty).

## Examples

```sh
# From inside a supervised command - no argument needed
pman status set waiting --detail "needs input"
pman status set done
pman status delete

# From outside, naming the command
pman status get my-command
pman status get my-command --format json
```

## See Also

[pman(1)](./pman.1.md),
[pman-compose-status(1)](./pman-compose-status.1.md),
[pman-ls(1)](./pman-ls.1.md)
