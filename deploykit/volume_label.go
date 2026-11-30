package deploykit

import "github.com/opencharly/spec/spec"

// labelVolumeEntries builds the ai.opencharly.volume label value: the authored name, the
// container path and the sharing. `sharing` is omitempty, so an exclusive volume keeps the
// pre-sharing label byte-identical.
func labelVolumeEntries(volumes []VolumeMount, boxName string) []spec.LabelVolumeEntry {
	entries := make([]spec.LabelVolumeEntry, 0, len(volumes))
	for _, v := range volumes {
		entries = append(entries, labelVolumeEntry(v, boxName))
	}
	return entries
}

// labelVolumeEntry is the ONE constructor of a label volume entry. Both label-writing paths
// (the generator's label emitter and the render-prep metadata) go through it, so a field added
// to the label can never be carried on one path and dropped on the other — the defect that
// silently stripped `sharing` from every image built through render prep.
func labelVolumeEntry(v VolumeMount, boxName string) spec.LabelVolumeEntry {
	return spec.LabelVolumeEntry{Name: bareLabelVolumeName(v, boxName, boxName, ""), Path: v.ContainerPath, Sharing: v.Sharing}
}

// bakedLabelVolume is the render-prep (build) path's label volume list. It exists as its own
// function so the path that dropped `sharing` is directly testable: a revert to an inline
// Name+Path construction fails TestBakedLabelVolumeCarriesSharing.
func bakedLabelVolume(volumes []VolumeMount, boxName string) []spec.LabelVolumeEntry {
	if len(volumes) == 0 {
		return nil
	}
	return labelVolumeEntries(volumes, boxName)
}
