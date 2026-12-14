package kit

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/opencharly/spec/spec"
)

// The local document's first-party sections (DESIGN D-STORE-15, D-STORE-16) are read through the
// per-host reader: an absent file or section is the empty section, the typed knobs decode, and a
// wrong-shape section is an error, never "nothing set".
func TestLocalSection(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "charly.yml")

	build := func() (*spec.BuildSection, error) { return LocalSection[spec.BuildSection](path, "build") }
	if b, err := build(); err != nil || b != nil {
		t.Fatalf("an absent file must be no section: %+v %v", b, err)
	}
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("my-pod:\n  pod: {from: web}\n")
	if b, err := build(); err != nil || b != nil {
		t.Fatalf("a document without section: must be no section: %+v %v", b, err)
	}
	write(`section:
  build: {concurrency: 4, action_concurrency: auto, action_concurrency_limit: 8, cache: ci, context_ignore: [".git"], daemon: {max_parallelism: 2}}
  operations: {retention: {image: 3, check_run: 5}}
  plugin-x: {anything: true}
`)
	b, err := build()
	if err != nil {
		t.Fatalf("LocalSection: %v", err)
	}
	if b == nil || *b.Concurrency != 4 || b.ActionConcurrency == nil || !b.ActionConcurrency.Auto ||
		*b.ActionConcurrencyLimit != 8 || b.Cache != "ci" || len(b.ContextIgnore) != 1 || b.Daemon == nil || b.Daemon.MaxParallelism != 2 {
		t.Fatalf("section.build decoded wrong: %+v", b)
	}
	o, err := LocalSection[spec.OperationsSection](path, "operations")
	if err != nil || o == nil || o.Retention == nil || *o.Retention.Image != 3 || *o.Retention.CheckRun != 5 {
		t.Fatalf("section.operations.retention decoded wrong: %+v %v", o, err)
	}
	write("section: [not, a, mapping]\n")
	if _, err := build(); err == nil {
		t.Fatal("a wrong-shape section must be an error, never read as nothing set")
	}
}

// LocalRetention reads THIS invocation's per-host document (DefaultDeployConfigPath honours the
// CHARLY_DEPLOY_CONFIG override the RunEnv carries).
func TestLocalRetention(t *testing.T) {
	path := filepath.Join(t.TempDir(), "charly.yml")
	t.Setenv(spec.DeployConfigEnv, path)
	ctx := context.Background()
	if r, err := LocalRetention(ctx); err != nil || r != nil {
		t.Fatalf("no local document: want nil retention, got %+v %v", r, err)
	}
	if err := os.WriteFile(path, []byte("section: {operations: {retention: {image: 7}}}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := LocalRetention(ctx)
	if err != nil || r == nil || *r.Image != 7 || r.CheckRun != nil {
		t.Fatalf("LocalRetention = %+v %v, want image 7", r, err)
	}
}
