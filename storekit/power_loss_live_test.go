package storekit

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const powerLossStore = "CHARLY_TEST_POWER_LOSS_STORE"

// TestTheIndexIsOnTheDiskBeforeItHasItsName looks at the system calls of a process that stores two entries. Without the
// fsync, a machine that loses its power may start again with an empty index, and so with a store nobody can read.
func TestTheIndexIsOnTheDiskBeforeItHasItsName(t *testing.T) {
	if dir := os.Getenv(powerLossStore); dir != "" {
		storeTwoEntries(t, dir)
		return
	}
	strace, err := exec.LookPath("strace")
	if err != nil {
		t.Skip("strace is not installed; it shows the order in which a process writes to the disk")
	}
	if out, err := exec.Command(strace, "-o", os.DevNull, "true").CombinedOutput(); err != nil {
		t.Skipf("strace cannot trace a process here: %v\n%s", err, out)
	}
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	cmd := exec.Command(strace, "-f", "-y", "-s", "4096", "-e", "trace=fsync,rename,renameat,renameat2", "-o", calls,
		os.Args[0], "-test.run=^"+t.Name()+"$")
	cmd.Env = append(os.Environ(), powerLossStore+"="+filepath.Join(dir, "store"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("the process that stores: %v\n%s", err, out)
	}
	raw, err := os.ReadFile(calls)
	if err != nil {
		t.Fatal(err)
	}
	named := map[string]int{}
	var before strings.Builder
	for line := range strings.Lines(string(raw)) {
		for _, name := range []string{indexFile, LayoutFile} {
			if !strings.Contains(line, "rename") || !strings.Contains(line, `/store/`+name+`"`) {
				continue
			}
			named[name]++
			_, rest, _ := strings.Cut(line, `"`)
			staged, _, _ := strings.Cut(rest, `"`)
			if !strings.Contains(before.String(), "<"+staged+">") {
				t.Errorf("%s got its name before its content was on the disk:\n%s", name, raw)
			}
		}
		if strings.Contains(line, "fsync(") {
			before.WriteString(line)
		}
	}
	if named[indexFile] != 2 || named[LayoutFile] != 1 {
		t.Fatalf("the index was replaced %d times and the marker %d times, want 2 and 1:\n%s", named[indexFile], named[LayoutFile], raw)
	}
}

func storeTwoEntries(t *testing.T, dir string) {
	t.Helper()
	s := OpenStoreDir(dir)
	for _, content := range []string{"a", "b"} {
		payload, err := s.PutBlob([]byte(content))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.PutEntry(Entry{Key: KeyOf("test", content), MediaType: "text/plain", Payload: payload}); err != nil {
			t.Fatal(err)
		}
	}
}
