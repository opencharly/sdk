package kit

import (
	"math"
	"testing"
)

func TestHumanBytes(t *testing.T) {
	for n, want := range map[int64]string{0: "0 B", 1023: "1023 B", 1024: "1.0 KiB", 3 << 29: "1.5 GiB", math.MaxInt64: "8.0 EiB"} {
		if got := HumanBytes(n); got != want {
			t.Errorf("%d is %q, want %q", n, got, want)
		}
	}
}
