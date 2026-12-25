---
description: "Basic instructions for the project"
applyTo: "*"
---

### General

A simple shell command daemonizor written in Go which runs blocking commands in background and let you control them through CLI and TUI.

### Tech stack

- Go
  - `github.com/spf13/cobra` for subcommands
  - Cap'n Proto RPC (`capnproto.org/go/capnp/v3`) for control calls between pman and the monitor
  - Raw 2-byte frames on a second Unix socket for attach streams

### Structure overview

The repository holds four Go modules and no root `go.mod`.
`common` holds what both sides share: the model, the configuration, the log driver, the event log, the wire schema, the monitor client and the state file format.
`pmanlib` is the library and imports `common`; `pmancli` is the `pman` binary and imports `pmanlib` and `common`; `pmon` is the `pmon` monitor binary and imports `common` only.
Cobra, the TUI and anything else about the CLI or the TUI belong to `pmancli`; the monitor belongs to `pmon`; what the monitor and pman share belongs to `common`; everything else belongs to `pmanlib`.
The `justfile` at the root runs tasks over every module; `just work` creates the uncommitted `go.work`.

```
.
├── common                module github.com/ngicks/pman/common
│   ├── attachframe       2-byte frame codec of the attach socket
│   ├── config            configuration model, layering, loading, re-exec argv builders
│   ├── eventlog          event log functionality
│   ├── internal
│   │   └── libver        release-controlled version constant of common
│   ├── logdriver         log reader / writer
│   ├── model             domain models
│   ├── monstate          state.json / exits.jsonl format, atomic writer, reader
│   ├── pidlock           probe and hold a monitor's PID lock
│   ├── pkg
│   │   ├── flock         advisory file locks
│   │   ├── hrstr         human readable string parser / maybe writer
│   │   └── loggerfactory slog logger construction from env / flags
│   ├── pmonclient        client of the monitor's control and attach sockets
│   ├── pmoncmd           pmon command line: flag names, argv, daemon marker
│   ├── third_party       patched copies of charmbracelet/x ansi and vt
│   └── wire              Cap'n Proto schema `pmon.capnp` and its generated code
├── pmanlib               module github.com/ngicks/pman/pmanlib
│   ├── pman              pman usecase code: the Service
│   │   ├── compose       compose functionality
│   │   ├── frame         frame definitions: components docked to screen edges
│   │   ├── lifecycle     lifecycle hook engine
│   │   ├── mux           pman's YAML layer on top of pkg/muxctl
│   │   ├── pmonctl       pmon lookup, spawn, state wait, fold, stale cleanup, PID lock
│   │   │   └── pmontest  builds and runs a real pmon in tests
│   │   └── store         SQLite config / state store
│   ├── internal
│   │   └── libver        release-controlled version constant of the library
│   └── pkg
│       ├── muxctl        terminal multiplexer driver
│       ├── realpath      symlink-free form of a directory path
│       └── stdcopy       copy pman logs to io.Writer
├── pmancli               module github.com/ngicks/pman/pmancli
│   ├── cmd               Entry point. cobra subcommand structure.
│   │   └── pman
│   ├── pman
│   │   ├── cli           cli presentation layer, re-exec argv builders
│   │   └── tui           bubbletea TUI
│   ├── e2e
│   │   └── pman
│   └── internal
│       ├── cmdsignals    signals that cancel top-level CLI execution
│       ├── gitinfo       Git identity of a working directory
│       ├── libver        release-controlled version constant of the binary
│       ├── templateutil  text/template helpers shared by --format renderers
│       └── versioninfo
├── pmon                  module github.com/ngicks/pman/pmon
│   ├── cmd
│   │   └── pmon          Entry point. pflag parsing only.
│   ├── internal
│   │   └── libver        release-controlled version constant of pmon
│   ├── monitor           per-command monitor: supervision, sockets, state files
│   └── pmon              runs the monitor: config load, logger, daemonize
└── doc
    └── man               man pages written in markdown
```

### Implementing functionality

- Implement e2e tests if any existing test is not covering the case.
- Don't think too much about backward compatibility, since the app was never actually deployed
