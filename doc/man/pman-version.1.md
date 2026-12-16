# pman-version(1)

## Name

`pman version` - print build version information

## Synopsis

```text
pman version
pman --version
```

## Description

Prints version information on stdout, one aligned `key: value` line per
field, in this order:

- `version`: the version of the pman binary (the pmancli module).
- `lib version`: the version of the pmanlib module the binary links.
- `commit`: the source commit, followed by `(modified)` when the work tree
  was dirty.
- `commit time`: the time of that commit.
- `go version`: the Go toolchain that built the binary.
- One line per build setting recorded by the Go build, sorted by key, such as
  `-buildmode`, `-compiler`, `-ldflags`, `-tags`, `-trimpath`, `CGO_ENABLED`,
  `GOARCH`, `GOOS` and `GOAMD64`. A setting with an empty value prints its key
  alone.

The Go build embeds everything after `lib version`. A field the build did not
record is omitted, so development builds may print fewer lines.

## Options

No command-specific options. The root `pman --version` flag is an alias for
this command.

## Examples

```text
version:      v0.1.3-devel
lib version:  v0.1.3-devel
commit:       504818eec0a88db0114fadb8e754346ac5d53c2b (modified)
commit time:  2026-12-03T05:56:51Z
go version:   go1.27.4
-buildmode:   exe
-compiler:    gc
CGO_CFLAGS:
CGO_ENABLED:  1
GOAMD64:      v1
GOARCH:       amd64
GOOS:         linux
```

## See Also

[pman(1)](./pman.1.md)
