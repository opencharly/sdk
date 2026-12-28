package kit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestSetByDotPath_ScalarReplacement covers the common case: change a
// nested scalar and verify both the new value AND surrounding comments
// are preserved.
func TestSetByDotPath_ScalarReplacement(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "box.yml")
	original := `# Top-of-file authoring comment.
section:
  build:
    # concurrency bounds how many boxes build at once
    concurrency: 4
    cache: image
box:
  hello:
    base: fedora
`
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatalf("setup: %v", err)
	}
	if err := SetByDotPath(path, "section.build.concurrency", "8"); err != nil {
		t.Fatalf("SetByDotPath: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	gotS := string(got)
	if !strings.Contains(gotS, "concurrency: 8") {
		t.Errorf("expected 'concurrency: 8'; got:\n%s", gotS)
	}
	if !strings.Contains(gotS, "Top-of-file authoring comment.") {
		t.Errorf("top comment was destroyed; got:\n%s", gotS)
	}
	if !strings.Contains(gotS, "# concurrency bounds how many boxes build at once") {
		t.Errorf("inline comment was destroyed; got:\n%s", gotS)
	}
	if !strings.Contains(gotS, "cache: image") {
		t.Errorf("sibling key was destroyed; got:\n%s", gotS)
	}
}

// TestSetByDotPath_ListValue verifies that callers can set a list by
// passing a YAML-encoded value.
func TestSetByDotPath_ListValue(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "box.yml")
	original := `box:
  hello:
    base: fedora
    candy:
      - sshd
`
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatalf("setup: %v", err)
	}
	if err := SetByDotPath(path, "box.hello.candy", "[supervisord, traefik]"); err != nil {
		t.Fatalf("SetByDotPath: %v", err)
	}
	got, _ := os.ReadFile(path)
	gotS := string(got)
	if strings.Contains(gotS, "sshd") {
		t.Errorf("old layers list was not replaced; got:\n%s", gotS)
	}
	if !strings.Contains(gotS, "supervisord") || !strings.Contains(gotS, "traefik") {
		t.Errorf("new layers list missing; got:\n%s", gotS)
	}
}

// TestSetByDotPath_CreatesIntermediateMapping verifies that descending
// into a missing key creates the intermediate mapping rather than
// erroring out.
func TestSetByDotPath_CreatesIntermediateMapping(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "box.yml")
	if err := os.WriteFile(path, []byte("default:\n  image_registry: ghcr.io/example\n"), 0o644); err != nil {
		t.Fatalf("setup: %v", err)
	}
	if err := SetByDotPath(path, "images.hello.base", "fedora"); err != nil {
		t.Fatalf("SetByDotPath: %v", err)
	}
	got, _ := os.ReadFile(path)
	gotS := string(got)
	if !strings.Contains(gotS, "hello:") || !strings.Contains(gotS, "base: fedora") {
		t.Errorf("intermediate mapping not created; got:\n%s", gotS)
	}
}

// TestSetByDotPath_RejectsScalarDescend verifies the error path: trying
// to descend into a scalar should fail loudly.
func TestSetByDotPath_RejectsScalarDescend(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "box.yml")
	if err := os.WriteFile(path, []byte("default:\n  image_registry: ghcr.io/example\n"), 0o644); err != nil {
		t.Fatalf("setup: %v", err)
	}
	err := SetByDotPath(path, "default.image_registry.bad", "x")
	if err == nil {
		t.Fatal("expected error descending into scalar; got nil")
	}
	if !strings.Contains(err.Error(), "expected mapping") {
		t.Errorf("expected 'expected mapping' error; got: %v", err)
	}
}

// layout is a document with everything a YAML tree does not hold: indentation of two widths, blank
// lines, folded text, quotes, and comments of every place.
const layout = `# The first comment.

web:
  description: >-
    A server that
    serves files.

  package: ["nginx",   'curl']   # both are needed

  # Where the files are.
  mount:
      site: {path: /srv/www,   writable: false}


  step:
  - check: "it runs"
    command: |
      nginx -v

      # no comment but a line of the script

# About the database.
db:
  description: 'A database.' # short
# The last comment.
`

func TestSetByDotPathChangesOnlyTheLinesOfItsField(t *testing.T) {
	for name, c := range map[string]struct{ path, value, old, new string }{
		"a scalar keeps the comment of its line": {
			"db.description", "Another one.", "description: 'A database.' # short", "description: Another one. # short",
		},
		"a folded text": {
			"web.description", "short", "description: >-\n    A server that\n    serves files.\n", "description: short\n",
		},
		"a value in a flow mapping": {
			"web.mount.site.path", "/srv/x", "site: {path: /srv/www,   writable: false}", "site: {path: /srv/x, writable: false}",
		},
		"a script, up to the comment that follows it": {
			"web.step", "[]", "step:\n  - check: \"it runs\"\n    command: |\n      nginx -v\n\n      # no comment but a line of the script\n", "step: []\n",
		},
		"a new field goes behind the last one of its node": {
			"web.tag", "x", "a line of the script\n", "a line of the script\n  tag: x\n",
		},
		"a new field in new mappings": {
			"db.os_override.debian.package", "[fd-find]", "'A database.' # short\n", "'A database.' # short\n  os_override:\n    debian:\n      package: [fd-find]\n",
		},
		"a new node goes to the end": {
			"cache.description", "A cache.", "'A database.' # short\n", "'A database.' # short\ncache:\n  description: A cache.\n",
		},
		"the value that is there already": {"web.package", `["nginx", 'curl']`, "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			if strings.Count(layout, c.old) != 1 && c.old != "" {
				t.Fatalf("the document has %q %d times", c.old, strings.Count(layout, c.old))
			}
			file := filepath.Join(t.TempDir(), "charly.yml")
			if err := os.WriteFile(file, []byte(layout), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := SetByDotPath(file, c.path, c.value); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if want := strings.Replace(layout, c.old, c.new, 1); string(got) != want {
				t.Errorf("got:\n%s\nwant:\n%s", got, want)
			}
		})
	}
}
