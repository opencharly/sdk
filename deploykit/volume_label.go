package deploykit

import "github.com/opencharly/spec/spec"

// labelVolumeEntries builds the ai.opencharly.volume label value: the authored name, the
// container path and the sharing. `sharing` is omitempty, so an exclusive volume keeps the
// pre-sharing label byte-identical.
func labelVolumeEntries(volumes []VolumeMount, boxName string) []spec.LabelVolumeEntry {
	entries := make([]spec.LabelVolumeEntry, 0, len(volumes))
	for _, v := range volumes {
		entries = append(entries, spec.LabelVolumeEntry{Name: bareLabelVolumeName(v, boxName, boxName, ""), Path: v.ContainerPath, Sharing: v.Sharing})
	}
	return entries
}
