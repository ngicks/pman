package cmdman_test

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestGoModIsInstallable guards
// `go install github.com/ngicks/cmdman/cmdmancli/cmd/cmdman@<version>`: the go
// command refuses to install a module whose go.mod carries replace or exclude
// directives, and the install also reads the go.mod of the required cmdmanlib.
// Patched dependencies are folded into common under third_party instead (see
// common/third_party/README.md). A local build resolves cmdmanlib and common
// through go.work, which is not committed.
//
// The replace of common is tolerated because common has no published version
// to require yet. Until it has one and the replace is gone, the install does
// not work.
func TestGoModIsInstallable(t *testing.T) {
	for _, path := range []string{
		filepath.Join("..", "..", "go.mod"),
		filepath.Join("..", "..", "..", "cmdmanlib", "go.mod"),
	} {
		t.Run(path, func(t *testing.T) {
			checkNoReplaceOrExclude(t, path)
		})
	}
}

const allowedCommonReplace = "replace github.com/ngicks/cmdman/common => ../common"

func checkNoReplaceOrExclude(t *testing.T, path string) {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()

	sc := bufio.NewScanner(f)
	for line := 1; sc.Scan(); line++ {
		trimmed := strings.TrimSpace(sc.Text())
		if trimmed == allowedCommonReplace {
			continue
		}
		if strings.HasPrefix(trimmed, "replace") || strings.HasPrefix(trimmed, "exclude") {
			t.Errorf(
				"%s line %d: directive breaks `go install ...@<version>`: %s",
				path, line, sc.Text(),
			)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
}
