package kit

import (
	"os"
	"testing"

	"github.com/opencharly/spec/proc/reexectest"
)

func TestMain(m *testing.M) {
	os.Exit(reexectest.Main(m))
}
