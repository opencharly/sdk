package loaderkit

import (
	"cuelang.org/go/cue"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/opencharly/spec/spec"
)

// candyMountsUF builds a UnifiedFile whose RootDir is root, with a box composing candies and the
// given candy entries. fromCandies are directory-reference entries; inlineCandies carry a body.
func candyMountsUF(t *testing.T, root string, boxCandies []string, fromCandies map[string]string, inlineCandies map[string]spec.CandyYAML) *spec.UnifiedFile {
	t.Helper()
	uf := &spec.UnifiedFile{RootDir: root, Candy: map[string]json.RawMessage{}}
	uf.SetBox("probe-box", spec.BoxConfig{Candy: candyRefs(boxCandies)})
	for name, from := range fromCandies {
		il := spec.InlineCandy{From: from}
		raw, err := json.Marshal(il)
		if err != nil {
			t.Fatal(err)
		}
		uf.Candy[name] = raw
	}
	for name, body := range inlineCandies {
		il := spec.InlineCandy{CandyYAML: body}
		raw, err := json.Marshal(il)
		if err != nil {
			t.Fatal(err)
		}
		uf.Candy[name] = raw
	}
	return uf
}

func candyRefs(names []string) []spec.CandyRef {
	out := make([]spec.CandyRef, len(names))
	copy(out, names)
	return out
}

