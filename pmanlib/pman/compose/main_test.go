package compose_test

import (
	"os"
	"testing"

	"github.com/ngicks/pman/pmanlib/pman/pmonctl/pmontest"
)

func TestMain(m *testing.M) {
	os.Exit(pmontest.Main(m))
}
