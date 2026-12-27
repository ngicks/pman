# pman

A simple shell command daemonizor written in Go which runs blocking commands in background and let you control them through CLI and TUI.

pman stands for "process manager".
The name also follows ピーマン (piiman), the Japanese word for bell pepper.

## TUI

`pman tui` opens an interactive terminal UI with two tabs:

- **Commands** — list, inspect, and control supervised commands with a live preview.
- **Compose** — browse compose projects; view a project's definition (`enter`), edit its file (`e`), run compose up (`a`), or cycle the project's mux layout (`c`).

Listing a project's mux layouts and applying one is `pman tui widget project-manager`.

Choose the startup tab with `--tab=commands|compose` (default `commands`). Run the TUI inside a tmux popup with `--popup`, sized and positioned via `--popup-width`, `--popup-height`, `--popup-x`, and `--popup-y` (explicit percentages, e.g. `80%`).

## Build

The repository holds five Go modules and no root `go.mod`:

- `common` holds what pman and the monitor share: the command model, the configuration, the log driver, the event log, the monitor protocol and its client, and the state file format.
- `pmanlib` is the library: the supervision service, compose, the multiplexer layer, the store and the client side of the monitor.
- `pmancli` is the `pman` binary: the cobra commands, the CLI presentation and the TUI.
- `pmon` is the `pmon` binary: the monitor process that supervises one command. It links `common` and `libghostty-vt-go`, with no SQLite and no pman library.
- `libghostty-vt-go` is a terminal emulator: [libghostty-vt](https://github.com/ghostty-org/ghostty) translated to Go. `pmon` and `pmancli` use it.

Run tasks with [just](https://just.systems) from the repository root:

```sh
just work   # create the local go.work that joins every module
just build  # build every module and write bin/pman and bin/pmon
just check  # format, lint, vet and test every module
```

`go.work` is not committed, so run `just work` once per checkout before building or testing any module.

`pman` runs `pmon` for every command it starts. Put both binaries on `PATH`, or name the monitor binary with the `pmon_path` config file key or the `PMAN_PMON_PATH` environment variable.

`pman` schedules the healthcheck timers of commands as transient systemd timer units. Set the `healthcheck_scheduler` config file key to `none` on a machine without systemd; `pman healthcheck run` then probes a command only when you run it.

`pman --transient-store` keeps the whole store under the runtime directory instead of the data directory. The transient store holds its own commands, so every verb that addresses them needs the flag, the `transient_store` config file key, or `PMAN_TRANSIENT_STORE=true`.

Between releases, `pmanlib`, `pmancli` and `pmon` require `common` by the pseudo-version of a pushed commit, and `pmancli` requires `pmanlib` the same way. No `go.mod` carries a `replace` directive.

Regenerating the Cap'n Proto code of `common/wire` with `just generate` needs `nix`: it runs the `capnp` schema compiler through `nix shell nixpkgs#capnproto`. Regenerating `libghostty-vt-go` with `just generate-libghostty-vt` needs `nix` too.

`just ver ls` lists the five modules, their versions and their highest tags. It marks a module `updated` when its files differ from those at its highest tag.

`just ver bump --release` releases every updated module and every module depending on one. It works in this order: `common`, then `pmanlib` and `pmon`, then `pmancli`. For each module it does these steps:

1. It requires the in-repo dependencies at their new versions with `go get` and `go mod tidy`, and commits the change.
2. It commits the release and tags it `<module>/vX.Y.Z`.
3. It starts the next development version.
4. It pushes the branch and the tag to `origin`.

`just ver bump --dry-run --release` prints the plan without changing anything. Name modules after the flags to release only those.

`pman` warns when a monitor links an older `common` than `pman` does, so ship `pman` and `pmon` built from the same `common` release.

Between releases, `pmancli` requires `pmanlib` by the pseudo-version of a pushed commit.

## Architecture

### Basic

![](/image/architecture.webp)
