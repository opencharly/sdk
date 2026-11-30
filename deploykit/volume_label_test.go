package deploykit

import (
	"encoding/json"
	"testing"
)

// TestLabelVolumeEntries: the ai.opencharly.volume label carries the resolved sharing and
// omits it for an exclusive volume, so an exclusive-only image keeps its old bytes.
func TestLabelVolumeEntries(t *testing.T) {
	volumes := []VolumeMount{
		{VolumeName: "charly-app-models", ContainerPath: "/models", Sharing: "shared"},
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
