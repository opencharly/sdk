package deploykit

import (
	"testing"
)

// The security tests; the append-unique helper's own test lives with its implementation in
// kit/append_unique_test.go (this package aliases it via kit_aliases.go).

// TestIpcModeBlocksShmSize is the helper-level check for the gate.
// Only "host" should trigger the drop.
func TestIpcModeBlocksShmSize(t *testing.T) {
	cases := []struct {
		ipc  string
		want bool
	}{
		{"host", true},
		{"private", false},
		{"shareable", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := IpcModeBlocksShmSize(tc.ipc); got != tc.want {
			t.Errorf("IpcModeBlocksShmSize(%q) = %v, want %v", tc.ipc, got, tc.want)
		}
	}
}
