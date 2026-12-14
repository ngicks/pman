# Tasks spanning the Go modules of this repository.

modules := "common cmdmanlib cmdmancli pmon"
# kama cuts the releases. kamacli has no tags, so a pseudo-version pins it.
kama := "github.com/ngicks/kama/kamacli/cmd/kama@v0.0.0-20261129042046-a8a2b0658a2f"

default:
    @just --list

# Create or update a local go.work using every module. go.work is not
# committed, so each checkout creates its own.
#
# The go command reads the go.mod of the cmdmanlib version cmdmancli requires
# even in workspace mode, so its go.mod must name a pushed commit or tag.
work:
    test -f go.work || go work init
    go work use {{modules}}

# Tidy every module. cmdmancli resolves cmdmanlib at the version its go.mod
# requires, so tidying it needs that version to be fetchable.
tidy:
    for m in {{modules}}; do (cd $m && go mod tidy); done

# Regenerate generated sources: the partial variant of config.Config
# (`kama run` with common/kama.yaml), the Cap'n Proto code of common/wire
# and the sqlc queries.
# go generate in common is limited to config and wire because
# common/third_party carries upstream generators whose output is not part of
# the copies.
# common/wire needs nix: it runs the capnp schema compiler through
# `nix shell nixpkgs#capnproto`. capnpc-go is the tool pinned in common/go.mod.
generate:
    cd common && go generate ./config
    cd common && go generate ./wire
    cd cmdmanlib && go generate ./cmdman/...

# Build every module, then the cmdman binary into bin/cmdman and its monitor
# binary into bin/pmon. cmdman finds pmon on PATH unless
# pmon_path or $CMDMAN_PMON_PATH names it.
build:
    for m in {{modules}}; do (cd $m && go build ./...); done
    cd cmdmancli && go build -o ../bin/cmdman ./cmd/cmdman
    cd pmon && go build -o ../bin/pmon ./cmd/pmon

test:
    for m in {{modules}}; do (cd $m && go test ./...); done

# Run only the black-box tests. TestMain builds both binaries itself.
e2e:
    cd cmdmancli && go test ./e2e/...

# Format with the project's golangci-lint formatters.
fmt:
    for m in {{modules}}; do (cd $m && golangci-lint fmt ./...); done

lint:
    for m in {{modules}}; do (cd $m && golangci-lint run ./...); done

vet:
    for m in {{modules}}; do (cd $m && go vet -vettool="$(command -v ngcheckers)" ./...); done

check: fmt lint vet test

# Cut a release of one module with kama bump-libver, tagged <module>/<version>.
#
# Release the four modules in this order: common first, then cmdmanlib and
# pmon, then cmdmancli.
#
#	1. Release common: just release common --release (tag common/vX.Y.Z).
#	2. In cmdmanlib, cmdmancli and pmon, drop the replace of common, require
#	   that tag and commit the change:
#	   go get github.com/ngicks/cmdman/common@vX.Y.Z && go mod tidy
#	3. Release cmdmanlib and pmon:
#	   just release cmdmanlib --release, just release pmon --release.
#	4. In cmdmancli, require the cmdmanlib tag and commit the change:
#	   go get github.com/ngicks/cmdman/cmdmanlib@vX.Y.Z && go mod tidy
#	5. Release cmdmancli: just release cmdmancli --release.
#
# cmdman warns when a monitor links an older common module than cmdman does,
# so ship pmon and cmdman built from the same common release.
#
# Until common has a fetchable version, cmdmanlib, cmdmancli and pmon require
# it through `replace github.com/ngicks/cmdman/common => ../common`. Between
# releases, cmdmancli requires cmdmanlib by the pseudo-version of a pushed
# commit.
#
# Examples:
#
#	just release common --release
#	just release cmdmancli --release
#	just release pmon --release
#	just release cmdmanlib --dry-run --release
#
# bump-libver requires a clean work tree unless --dry-run or --no-commit.
release module *flags:
    go run {{kama}} bump-libver {{flags}} {{module}}
