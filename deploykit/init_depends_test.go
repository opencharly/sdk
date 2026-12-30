package deploykit

import (
	"github.com/opencharly/spec/spec"
)

// init_depends_test.go — the fixtures of the init `depends_candy:` injection.

// boxCfg builds a one-or-more-box *spec.Config from name → authored candy list.
func boxCfg(boxes map[string][]string) *spec.Config {
	cfg := &spec.Config{Box: spec.BoxMap{}, PluginKinds: fedoraSourceKinds()}
	for name, candies := range boxes {
		cfg.SetBox(name, spec.BoxConfig{From: "fedora-image", Require: candies})
	}
	return cfg
}
