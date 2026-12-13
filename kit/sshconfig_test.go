package kit

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// isolatedSshHome gives the test its own home and configuration root: the fragment follows the
// root, so an unset root would be the operator's.
func isolatedSshHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CHARLY_CONFIG_HOME", filepath.Join(home, "config"))
	return home
}

// TestSshConfigIncludePerRoot — two configuration roots share one ~/.ssh/config: each adds and
// removes its own Include line, the operator's own lines stay, and the block goes with the last one.
func TestSshConfigIncludePerRoot(t *testing.T) {
	home := isolatedSshHome(t)
	cfg := SshConfigPath(home)
	if err := os.MkdirAll(filepath.Dir(cfg), 0o700); err != nil {
		t.Fatal(err)
	}
	const own = "Host operator\n    User me\n"
	if err := os.WriteFile(cfg, []byte(own), 0o600); err != nil {
		t.Fatal(err)
	}
	read := func() string {
		t.Helper()
		data, err := os.ReadFile(cfg)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	first, second := filepath.Join(home, "config"), filepath.Join(home, "other")
	for _, root := range []string{first, second, second} {
		t.Setenv("CHARLY_CONFIG_HOME", root)
		if err := EnsureSshConfigInclude(home); err != nil {
			t.Fatal(err)
		}
	}
	got := read()
	for _, root := range []string{first, second} {
		if n := strings.Count(got, "Include "+filepath.Join(root, "ssh_config")); n != 1 {
			t.Fatalf("Include for %s appears %d times:\n%s", root, n, got)
		}
	}
	if err := RemoveSshConfigInclude(home); err != nil {
		t.Fatal(err)
	}
	got = read()
	if strings.Contains(got, second) || !strings.Contains(got, "Include "+filepath.Join(first, "ssh_config")) {
		t.Fatalf("removing one root's line must leave the other's:\n%s", got)
	}
	t.Setenv("CHARLY_CONFIG_HOME", first)
	if err := RemoveSshConfigInclude(home); err != nil {
		t.Fatal(err)
	}
	if got = read(); strings.Contains(got, "Include") || !strings.Contains(got, own) {
		t.Fatalf("the last root's removal drops the block and keeps the operator's lines:\n%s", got)
	}
}

// TestWriteVmSshStanzaConcurrent — the read-modify-write race regression: N concurrent
// writers must NOT lose each other's stanzas (measured: the 16-lane check-run stalls
// where the lost ssh alias hangs that lane's executor dial). The guarantee now comes
// from loading the fragment UNDER the file lock, not from a fresh-load re-merge.
func TestWriteVmSshStanzaConcurrent(t *testing.T) {
	isolatedSshHome(t)
	const writers = 32
	var wg sync.WaitGroup
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			alias := fmt.Sprintf("charly-vm-%d", i)
			if err := WriteVmSshStanza(VmSshStanza{
				Alias:        alias,
				Hostname:     "127.0.0.1",
				Port:         2200 + i,
				User:         "u",
				IdentityFile: "/k",
			}); err != nil {
				t.Errorf("write %d: %v", i, err)
			}
		}(i)
	}
	wg.Wait()
	aliases, err := ListVmSshAliases()
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(aliases) != writers {
		t.Fatalf("lost stanzas under concurrency: got %d, want %d", len(aliases), writers)
	}
}

// TestRemoveVmSshStanzaKeepsOthers — the removal-persistence regression. Removing one
// alias must DROP it while KEEPING every sibling. The bug: saveStanzas re-merged against
// a fresh disk load, so a deletion was resurrected whenever any other stanza remained
// (only the single-stanza `len==0 → os.Remove` arm hid it). `charly vm destroy` reported
// success yet left the alias behind — measured live on a 20-stanza fragment.
func TestRemoveVmSshStanzaKeepsOthers(t *testing.T) {
	isolatedSshHome(t)
	write := func(alias string, port int) {
		t.Helper()
		if err := WriteVmSshStanza(VmSshStanza{
			Alias:        alias,
			Hostname:     "127.0.0.1",
			Port:         port,
			User:         "ubuntu",
			IdentityFile: "/k",
		}); err != nil {
			t.Fatalf("write %s: %v", alias, err)
		}
	}
	write("charly-a", 2201)
	write("charly-b", 2202)
	write("charly-c", 2203)

	remaining, err := RemoveVmSshStanza("charly-b")
	if err != nil {
		t.Fatalf("remove: %v", err)
	}
	if remaining != 2 {
		t.Fatalf("remaining = %d, want 2", remaining)
	}

	aliases, err := ListVmSshAliases()
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	got := map[string]bool{}
	for _, a := range aliases {
		got[a] = true
	}
	if got["charly-b"] {
		t.Fatalf("removed alias charly-b still present: %v", aliases)
	}
	if !got["charly-a"] || !got["charly-c"] {
		t.Fatalf("sibling aliases lost: %v", aliases)
	}
}
