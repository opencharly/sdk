package kit

import (
	"context"
	"fmt"

	"github.com/opencharly/spec/perhost"
	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

// local_section.go — a plugin's section of the LOCAL document, `section.<word>`, under the
// plugin's own schema (DESIGN D-STORE-2): the build plugin's is #BuildSection (D-STORE-15),
// the operations plugin's #OperationsSection (D-STORE-16). A section is the machine's, never a
// project's (D-DOC-2), so it is read from the per-host document through spec/perhost, the one
// reader of that file, never from a project's config.

// LocalSection reads `section.<word>` of the per-host document at path into a T. An absent
// file, document or section is nil and not an error; an unreadable file or a wrong-shape
// section is an error, so a malformed local document is never read as "nothing set".
func LocalSection[T any](path, word string) (*T, error) {
	doc, err := perhost.Read(path)
	if err != nil {
		return nil, fmt.Errorf("read the local document %s: %w", path, err)
	}
	if doc == nil || len(doc.Content) == 0 {
		return nil, nil
	}
	sections := perhost.Get(doc.Content[0], "section")
	if sections == nil {
		return nil, nil
	}
	if sections.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("the local document %s: section: must be a mapping", path)
	}
	section := perhost.Get(sections, word)
	if section == nil {
		return nil, nil
	}
	out := new(T)
	if err := section.Decode(out); err != nil {
		return nil, fmt.Errorf("the local document %s: section.%s: %w", path, word, err)
	}
	return out, nil
}

// LocalSectionFor reads `section.<word>` of THIS invocation's per-host document
// (DefaultDeployConfigPath, which honours the RunEnv ctx carries).
func LocalSectionFor[T any](ctx context.Context, word string) (*T, error) {
	path, err := DefaultDeployConfigPath(ctx)
	if err != nil {
		return nil, fmt.Errorf("locate the local document: %w", err)
	}
	return LocalSection[T](path, word)
}

// LocalRetention returns THIS invocation's `section.operations.retention` (D-STORE-16): what
// `charly clean` and every pruning command keep. nil means the local document sets none, and the
// operations plugin's own default applies. Retention is the machine's, never a project's
// (D-DOC-2): a project file is shared, a host's disk is not.
func LocalRetention(ctx context.Context) (*spec.Retention, error) {
	s, err := LocalSectionFor[spec.OperationsSection](ctx, "operations")
	if err != nil || s == nil {
		return nil, err
	}
	return s.Retention, nil
}
