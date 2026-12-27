# libghostty-vt-go

A terminal emulator for Go, backed by [libghostty-vt](https://github.com/ghostty-org/ghostty), the terminal library of Ghostty.
[wasm2go](https://github.com/ncruces/wasm2go) translates the WebAssembly build of the library to Go, so a program needs neither cgo nor a WebAssembly runtime.

```go
term, err := ghosttyvt.New(ghosttyvt.TerminalOption{
	Cols: 80, Rows: 24, Scrollback: 1000,
	Handlers: ghosttyvt.Handlers{
		Title: func(title string) { fmt.Println("title:", title) },
	},
})
if err != nil {
	return err
}
defer term.Close()

if _, err := term.Write(output); err != nil {
	return err
}
screen, err := term.Text()
```

## Behaviour

- Every `Terminal` owns a separate copy of the library and at least 1.5 MB of memory. Different terminals can be used concurrently. A single terminal is not safe for concurrent use.
- A crash inside the library becomes `ErrTrapped`, and the terminal stays unusable. The library is built without runtime safety checks, so some of its bugs can corrupt the terminal's own memory instead of crashing.
- `Row`, `RenderRows` and `Format` read the active screen. While the alternate screen is active, read the main screen and its scrollback from a `Clone` that left the alternate screen:

  ```go
  clone, err := term.Clone()
  // CAN ends a sequence the program has not finished yet.
  _, err = clone.Write([]byte("\x18\x1b[?1047l"))
  ```

- `RenderRows` writes text, SGR and OSC 8 only. `Format` with `FormatVt` also moves the cursor and erases cells, so its output suits a terminal and nothing else.
- The library recognises desktop notifications in OSC 9 and OSC 777 only.
- The wrapper does not cover key and mouse encoding, selection, search, saving snapshots, the render state, colour configuration, clipboard requests, progress reports and mode queries. The generated code contains them, but its package is internal, so using them requires extending the wrapper. Kitty graphics are not available in WebAssembly builds.

## Regenerate

```sh
just generate-libghostty-vt
```

The recipe runs the Go program [internal/cmd/genvtwasm](./internal/cmd/genvtwasm). It needs `nix` with flakes enabled, `go` and network access.
[internal/genvtwasm](./internal/genvtwasm) pins these versions:

| Input         | Version                                      |
| ------------- | -------------------------------------------- |
| libghostty-vt | 1.1.0, the release tarballs, by SHA-256      |
| zig           | 0.17.1, from a pinned nixpkgs revision       |
| wasm2go       | v0.5.0                                       |

The program builds a strict WebAssembly 1.0 module and validates it as one. wasm2go does not support the SIMD instructions in the `.wasm` files that Ghostty publishes.
The repository does not hold the `.wasm` file. The program reproduces it from the pinned inputs.

The build needs about 300 MB of disk space in a temporary directory, and the program removes the directory at exit.
Set `TMPDIR` when `/tmp` is a small tmpfs. `-work-dir` names an empty or absent directory instead, and the program keeps it:

```sh
just generate-libghostty-vt -work-dir /path/to/dir
```

After an upgrade, compare the constants in [abi.go](./abi.go) with the new C headers. The tests check the struct layouts, but not the enum values.

## Licences

[LICENSES](./LICENSES) holds the notices of the code and data inside `internal/vtwasm`: Ghostty, the Zig standard library, uucode with its Unicode data and UTF-8 decoder, and the helper functions of wasm2go.
