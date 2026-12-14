package kit

import (
	"strings"
	"testing"
)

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
