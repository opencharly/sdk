package deploykit

import (
	"github.com/opencharly/sdk/buildkit"
	"github.com/opencharly/spec/spec"
)

// candy_steps_loud_failure_test.go — a resolved package set that cannot render is an error,
// never an image silently missing the packages the candy declared.

// installBox returns a box whose primary format's phase.install.container is the
// caller's, so a test can drive the render outcome directly.
func installBox(format, template string) *buildkit.ResolvedBox {
	return &buildkit.ResolvedBox{
		ResolvedBox: spec.ResolvedBox{
			Name: "install-img", User: "user", UID: 1000, GID: 1000, Home: "/home/user",
			Pkg: format, BuildFormats: []string{format}, Tags: []string{"all", format},
		},
		DistroDef: &spec.ResolvedDistro{
			Format: map[string]*spec.Format{
				format: {
					Phases: &spec.PhaseSet{
						Install: &spec.PhaseTemplates{Container: template},
					},
				},
			},
		},
	}
}
