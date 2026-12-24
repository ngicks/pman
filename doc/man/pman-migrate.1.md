# pman-migrate(1)

## Name

`pman migrate` - apply persistent-store schema migrations

## Synopsis

```text
pman migrate
```

## Description

Opens the selected persistent store, applies all pending database schema
migrations, and prints `migrations complete`. Run this command against the same
data directory used by normal pman operations.

Migration changes persistent metadata only. It does not start, stop, or attach
to managed commands.

## Options

No command-specific options. Use global `--data-dir` to select which persistent
store is migrated, or `--transient-store` to migrate the transient store.

## See Also

[pman(1)](./pman.1.md)
