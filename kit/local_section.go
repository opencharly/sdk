package kit

import (
	"context"
	"fmt"

	"github.com/opencharly/spec/perhost"
	"github.com/opencharly/spec/spec"
)

// local_section.go — the first-party plugin sections of the LOCAL document (DESIGN D-STORE-2):
// the build plugin's `section.build` (#BuildSection, D-STORE-15) and the operations plugin's
// `section.operations` (#OperationsSection, D-STORE-16). How a machine builds and what it keeps
// are the machine's, never a project's (D-DOC-2), so they are read from the per-host document
// through spec/perhost, the ONE reader of that file (the same reader the ledger and the cache use),
// never from a project's config.

// LocalSection reads the `section:` of the per-host document at path. An absent file, an empty
// document or an absent `section:` is the empty section and NOT an error; an unreadable file or a
// wrong-shape section is an error, so a malformed local document is never read as "nothing set".
func LocalSection(path string) (spec.DocumentSection, error) {
	var out spec.DocumentSection
	doc, err := perhost.Read(path)
	if err != nil {
		return out, fmt.Errorf("read the local document %s: %w", path, err)
	}
	if doc == nil || len(doc.Content) == 0 {
		return out, nil
	}
	sv := perhost.Get(doc.Content[0], "section")
	if sv == nil {
		return out, nil
	}
	if err := sv.Decode(&out); err != nil {
		return spec.DocumentSection{}, fmt.Errorf("the local document %s: section: %w", path, err)
	}
	return out, nil
}

// LocalSectionFor reads the `section:` of THIS invocation's per-host document
// (DefaultDeployConfigPath, which honours the RunEnv ctx carries).
func LocalSectionFor(ctx context.Context) (spec.DocumentSection, error) {
	path, err := DefaultDeployConfigPath(ctx)
	if err != nil {
		return spec.DocumentSection{}, fmt.Errorf("locate the local document: %w", err)
	}
	return LocalSection(path)
}

// LocalRetention returns THIS invocation's `section.operations.retention` (D-STORE-16): what
// `charly clean` and every pruning command keep. nil means the local document sets none, and the
// operations plugin's own default applies. Retention is the machine's, never a project's
// (D-DOC-2): a project file is shared, a host's disk is not.
func LocalRetention(ctx context.Context) (*spec.Retention, error) {
	s, err := LocalSectionFor(ctx)
	if err != nil {
		return nil, err
	}
	if s.Operations == nil {
		return nil, nil
	}
	return s.Operations.Retention, nil
}
