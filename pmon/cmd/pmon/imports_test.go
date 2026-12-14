package main

import (
	"errors"
	"os/exec"
	"strings"
	"testing"
)

// bannedImportPrefixes are what pmon must not link: the transport and the
// store belong to cmdman, and so do the cmdman modules themselves.
var bannedImportPrefixes = []string{
	"google.golang.org/grpc",
	"google.golang.org/protobuf",
	"modernc.org/sqlite",
	"github.com/ngicks/cmdman/cmdmanlib",
	"github.com/ngicks/cmdman/cmdmancli",
	"github.com/spf13/cobra",
}

func TestBinaryImportsNoBannedPackage(t *testing.T) {
	goTool, err := exec.LookPath("go")
	if err != nil {
		t.Skipf("the go tool is unavailable, so the dependencies cannot be listed: %v", err)
	}
	// The test runs in the package dir; the pattern is relative to the module
	// root two levels up.
	cmd := exec.Command(goTool, "list", "-deps", "./cmd/pmon")
	cmd.Dir = "../.."
	out, err := cmd.Output()
	if err != nil {
		var stderr string
		if ee, ok := errors.AsType[*exec.ExitError](err); ok {
			stderr = string(ee.Stderr)
		}
		t.Fatalf("go list -deps ./cmd/pmon: %v\n%s", err, stderr)
	}
	var offending []string
	for pkg := range strings.FieldsSeq(string(out)) {
		for _, prefix := range bannedImportPrefixes {
			if pkg == prefix || strings.HasPrefix(pkg, prefix+"/") {
				offending = append(offending, pkg)
				break
			}
		}
	}
	if len(offending) > 0 {
		t.Errorf("pmon imports banned packages:\n%s", strings.Join(offending, "\n"))
	}
}
