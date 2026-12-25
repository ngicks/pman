// Package genvtwasm builds libghostty-vt as WebAssembly 1.0 from its release
// tarball and translates the module to Go.
package genvtwasm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

const (
	ghosttyVtVersion    = "1.1.0"
	ghosttyVtSha256     = "e6bc7f1299b57c74c61fbf8d8a05cc102974d0a848731dae568bb7a362eee570"
	ghosttyVtDepsSha256 = "a4165a3ad16193a0740eb77d1b1379d43cfd90f42d42a89bf74ce21794eb5ac8"
	// The revision decides the zig version: zig_0_17 is 0.17.1 here.
	nixpkgs = "github:NixOS/nixpkgs/1e69be93f90631933f1b6cb823bc985c152d2575"
	wasm2go = "github.com/ncruces/wasm2go@v0.5.0"

	sourceName = "libghostty-vt-" + ghosttyVtVersion
	depsName   = sourceName + "-deps"
	baseUrl    = "https://release.files.ghostty.org/libghostty-vt/" + ghosttyVtVersion
)

// Option configures [Run].
type Option struct {
	// WorkDir holds the downloads, the sources and the zig caches. Run creates
	// it when it does not exist, rejects it when it is not empty, and keeps it.
	// When WorkDir is empty, Run uses a temporary directory and removes it.
	WorkDir string
	// OutDir is the existing directory that receives the generated files.
	OutDir string
	// Stdout and Stderr receive the output of the build commands.
	Stdout, Stderr io.Writer
}

// Run downloads the pinned sources, builds the WebAssembly module and writes
// its translation to opt.OutDir.
func Run(ctx context.Context, opt Option) (err error) {
	outDir, err := filepath.Abs(opt.OutDir)
	if err != nil {
		return fmt.Errorf("resolving output directory: %w", err)
	}
	// Creating a missing directory would hide a run from the wrong directory
	// until the build ends minutes later.
	if info, err := os.Stat(outDir); err != nil {
		return fmt.Errorf("checking output directory: %w", err)
	} else if !info.IsDir() {
		return fmt.Errorf("output directory %q is not a directory", outDir)
	}

	workDir, cleanup, err := prepareWorkDir(opt.WorkDir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, cleanup()) }()

	if err := fetchSources(ctx, workDir); err != nil {
		return err
	}

	c := commander{stdout: opt.Stdout, stderr: opt.Stderr}
	wasm, err := buildWasm(ctx, c, workDir)
	if err != nil {
		return err
	}
	sum, err := fileSha256(wasm)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(opt.Stdout, "%s  %s\n", sum, wasm); err != nil {
		return fmt.Errorf("printing checksum: %w", err)
	}

	return c.run(
		ctx, workDir, nil,
		"go", "run", wasm2go,
		"-pkg", "vtwasm",
		"-embed",
		"-o", filepath.Join(outDir, "vtwasm.go"),
		wasm,
	)
}

func prepareWorkDir(dir string) (abs string, cleanup func() error, err error) {
	if dir == "" {
		tmp, err := os.MkdirTemp("", "genvtwasm-")
		if err != nil {
			return "", nil, fmt.Errorf("creating work directory: %w", err)
		}
		return tmp, func() error { return os.RemoveAll(tmp) }, nil
	}

	abs, err = filepath.Abs(dir)
	if err != nil {
		return "", nil, fmt.Errorf("resolving work directory: %w", err)
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return "", nil, fmt.Errorf("creating work directory: %w", err)
	}
	entries, err := os.ReadDir(abs)
	if err != nil {
		return "", nil, fmt.Errorf("reading work directory: %w", err)
	}
	if len(entries) > 0 {
		return "", nil, fmt.Errorf("work directory %q is not empty", abs)
	}
	return abs, func() error { return nil }, nil
}

func fetchSources(ctx context.Context, workDir string) error {
	archives := []struct{ name, sha256 string }{
		{sourceName + ".tar.gz", ghosttyVtSha256},
		{depsName + ".tar.gz", ghosttyVtDepsSha256},
	}
	for _, a := range archives {
		err := download(ctx, baseUrl+"/"+a.name, filepath.Join(workDir, a.name), a.sha256)
		if err != nil {
			return err
		}
	}
	for _, a := range archives {
		if err := extractTarGz(ctx, filepath.Join(workDir, a.name), workDir); err != nil {
			return err
		}
	}
	return nil
}

// buildWasm returns the path of the built and validated module.
func buildWasm(ctx context.Context, c commander, workDir string) (string, error) {
	// -Dcpu=mvp: the module stays within WebAssembly 1.0. wasm2go rejects the
	// simd128 instructions that the build enables by default, which also rules
	// out the .wasm files upstream publishes. -Dcpu=generic has no simd128
	// either and its translation wrote plain text about 1.5 times as fast, but
	// it uses later features such as bulk memory. The binary size is the same.
	// ReleaseSmall: the translated ReleaseFast module adds about 1 MB to every
	// binary linking it.
	// --system: zig takes the dependencies from the tarball, not the network.
	err := c.run(
		ctx,
		filepath.Join(workDir, sourceName),
		[]string{
			"ZIG_GLOBAL_CACHE_DIR=" + filepath.Join(workDir, "zig-global"),
			"ZIG_LOCAL_CACHE_DIR=" + filepath.Join(workDir, "zig-local"),
		},
		"nix", "shell", nixpkgs+"#zig_0_17", "-c",
		"zig", "build",
		"-Demit-lib-vt",
		"-Dtarget=wasm32-freestanding",
		"-Dcpu=mvp",
		"-Doptimize=ReleaseSmall",
		"-Dstrip=true",
		"--system", filepath.Join(workDir, depsName),
		"--prefix", filepath.Join(workDir, "out"),
	)
	if err != nil {
		return "", err
	}

	wasm := filepath.Join(workDir, "out", "bin", "ghostty-vt.wasm")
	err = c.run(
		ctx, workDir, nil,
		"nix", "shell", nixpkgs+"#wasm-tools", "-c",
		"wasm-tools", "validate", "--features=wasm1", wasm,
	)
	if err != nil {
		return "", err
	}
	return wasm, nil
}

type commander struct {
	stdout, stderr io.Writer
}

// run executes name in dir. env extends the environment of this process.
func (c commander) run(
	ctx context.Context,
	dir string,
	env []string,
	name string,
	args ...string,
) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = append(cmd.Environ(), env...)
	cmd.Stdout = c.stdout
	cmd.Stderr = c.stderr
	cancelGroup(cmd)
	cmd.WaitDelay = 10 * time.Second
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("running %s: %w", cmd, err)
	}
	return nil
}
