---
description: "Basic instructions for the project"
applyTo: "*"
---

### General

A simple shell command daemonizor written in Go which runs blocking commands in background and let you control them through CLI and TUI.

### Tech stack

- Go
  - `github.com/spf13/cobra` for subcommands
  - Using gRPC and protobuf for communications

### Structure overview

The repository holds three Go modules and no root `go.mod`.
`cmdmanlib` is the library; `cmdmancli` is the `cmdman` binary and imports `cmdmanlib`; `pmon` is the `pmon` monitor binary and imports `cmdmanlib`.
Cobra, the TUI and anything else about the CLI or the TUI belong to `cmdmancli`; the monitor's entrypoint belongs to `pmon`; everything else belongs to `cmdmanlib`.
The `justfile` at the root runs tasks over every module; `just work` creates the uncommitted `go.work`.

```
.
├── cmdmanlib             module github.com/ngicks/cmdman/cmdmanlib
│   ├── api               IPC / RPC definition
│   │   ├── gen           generated code by `buf generate`
│   │   └── schema        `buf generate` target
│   ├── cmdman            cmdman usecase code: the Service
│   │   ├── compose       compose functionality
│   │   ├── config        configuration model, layering, loading, re-exec argv builders
│   │   ├── eventlog      event log functionality
│   │   ├── frame         frame definitions: components docked to screen edges
│   │   ├── logdriver     log reader / writer
│   │   ├── model         domain models
│   │   ├── monitor       per-command monitor process, pmon lookup and argv
│   │   ├── mux           cmdman's YAML layer on top of pkg/muxctl
│   │   └── store         SQLite config / state store
│   ├── internal
│   │   └── libver        release-controlled version constant of the library
│   ├── pkg
│   │   ├── flock         advisory file locks
│   │   ├── hrstr         human readable string parser / maybe writer
│   │   ├── loggerfactory slog logger construction from env / flags
│   │   ├── muxctl        terminal multiplexer driver
│   │   └── stdcopy       copy cmdman logs to io.Writer
│   └── third_party       patched copies of charmbracelet/x ansi and vt
├── cmdmancli             module github.com/ngicks/cmdman/cmdmancli
│   ├── cmd               Entry point. cobra subcommand structure.
│   │   └── cmdman
│   ├── cmdman
│   │   ├── cli           cli presentation layer, re-exec argv builders
│   │   └── tui           bubbletea TUI
│   ├── e2e
│   │   └── cmdman
│   └── internal
│       ├── cmdsignals    signals that cancel top-level CLI execution
│       ├── gitinfo       Git identity of a working directory
│       ├── libver        release-controlled version constant of the binary
│       ├── templateutil  text/template helpers shared by --format renderers
│       └── versioninfo
├── pmon                  module github.com/ngicks/cmdman/pmon
│   ├── cmd
│   │   └── pmon   Entry point. pflag parsing only.
│   ├── internal
│   │   └── libver        release-controlled version constant of pmon
│   └── pmon              runs the monitor: config load, logger, daemonize
└── doc
    └── man               man pages written in markdown
```

### Implementing functionality

- Implement e2e tests if any existing test is not covering the case.
- Don't think too much about backward compatibility, since the app was never actually deployed
