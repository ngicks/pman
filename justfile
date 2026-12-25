# Tasks spanning the Go modules of this repository.

modules := "common pmanlib pmancli pmon libghostty-vt-go"
# The one pin of kama in the repository. kama generates the partial variant
# of config.Config and lists and bumps the versions of the modules.
kama := "github.com/ngicks/kama/kamacli/cmd/kama@v0.0.2"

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

# Run kama at the pinned version, from the repository root.
kama *args:
    go run {{kama}} {{args}}

# Regenerate generated sources: the partial variant of config.Config
# (`kama run` with common/kama.yaml), the Cap'n Proto code of common/wire
# and the sqlc queries.
# go generate in common is limited to wire because common/third_party
# carries upstream generators whose output is not part of the copies.
# common/wire needs nix: it runs the capnp schema compiler through
# `nix shell nixpkgs#capnproto`. capnpc-go is the tool pinned in common/go.mod.
generate:
    just kama -C common run
    cd common && go generate ./wire
    cd pmanlib && go generate ./pman/...

# Rebuild libghostty-vt as WebAssembly and translate it to Go. The versions
# are pinned in libghostty-vt-go/internal/genvtwasm. It needs nix and network
# access and takes minutes, so `generate` does not run it.
# Relative paths in args start at libghostty-vt-go.
generate-libghostty-vt *args:
    cd libghostty-vt-go && go run ./internal/cmd/genvtwasm {{args}}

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

# Run `kama ver`: `just ver ls` lists the modules and their versions, and
# `just ver bump` cuts releases, tagged <module>/<version>.
#
# `ver ls` marks a module `updated` when its files differ from those at its
# highest tag.
#
# `ver bump` takes the modules to bump. Without one it bumps every updated
# module and every module depending on one. It works dependencies first:
# common, then pmanlib and pmon, then pmancli. libghostty-vt-go depends on no
# module of this repository. For each module it requires
# the in-repo dependencies at their versions (`go get` and `go mod tidy`),
# commits the release, tags it, starts the next development version, and
# pushes the branch and the tag to origin. --skip-push keeps the run local,
# and --dry-run prints the plan without changing anything.
#
# pman warns when a monitor links an older common module than pman does,
# so ship pmon and pman built from the same common release. A bump of
# common without a named module selects pmon too.
#
# Between releases, pmanlib, pmancli and pmon require common by the
# pseudo-version of a pushed commit, and pmancli requires pmanlib the same
# way. A change that crosses modules takes one push per layer: common, then
# pmanlib and pmon, then pmancli.
#
# Examples:
#
#	just ver ls
#	just ver bump --dry-run --release
#	just ver bump --release
#	just ver bump --target minor --release common pmanlib pmon pmancli
#
# bump requires a clean work tree unless --dry-run or --no-commit.
ver *args:
    just kama ver {{args}}
