package loaderkit

import (
	"encoding/json"
	"testing"

	"github.com/opencharly/spec/spec"
)

// TestPopulateFromYAMLWritesVolumesAndAliases is the producer test for the two fields that have NO
// adapter accessor — the adapter reads their CandyView twins — so this is the ONLY place their
// encoding is pinned. The body's coverage claim rests on it.
//
// The IR carries them as OPAQUE BYTES (DESIGN.md 3.1, I1/D-SCH-7): the producer must write exactly
// the JSON the authored lists serialise to, and must write NOTHING for an empty list, because "[]"
// is two non-empty bytes and a len(body) > 0 predicate would answer true for a candy declaring none.
func TestPopulateFromYAMLWritesVolumesAndAliases(t *testing.T) {
	t.Run("authored lists become their JSON bytes", func(t *testing.T) {
		m := &spec.CandyModel{}
		ly := &spec.CandyYAML{
			Name:  "demo",
			Mount: map[string]spec.MountPoint{"workspace": {Path: "/workspace"}},
			Alias: []spec.CandyAlias{{Name: "app", Command: "/opt/app"}},
		}
		if _, err := populateFromYAML(m, &spec.CandyView{}, ly); err != nil {
			t.Fatal(err)
		}

		if len(m.Volumes) == 0 {
			t.Fatal("m.Volumes is empty — the producer dropped the authored mount points")
		}
		var volts map[string]spec.MountPoint
		if err := json.Unmarshal(m.Volumes, &volts); err != nil {
			t.Fatalf("m.Volumes is not decodable JSON (%q): %v", m.Volumes, err)
		}
		if len(volts) != 1 || volts["workspace"].Path != "/workspace" {
			t.Fatalf("round-tripped mounts = %+v, want the authored entry", volts)
		}

		if len(m.Aliases) == 0 {
			t.Fatal("m.Aliases is empty — the producer dropped the authored aliases")
		}
		var als []spec.CandyAlias
		if err := json.Unmarshal(m.Aliases, &als); err != nil {
			t.Fatalf("m.Aliases is not decodable JSON (%q): %v", m.Aliases, err)
		}
		if len(als) != 1 || als[0].Name != "app" || als[0].Command != "/opt/app" {
			t.Fatalf("round-tripped aliases = %+v, want the authored entry", als)
		}
	})

	t.Run("no authored lists leave the bodies empty", func(t *testing.T) {
		m := &spec.CandyModel{}
		if _, err := populateFromYAML(m, &spec.CandyView{}, &spec.CandyYAML{Name: "demo"}); err != nil {
			t.Fatal(err)
		}
		if len(m.Volumes) != 0 || len(m.Aliases) != 0 {
			t.Fatalf("m.Volumes=%q m.Aliases=%q for a candy with neither, want empty bodies", m.Volumes, m.Aliases)
		}
	})

	// The empty-non-nil case: the guard rule these two fields share with every other slice.
	t.Run("EMPTY non-nil lists are also no bodies", func(t *testing.T) {
		m := &spec.CandyModel{}
		if _, err := populateFromYAML(m, &spec.CandyView{}, &spec.CandyYAML{
			Name:  "demo",
			Mount: map[string]spec.MountPoint{},
			Alias: []spec.CandyAlias{},
		}); err != nil {
			t.Fatal(err)
		}
		if len(m.Volumes) != 0 || len(m.Aliases) != 0 {
			t.Fatalf("m.Volumes=%q m.Aliases=%q for EMPTY non-nil lists, want empty bodies", m.Volumes, m.Aliases)
		}
	})
}

// TestPopulateFromYAMLWritesTheVIEWVolumesAndAliases covers the view half: populateFromYAML fills
// BOTH the model and the view from the same authored list, so the view's bodies must decode back to
// the same entries. Without this, the producer's view-side encode had no assertion at all — the
// deploykit fixtures build CandyView values directly and would pass with or without it.
func TestPopulateFromYAMLWritesTheVIEWVolumesAndAliases(t *testing.T) {
	m := &spec.CandyModel{}
	v := &spec.CandyView{}
	ly := &spec.CandyYAML{
		Name:  "demo",
		Mount: map[string]spec.MountPoint{"workspace": {Path: "/workspace"}},
		Alias: []spec.CandyAlias{{Name: "app", Command: "/opt/app"}},
	}
	if _, err := populateFromYAML(m, v, ly); err != nil {
		t.Fatal(err)
	}

	if len(v.Volumes) == 0 || len(v.Aliases) == 0 {
		t.Fatalf("the view bodies are empty (volumes=%q aliases=%q) — the producer dropped them", v.Volumes, v.Aliases)
	}
	var volts map[string]spec.MountPoint
	if err := json.Unmarshal(v.Volumes, &volts); err != nil {
		t.Fatalf("view mounts are not decodable JSON (%q): %v", v.Volumes, err)
	}
	if len(volts) != 1 || volts["workspace"].Path != "/workspace" {
		t.Fatalf("view mounts round-tripped to %+v, want the authored entry", volts)
	}
	var als []spec.CandyAlias
	if err := json.Unmarshal(v.Aliases, &als); err != nil {
		t.Fatalf("view aliases are not decodable JSON (%q): %v", v.Aliases, err)
	}
	if len(als) != 1 || als[0].Name != "app" {
		t.Fatalf("view aliases round-tripped to %+v, want the authored entry", als)
	}

	// The model and the view carry the same bytes — one encode, shared.
	if string(m.Volumes) != string(v.Volumes) || string(m.Aliases) != string(v.Aliases) {
		t.Fatalf("model and view bodies differ — the producer must encode the authored list once")
	}

	// And an empty list leaves BOTH empty.
	m2, v2 := &spec.CandyModel{}, &spec.CandyView{}
	if _, err := populateFromYAML(m2, v2, &spec.CandyYAML{Name: "demo"}); err != nil {
		t.Fatal(err)
	}
	if len(m2.Volumes) != 0 || len(v2.Volumes) != 0 || len(m2.Aliases) != 0 || len(v2.Aliases) != 0 {
		t.Fatalf("empty lists produced bodies: model(v=%q a=%q) view(v=%q a=%q)", m2.Volumes, m2.Aliases, v2.Volumes, v2.Aliases)
	}
}
