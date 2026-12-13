// Package wire holds the Cap'n Proto schema of the control protocol between
// cmdman and the pmon monitor, and the Go code capnpc-go generates from it.
//
// Regenerating needs nix: the capnp schema compiler runs through
// `nix shell nixpkgs#capnproto`, and capnpc-go is the tool pinned in go.mod.
package wire

// go generate expands $NAME itself, so $DOLLAR keeps the command
// substitutions for sh.
//go:generate sh -c "nix shell nixpkgs#capnproto -c capnp compile -I$DOLLAR(go list -m -f '{{.Dir}}' capnproto.org/go/capnp/v3)/std -o$DOLLAR(go tool -n capnpc-go) pmon.capnp"
