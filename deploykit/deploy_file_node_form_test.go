package deploykit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
	"gopkg.in/yaml.v3"
)

func writeTemp(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "deploy.yml")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	return p
}

// TestLoadDeployFileReadsTheNameFirstNodeForm pins sdk#517: the per-host file and every project
// charly.yml are NAME-FIRST with an EDGE KIND (`<name>: {pod: …}`), while LoadDeployFile parsed
// only the wrapped `deploy: {<name>: <flat body>}` shape — a shape nothing writes. The result was
// silent data loss: `charly deploy import <file>` reported "Imported 1 file(s)" and imported
// nothing.
func TestLoadDeployFileReadsTheNameFirstNodeForm(t *testing.T) {
	p := writeTemp(t, `
openwebui-lab:
  pod:
    image: "ghcr.io/opencharly/openwebui:2026.317.2254"
    disposable: true
    publish: {web: {port: 18080}}
    env:
      WEBUI_ADMIN_EMAIL: admin@lab.local
`)
	dc, err := LoadDeployFile(p)
	if err != nil {
		t.Fatalf("LoadDeployFile: %v", err)
	}
	entry, ok := dc.Deploy["openwebui-lab"]
	if !ok {
		t.Fatalf("the name-first entry must be read; got keys %v", nodeKeys(dc.Deploy))
	}
	if entry.Image != "ghcr.io/opencharly/openwebui:2026.317.2254" {
		t.Fatalf("image not carried: %+v", entry)
	}
	if p := entry.Publish["web"].Port; p == nil || p.Pinned != 18080 {
		t.Fatalf("publication pin not carried: %+v", entry.Publish)
	}
	if entry.Disposable == nil || !*entry.Disposable {
		t.Fatalf("disposable not carried: %+v", entry)
	}
}

// TestLoadDeployFileStillReadsTheWrappedForm keeps the shape DeployConfig marshals to working.
func TestLoadDeployFileStillReadsTheWrappedForm(t *testing.T) {
	p := writeTemp(t, `
deploy:
  legacy:
    image: "ghcr.io/opencharly/redis:2026.1.1"
`)
	dc, err := LoadDeployFile(p)
	if err != nil {
		t.Fatalf("LoadDeployFile: %v", err)
	}
	if entry, ok := dc.Deploy["legacy"]; !ok || entry.Image != "ghcr.io/opencharly/redis:2026.1.1" {
		t.Fatalf("the wrapped form must keep working; got %v", nodeKeys(dc.Deploy))
	}
}

// TestLoadDeployFileFailsLoudlyWhenNothingParses pins the other half: a file that contributes no
// deploy entry is an ERROR, never a silent success — the host-file keys (provides/cache/ledger/
// system/sidecar) are not deploy entries.
func TestLoadDeployFileFailsLoudlyWhenNothingParses(t *testing.T) {
	p := writeTemp(t, `
system:
  hostname: a
cache: {}
`)
	dc, err := LoadDeployFile(p)
	if err == nil {
		t.Fatalf("a file with no deploy entry must fail loudly; got %d entries", len(dc.Deploy))
	}
	for _, want := range []string{"no deploy entry", "deploy:"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error must say %q so the operator can fix the shape; got %v", want, err)
		}
	}
}

func nodeKeys(m map[string]spec.DeployNode) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// TestLoadDeployFileAgreesWithTheWriterOnDeployKeys pins the ONE reserved set: LoadDeployFile's
// name-first reader and the per-host writer (countDeployKeys/removeDeployKeys) read the same
// keys as deploy entries. Every reserved key here carries a substrate body, so a reader with its
// own narrower hand list — like the one it replaces, which lacked the D-DEF-2 `default:`, the
// D-STORE-2 `section:` and the per-host `clean:` — would read it as a deploy.
func TestLoadDeployFileAgreesWithTheWriterOnDeployKeys(t *testing.T) {
	const doc = `
default: {pod: {image: not-a-deploy}}
section: {pod: {image: not-a-deploy}}
clean: {pod: {image: not-a-deploy}}
cache: {pod: {image: not-a-deploy}}
web:
  pod: {image: web-image}
`
	p := writeTemp(t, doc)
	dc, err := LoadDeployFile(p)
	if err != nil {
		t.Fatalf("LoadDeployFile: %v", err)
	}
	if len(dc.Deploy) != 1 {
		t.Fatalf("reader deploy keys = %v, want only [web]", nodeKeys(dc.Deploy))
	}
	if _, ok := dc.Deploy["web"]; !ok {
		t.Fatalf("the real entry was not read; got %v", nodeKeys(dc.Deploy))
	}
	var root yaml.Node
	if err := yaml.Unmarshal([]byte(doc), &root); err != nil {
		t.Fatal(err)
	}
	if n := countDeployKeys(root.Content[0]); n != len(dc.Deploy) {
		t.Fatalf("writer counts %d deploy keys, reader read %d — the two disagree", n, len(dc.Deploy))
	}
}

// TestLoadDeployFileReadsANameFirstBodyInsideTheWrappedForm: a wrapped `deploy:` entry whose body
// is the name-first shape (`pod: {…}`) used to decode to an empty flat node — the content was
// dropped with no error and the saver wrote `group: {}` (plugin-deploy-pod#58). It is read through
// the same entry reader as the name-first file, and a flat sibling entry still reads as before.
func TestLoadDeployFileReadsANameFirstBodyInsideTheWrappedForm(t *testing.T) {
	p := writeTemp(t, `
deploy:
  nested:
    pod:
      image: "ghcr.io/opencharly/x:1"
      disposable: true
  flat:
    image: "ghcr.io/opencharly/y:1"
`)
	dc, err := LoadDeployFile(p)
	if err != nil {
		t.Fatalf("LoadDeployFile: %v", err)
	}
	nested := dc.Deploy["nested"]
	if nested.Image != "ghcr.io/opencharly/x:1" || nested.Target != "pod" || nested.Disposable == nil || !*nested.Disposable {
		t.Fatalf("the wrapped name-first body must be carried through; got %+v", nested)
	}
	if flat := dc.Deploy["flat"]; flat.Image != "ghcr.io/opencharly/y:1" {
		t.Fatalf("the flat wrapped body must still read; got %+v", flat)
	}
}
