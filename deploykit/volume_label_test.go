package deploykit

import (
	"encoding/json"
	"testing"
)

// TestLabelVolumeEntries: the ai.opencharly.volume label carries the resolved sharing and
// omits it for an exclusive volume, so an exclusive-only image keeps its old bytes.
func TestLabelVolumeEntries(t *testing.T) {
	volumes := []VolumeMount{
		{VolumeName: "charly-shared-app-models", ContainerPath: "/models", Sharing: "shared"},
		{VolumeName: "charly-app-data", ContainerPath: "/data"},
	}
	got, err := json.Marshal(labelVolumeEntries(volumes, "app"))
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	want := `[{"name":"models","path":"/models","sharing":"shared"},{"name":"data","path":"/data"}]`
	if string(got) != want {
		t.Errorf("volume label = %s, want %s", got, want)
	}
}

// TestBakedLabelVolumeCarriesSharing is the regression test for the build path: the render-prep
// label list must carry a shared volume's `sharing`, which the former inline construction
// dropped (the defect the live check-pod bed measured).
func TestBakedLabelVolumeCarriesSharing(t *testing.T) {
	got := bakedLabelVolume([]VolumeMount{
		{VolumeName: "charly-shared-app-models", ContainerPath: "/models", Sharing: "shared"},
		{VolumeName: "charly-app-data", ContainerPath: "/data"},
	}, "app")
	if len(got) != 2 {
		t.Fatalf("entries = %d, want 2", len(got))
	}
	if got[0].Name != "models" || got[0].Sharing != "shared" {
		t.Errorf("shared entry = %+v, want name models + sharing shared", got[0])
	}
	if got[1].Name != "data" || got[1].Sharing != "" {
		t.Errorf("exclusive entry = %+v, want name data + no sharing", got[1])
	}
	if bakedLabelVolume(nil, "app") != nil {
		t.Error("no volumes must yield no label list")
	}
}
