// Command genvtwasm regenerates internal/vtwasm. It builds libghostty-vt as
// WebAssembly 1.0 from its release tarball and translates the module to Go.
//
// It needs network access, go, and nix with flakes enabled. Run it from the
// root of the libghostty-vt-go module:
//
//	go run ./internal/cmd/genvtwasm [-work-dir DIR] [-out DIR]
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/ngicks/pman/libghostty-vt-go/internal/genvtwasm"
)

var (
	workDir = flag.String(
		"work-dir",
		"",
		"build in `DIR` and keep it; DIR must be empty or absent\n"+
			"(default: a directory under $TMPDIR, removed at exit)",
	)
	outDir = flag.String("out", "internal/vtwasm", "write the generated files to `DIR`")
)

func main() {
	flag.Parse()
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run() error {
	if flag.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %q", flag.Args())
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return genvtwasm.Run(ctx, genvtwasm.Option{
		WorkDir: *workDir,
		OutDir:  *outDir,
		Stdout:  os.Stdout,
		Stderr:  os.Stderr,
	})
}
