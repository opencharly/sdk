package deploykit

import (
	"encoding/json"
	"testing"

	"github.com/opencharly/sdk/internal/needtest"

	"github.com/opencharly/sdk/buildkit"
)

// TestProjectResolvedBoxCarriesNeed pins that the view a consumer reads holds the box's declared
// need (DESIGN D-CAP-6: the box's needs are part of a deployment's).
func TestProjectResolvedBoxCarriesNeed(t *testing.T) {
	var b buildkit.ResolvedBox
	if err := json.Unmarshal([]byte(`{"name":"demo","need":{"device":{"kvm":{}}}}`), &b); err != nil {
		t.Fatal(err)
	}
	view := ProjectResolvedBox(&b)
	if _, ok := needtest.Entries(t, view.Need, "device")["kvm"]; !ok {
		t.Errorf("the view's need = %+v, want the box's kvm device", view.Need)
	}
}
