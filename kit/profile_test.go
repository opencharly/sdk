package kit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestEnvdDirAndFishUseCharly is the R7 control for the directory rename: the
// pre-change helpers used opencharly/env.d and opencharly.fish.
func TestEnvdDirAndFishUseCharly(t *testing.T) {
	home := t.TempDir()
	if got, want := EnvdDir(home), filepath.Join(home, ".config", "charly", "env.d"); got != want {
		t.Errorf("EnvdDir() = %q, want %q", got, want)
	}
	if got, want := EnvdFilePath(home, "example"), filepath.Join(home, ".config", "charly", "env.d", "example.env"); got != want {
		t.Errorf("EnvdFilePath() = %q, want %q", got, want)
	}
	if got, want := ShellInitFilePath(ShellFish, home), filepath.Join(home, ".config", "fish", "conf.d", "charly.fish"); got != want {
		t.Errorf("ShellInitFilePath(fish) = %q, want %q", got, want)
	}
}

// TestRemoveEnvdFile proves removal is silent-success both when the file
// exists and when it's already gone (double-remove). The file is created
// directly via EnvdFilePath + RenderEnvdBody — the same primitives the live
// WalkPlans write path uses.
func TestRemoveEnvdFile(t *testing.T) {
	home := t.TempDir()
	path := EnvdFilePath(home, "pre-commit")
	if err := os.MkdirAll(EnvdDir(home), 0o755); err != nil {
		t.Fatal(err)
	}
	body := RenderEnvdBody("pre-commit", map[string]string{"K": "v"}, []string{"/bin"})
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("file not created: %v", err)
	}
	if err := RemoveEnvdFile(home, "pre-commit"); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("file still exists after remove: %v", err)
	}
	// Remove again — should not error.
	if err := RemoveEnvdFile(home, "pre-commit"); err != nil {
		t.Errorf("double-remove errored: %v", err)
	}
}

func TestRenderEnvdBody(t *testing.T) {
	body := RenderEnvdBody("mycandy", map[string]string{"FOO": "bar"}, []string{"/opt/bin"})
	if !strings.Contains(body, "export FOO=bar") {
		t.Errorf("missing env export: %s", body)
	}
	if !strings.Contains(body, `export PATH="/opt/bin:$PATH"`) {
		t.Errorf("missing PATH prepend: %s", body)
	}
}

func TestReplaceOrAppendManagedBlock(t *testing.T) {
	out := ReplaceOrAppendManagedBlock("", "BODY1", "")
	if !strings.Contains(out, managedBlockBegin) || !strings.Contains(out, "BODY1") {
		t.Fatalf("append: missing fence/body: %s", out)
	}
	out2 := ReplaceOrAppendManagedBlock(out, "BODY2", "")
	if strings.Contains(out2, "BODY1") || !strings.Contains(out2, "BODY2") {
		t.Fatalf("replace: body not swapped: %s", out2)
	}
	if strings.Count(out2, managedBlockBegin) != 1 {
		t.Fatalf("replace: duplicated fence: %s", out2)
	}
}
