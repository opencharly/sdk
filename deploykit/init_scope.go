package deploykit

import (
	"slices"

	"github.com/opencharly/spec/spec"
)

// init_scope.go — the ONE service-trigger predicate for init systems and the image-scoped
// CandyReader whose HasInit reads a candy's #Content resolved for one image.
//
// An init is selected from the services an image actually resolves: a candy's base service and
// its `os_override:` sections resolved over the image's tag chain (ResolveContent). The
// scan-time CandyView.InitSystems map answers graph admission; selection uses this image-scoped
// reader so an `os_override:` service triggers its init only on the images that select that tag.

// ServicesTriggerInit reports whether a resolved service map triggers def. An init
// participates in service detection only when its candy_fields includes "service". A service
// entry with `exec:` matches an init that renders a ServiceTemplate; an entry without `exec:`
// (the unit the OS package ships) matches an init whose ServiceSchema.SupportsPackaged is set.
func ServicesTriggerInit(services map[string]spec.Service, def *spec.ResolvedInit) bool {
	if def == nil || !slices.Contains(def.CandyFields, "service") {
		return false
	}
	for _, entry := range services {
		// An entry without `exec:` is the unit the OS package ships.
		if entry.Exec == "" {
			if def.ServiceSchema != nil && def.ServiceSchema.SupportsPackaged {
				return true
			}
			continue
		}
		if def.ServiceSchema != nil && def.ServiceSchema.ServiceTemplate != "" {
			return true
		}
	}
	return false
}

// imageScopedCandyReader is a spec.CandyReader whose HasInit answers for one image: the
// candy triggers initName when its #Content resolved over img's tag chain carries a triggering
// service, or when an image-independent candy_file glob matches. Every other accessor is the
// embedded reader's.
type imageScopedCandyReader struct {
	CandyModel
	content  ResolvedContent
	initDefs map[string]*spec.ResolvedInit
}

// HasInit reports whether this candy triggers initName for the reader's image. A missing init
// definition answers false.
func (r *imageScopedCandyReader) HasInit(initName string) bool {
	def := r.initDefs[initName]
	if def == nil {
		return false
	}
	if ServicesTriggerInit(r.content.Services, def) {
		return true
	}
	return len(def.CandyFiles) > 0 && len(initUnitFiles(def, r.CandyModel)) > 0
}

// imageScopedLayers returns a copy of layers whose readers answer HasInit for img. A nil img
// resolves each candy's base content alone; a nil defs map answers false for every init.
func imageScopedLayers(layers map[string]CandyModel, defs map[string]*spec.ResolvedInit, img *ResolvedBox) map[string]CandyModel {
	out := make(map[string]CandyModel, len(layers))
	for name, layer := range layers {
		if layer == nil {
			out[name] = nil
			continue
		}
		out[name] = &imageScopedCandyReader{
			CandyModel: layer,
			content:    ResolveContent(layer, img),
			initDefs:   defs,
		}
	}
	return out
}
