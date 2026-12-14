package cmdman

import (
	"os"
	"testing"

	"github.com/ngicks/cmdman/cmdmanlib/cmdman/pmonctl/pmontest"
)

func TestMain(m *testing.M) {
	os.Exit(pmontest.Main(m))
}