func writeCandyManifest(t *testing.T, root, candyPath, body string) {
	t.Helper()
	dir := filepath.Join(root, candyPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "charly.yml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

const probeCandyManifest = `mount-probe:
    candy:
        description: fixture
        distro:
            fedora:
                package:
                    - coreutils
        mount:
            data:
                path: /data
                lease: exclusive
                pull:
                    - url: "file:///etc/hostname"
                      to: seed.txt
        plan:
            - check: fixture
              id: fixture
              context:
                - build
              command: "true"
`

// TestCandyMountsForBox_FromDirectory is the config-path acceptance: a `from:`-directory candy (the
// shape uf.Candy actually holds on the config path — `{"from":"candy/<name>","__manifest":…}`, NOT a
// decoded body) reaches the resolver with ALL FOUR fields — Path, the exclusive Lease, and the Pull
// row.
func TestCandyMountsForBox_FromDirectory(t *testing.T) {
	root := t.TempDir()
	writeCandyManifest(t, root, "candy/mount-probe", probeCandyManifest)
	uf := candyMountsUF(t, root, []string{"mount-probe"}, map[string]string{"mount-probe": "candy/mount-probe"}, nil)

	got, err := CandyMountsForBox(uf, "probe-box")
	if err != nil {
		t.Fatalf("CandyMountsForBox: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d mount points, want 1: %+v", len(got), got)
	}
	mp := got[0]
	if mp.Name != "data" || mp.Path != "/data" {
		t.Errorf("mount = %+v, want Name=data Path=/data", mp)
	}
	if mp.Lease != "exclusive" {
		t.Errorf("Lease = %q, want exclusive (a declared lease must survive the config-path read)", mp.Lease)
	}
	if len(mp.Pull) != 1 {
		t.Fatalf("Pull = %v, want one row", mp.Pull)
	}
	if url, _ := mp.Pull[0]["url"].(string); url != "file:///etc/hostname" {
		t.Errorf("Pull[0].url = %q, want the authored url", url)
	}
}

// TestCandyMountsForBox_DefaultsLease proves the read applies the #MountPoint default the
// box-model path applies: a mount that declares no `lease` comes back `exclusive`.
func TestCandyMountsForBox_DefaultsLease(t *testing.T) {
	root := t.TempDir()
	writeCandyManifest(t, root, "candy/nolease", `nolease:
    candy:
        description: fixture
        mount:
            data:
                path: /data
        plan:
            - check: fixture
              id: fixture
              context: [build]
              command: "true"
`)
	uf := candyMountsUF(t, root, []string{"nolease"}, map[string]string{"nolease": "candy/nolease"}, nil)
	got, err := CandyMountsForBox(uf, "probe-box")
	if err != nil {
		t.Fatalf("CandyMountsForBox: %v", err)
	}
	if len(got) != 1 || got[0].Lease != "exclusive" {
		t.Fatalf("mounts = %+v, want one with Lease=exclusive (the schema default)", got)
	}
}

// TestCandyMountsForBox_InlineCandy proves an INLINE candy (a body in uf.Candy, no `from:`) is read
// too — the config path holds both shapes.
func TestCandyMountsForBox_InlineCandy(t *testing.T) {
	body := spec.CandyYAML{
		Description: "inline fixture",
		Mount: map[string]spec.MountPoint{
			"cache": {Path: "/cache", Lease: "exclusive"},
		},
	}
	uf := candyMountsUF(t, t.TempDir(), []string{"inline-candy"}, nil, map[string]spec.CandyYAML{"inline-candy": body})
	got, err := CandyMountsForBox(uf, "probe-box")
	if err != nil {
		t.Fatalf("CandyMountsForBox: %v", err)
	}
	if len(got) != 1 || got[0].Name != "cache" || got[0].Path != "/cache" || got[0].Lease != "exclusive" {
		t.Fatalf("mounts = %+v, want the inline candy's cache mount", got)
	}
}

// TestCandyMountsForBox_MissingManifestErrors proves a `from:` candy whose manifest cannot be read is
// a LOUD error, never a silent zero.
func TestCandyMountsForBox_MissingManifestErrors(t *testing.T) {
	// No manifest written for "candy/gone".
	uf := candyMountsUF(t, t.TempDir(), []string{"gone"}, map[string]string{"gone": "candy/gone"}, nil)
	if _, err := CandyMountsForBox(uf, "probe-box"); err == nil {
		t.Fatal("CandyMountsForBox on a candy whose manifest is absent returned no error; a readable candy must never silently yield zero mounts")
	}
}

// TestCandyMountsForBox_OutermostWins proves the precedence: a box's candy mount point wins over a
// base box's same-name mount point, and a base-only mount point is still collected.
func TestCandyMountsForBox_OutermostWins(t *testing.T) {
	root := t.TempDir()
	writeCandyManifest(t, root, "candy-a", `candy-a:
    candy:
        description: outer
        mount:
            shared:
                path: /outer
                lease: exclusive
        plan:
            - check: fixture
              id: fixture
              context: [build]
              command: "true"
`)
	writeCandyManifest(t, root, "candy-b", `candy-b:
    candy:
        description: base
        mount:
            shared:
                path: /base
                lease: shared
            only-b:
                path: /ob
        plan:
            - check: fixture
              id: fixture
              context: [build]
              command: "true"
`)
	uf := &spec.UnifiedFile{RootDir: root, Candy: map[string]json.RawMessage{}}
	uf.SetBox("outer", spec.BoxConfig{Candy: candyRefs([]string{"candy-a"}), Base: "base"})
	uf.SetBox("base", spec.BoxConfig{Candy: candyRefs([]string{"candy-b"})})
	a, _ := json.Marshal(spec.InlineCandy{From: "candy-a"})
	b, _ := json.Marshal(spec.InlineCandy{From: "candy-b"})
	uf.Candy["candy-a"] = a
	uf.Candy["candy-b"] = b

	got, err := CandyMountsForBox(uf, "outer")
	if err != nil {
		t.Fatalf("CandyMountsForBox: %v", err)
	}
	byName := map[string]spec.ResolvedCandyMount{}
	for _, mp := range got {
		byName[mp.Name] = mp
	}
	if byName["shared"].Lease != "exclusive" || byName["shared"].Path != "/outer" {
		t.Errorf("shared = %+v, want the outermost box's exclusive /outer", byName["shared"])
	}
	if byName["only-b"].Path != "/ob" {
		t.Errorf("only-b = %+v, want the base box's mount point", byName["only-b"])
	}
}

// TestCandyMountsForBox_UnknownBoxEmpty proves a non-box name yields no mounts and no error, so an
// image-ref argument degrades to "no candy chain" instead of failing a config.
func TestCandyMountsForBox_UnknownBoxEmpty(t *testing.T) {
	uf := candyMountsUF(t, t.TempDir(), nil, nil, nil)
	got, err := CandyMountsForBox(uf, "not-a-box:tag")
	if err != nil {
		t.Fatalf("CandyMountsForBox(unknown box): %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("got %d mounts for a non-box, want 0", len(got))
	}
}

// TestCandyMountsForBox_LeaseDefaultIsTheSchemas pins the lease this read applies to an unwritten
// mount point to #MountPoint.lease's own CUE default, so the two cannot drift.
func TestCandyMountsForBox_LeaseDefaultIsTheSchemas(t *testing.T) {
	d, ok := sharedCueSchema().LookupPath(cue.ParsePath("#MountPoint.lease")).Default()
	if !ok {
		t.Fatal("#MountPoint.lease has no default in the schema")
	}
	want, err := d.String()
	if err != nil {
		t.Fatalf("#MountPoint.lease default: %v", err)
	}
	root := t.TempDir()
	writeCandyManifest(t, root, "candy/nolease", `nolease:
    candy:
        description: fixture
        mount:
            data:
                path: /data
        plan:
            - check: fixture
              id: fixture
              context: [build]
              command: "true"
`)
	uf := candyMountsUF(t, root, []string{"nolease"}, map[string]string{"nolease": "candy/nolease"}, nil)
	got, err := CandyMountsForBox(uf, "probe-box")
	if err != nil {
		t.Fatalf("CandyMountsForBox: %v", err)
	}
	if len(got) != 1 || got[0].Lease != want {
		t.Fatalf("mounts = %+v, want Lease=%q (#MountPoint.lease's default)", got, want)
	}
}
