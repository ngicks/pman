# pman-ls(1)

## Name

`pman ls` - list stored commands

## Synopsis

```text
pman ls [--all] [--quiet] [--label KEY=VALUE] [--format FORMAT]
```

## Description

Lists commands from the selected data directory. The default view omits exited
commands. Repeatable label filters are combined to narrow the result.

JSON or templates should be preferred over parsing the human-oriented table.

## Options

- `-l, --label KEY=VALUE`: filter by label. Repeatable.
- `-a, --all`: include exited and otherwise non-running commands.
- `-q, --quiet`: print only command IDs.
- `--format FORMAT`: built-in table, `json`, or a Go template.

## Examples

```sh
pman ls
pman ls --all --label role=worker
pman ls --quiet --label pman.compose.project=myproject
```

## See Also

[pman-inspect(1)](./pman-inspect.1.md), [pman-compose-ls(1)](./pman-compose-ls.1.md)
