# Tasks spanning the Go modules of this repository.

modules := "common pmanlib pmancli pmon"
# kama cuts the releases. kamacli has no tags, so a pseudo-version pins it.
kama := "github.com/ngicks/kama/kamacli/cmd/kama@v0.0.0-20261216231012-0b8bdfbb5f3c"

default:
    @just --list

# Create or update a local go.work using every module. go.work is not
# committed, so each checkout creates its own.
#
# The go command reads the go.mod of the pmanlib version pmancli requires
# even in workspace mode, so its go.mod must name a pushed commit or tag.
work:
    test -f go.work || go work init
    go work use {{modules}}

# Tidy every module. pmancli resolves pmanlib at the version its go.mod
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
    cd pmanlib && go generate ./pman/...

# Build every module, then the pman binary into bin/pman and its monitor
# binary into bin/pmon. pman finds pmon on PATH unless
# pmon_path or $PMAN_PMON_PATH names it.
build:
    for m in {{modules}}; do (cd $m && go build ./...); done
    cd pmancli && go build -o ../bin/pman ./cmd/pman
    cd pmon && go build -o ../bin/pmon ./cmd/pmon

test:
    for m in {{modules}}; do (cd $m && go test ./...); done

# Run only the black-box tests. TestMain builds both binaries itself.
e2e:
    cd pmancli && go test ./e2e/...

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
# Release the four modules in this order: common first, then pmanlib and
# pmon, then pmancli.
#
#	1. Release common: just release common --release (tag common/vX.Y.Z).
#	2. In pmanlib, pmancli and pmon, require that tag and commit the
#	   change:
#	   go get github.com/ngicks/pman/common@vX.Y.Z && go mod tidy
#	3. Release pmanlib and pmon:
#	   just release pmanlib --release, just release pmon --release.
#	4. In pmancli, require the pmanlib tag and commit the change:
#	   go get github.com/ngicks/pman/pmanlib@vX.Y.Z && go mod tidy
#	5. Release pmancli: just release pmancli --release.
#
# pman warns when a monitor links an older common module than pman does,
# so ship pmon and pman built from the same common release.
#
# Between releases, pmanlib, pmancli and pmon require common by the
# pseudo-version of a pushed commit, and pmancli requires pmanlib the same
# way. A change that crosses modules takes one push per layer: common, then
# pmanlib and pmon, then pmancli.
#
# Examples:
#
#	just release common --release
#	just release pmancli --release
#	just release pmon --release
#	just release pmanlib --dry-run --release
#
# bump-libver requires a clean work tree unless --dry-run or --no-commit.
release module *flags:
    go run {{kama}} bump-libver {{flags}} {{module}}
