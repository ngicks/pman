# cmdman

A simple shell command daemonizor written in Go which runs blocking commands in background and let you control them through CLI and TUI.

## TUI

`cmdman tui` opens an interactive terminal UI with two tabs:

- **Commands** — list, inspect, and control supervised commands with a live preview.
- **Compose** — browse compose projects; view a project's definition (`enter`), edit its file (`e`), run compose up (`a`), or cycle the project's mux layout (`c`).

Listing a project's mux layouts and applying one is `cmdman tui widget project-manager`.

Choose the startup tab with `--tab=commands|compose` (default `commands`). Run the TUI inside a tmux popup with `--popup`, sized and positioned via `--popup-width`, `--popup-height`, `--popup-x`, and `--popup-y` (explicit percentages, e.g. `80%`).

## Build

The repository holds four Go modules and no root `go.mod`:

- `common` holds what cmdman and the monitor share: the command model, the configuration, the log driver, the event log, the monitor protocol and its client, and the state file format.
- `cmdmanlib` is the library: the supervision service, compose, the multiplexer layer, the store and the client side of the monitor.
- `cmdmancli` is the `cmdman` binary: the cobra commands, the CLI presentation and the TUI.
- `pmon` is the `pmon` binary: the monitor process that supervises one command. It links `common` only, with no SQLite and no cmdman library.

Run tasks with [just](https://just.systems) from the repository root:

```sh
just work   # create the local go.work that joins every module
just build  # build every module and write bin/cmdman and bin/pmon
just check  # format, lint, vet and test every module
```

`go.work` is not committed, so run `just work` once per checkout before building or testing any module.

`cmdman` runs `pmon` for every command it starts. Put both binaries on `PATH`, or name the monitor binary with the `pmon_path` config file key or the `CMDMAN_PMON_PATH` environment variable.

Between releases, `cmdmanlib`, `cmdmancli` and `pmon` require `common` by the pseudo-version of a pushed commit, and `cmdmancli` requires `cmdmanlib` the same way. No `go.mod` carries a `replace` directive.

Regenerating the Cap'n Proto code of `common/wire` with `just generate` needs `nix`: it runs the `capnp` schema compiler through `nix shell nixpkgs#capnproto`.

Release the four modules in this order:

1. Release `common` with `just release common --release`. It is tagged `common/vX.Y.Z`.
2. In `cmdmanlib`, `cmdmancli` and `pmon`, require that tag with `go get github.com/ngicks/cmdman/common@vX.Y.Z` and `go mod tidy`, then commit the change.
3. Release `cmdmanlib` with `just release cmdmanlib --release`, and release `pmon` with `just release pmon --release`.
4. In `cmdmancli`, require the `cmdmanlib` tag with `go get github.com/ngicks/cmdman/cmdmanlib@vX.Y.Z` and `go mod tidy`, then commit the change.
5. Release `cmdmancli` with `just release cmdmancli --release`.

`cmdman` warns when a monitor links an older `common` than `cmdman` does, so ship `cmdman` and `pmon` built from the same `common` release.

Between releases, `cmdmancli` requires `cmdmanlib` by the pseudo-version of a pushed commit.

## Architecture

### Basic

![](/image/architecture.webp)
