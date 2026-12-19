package loaderkit

import (
	"errors"
	"fmt"
	"io/fs"
	"os"

	"cuelang.org/go/cue"
	"github.com/opencharly/spec/spec"
)

// SystemPlugins reads the package's plugin declarations before the project
// config stack can replace them. The caller adds them as a distinct closure root.
func SystemPlugins() (map[string]spec.PluginRef, error) {
	path := os.Getenv(SystemConfigEnv)
	if path == "" {
		path = DefaultSystemConfigPath
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]spec.PluginRef{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read system plugin roots %s: %w", path, err)
	}
	doc, err := CueDocFromYAML(path, raw)
	if err != nil {
		return nil, fmt.Errorf("read system plugin roots %s: %w", path, err)
	}
	roots := doc.LookupPath(cue.ParsePath("plugin"))
	if !roots.Exists() {
		return map[string]spec.PluginRef{}, nil
	}
	shape, err := schemaDef(path, "#PluginSet")
	if err != nil {
		return nil, err
	}
	checked := shape.Unify(roots)
	if err := checked.Validate(cue.Concrete(true)); err != nil {
		return nil, fmt.Errorf("%s: plugin: %w", path, err)
	}
	out := make(map[string]spec.PluginRef)
	if err := checked.Decode(&out); err != nil {
		return nil, fmt.Errorf("%s: plugin: %w", path, err)
	}
	return out, nil
}
