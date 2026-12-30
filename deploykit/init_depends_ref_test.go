package deploykit

import (
	"slices"
	"testing"
)

// init_depends_ref_test.go — the REF-SHAPED `depends_candy:` direction.
//
// The init vocabulary may name its runtime candy by a pinned remote ref
// (`@github.com/opencharly/layer-supervisord:v2026.271.1817`) rather than a bare name. Every
// presence check compares against the BARE ref (the scanned map's key,
// and what a box's resolved order carries), so an un-normalized ref-shaped depends_candy matched
// NOTHING and every box reported itself unsatisfied even with the candy composed.

// TestPruneContainerInitForSystemd_RemoteKeyedSupervisord: a resolved order carrying the container
// init under its REPO-REF key must be pruned exactly as the bare name is, or supervisord reaches a
// systemd guest — the exact thing the prune exists to prevent.
func TestPruneContainerInitForSystemd_RemoteKeyedSupervisord(t *testing.T) {
	in := []string{"github.com/opencharly/layer-supervisord", "github.com/opencharly/pod-sshd"}

	got := PruneContainerInitForSystemd(in, HostContext{MachineVenue: true})
	if !slices.Equal(got, []string{"github.com/opencharly/pod-sshd"}) {
		t.Fatalf("ref-keyed supervisord must be pruned on a machine venue, got %v", got)
	}

	// A container compile (MachineVenue false) keeps the order verbatim — supervisord IS its init.
	if unchanged := PruneContainerInitForSystemd(in, HostContext{MachineVenue: false}); !slices.Equal(unchanged, in) {
		t.Fatalf("container compile must keep the order verbatim, got %v", unchanged)
	}
}

// TestPruneContainerInitForSystemd_BareSupervisordStaysPruned is a guard that the bare name is
// still pruned after the match was generalized to reuse the tolerant name rule.
func TestPruneContainerInitForSystemd_BareSupervisordStaysPruned(t *testing.T) {
	got := PruneContainerInitForSystemd([]string{"supervisord", "ripgrep"}, HostContext{MachineVenue: true})
	if !slices.Equal(got, []string{"ripgrep"}) {
		t.Fatalf("bare supervisord must stay pruned, got %v", got)
	}
}
