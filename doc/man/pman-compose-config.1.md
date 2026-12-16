# pman-compose-config(1)

## Name

`pman compose config` - validate and render canonical compose configuration

## Synopsis

```text
pman compose [selection flags] config
```

## Description

Loads the selected compose file, applies interpolation, resolves work and
command directories, merges the top-level and command `env_file` and `env`
into each command's `env`, validates dependency and runtime fields, and prints
canonical YAML. The output has no top-level `env` or `env_file`.

The output is a valid compose file that produces the same desired plan when fed
back to pman. It is useful for reviewing interpolation and path resolution
before `up`, and for diagnosing why a configuration hash changed.

Canonical environment output contains explicitly declared command environment,
not the entire host environment used during interpolation.

## Selection Flags

Uses the compose selection flags documented in
[`pman compose`](./pman-compose.1.md): `-f, --file`,
`-p, --project-name`, and `-w, --workdir`.

## Examples

```sh
pman compose config
pman compose -f ./deploy/cmd-compose.yaml config > resolved.yaml
```

## See Also

[pman-compose(1)](./pman-compose.1.md), [pman-compose-create(1)](./pman-compose-create.1.md)
