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
