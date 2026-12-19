package kit

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

// scaffold.go — the project/candy/box authoring ENGINE (the `charly box new` machinery), relocated
// from charly core so BOTH the core CLI (`charly box new`) AND the Wave-2 command:box plugin drive
// ONE shared authoring library (R3). Pure fs + yaml v4; the only charly-layout knowledge is the
// canonical manifest name spec.UnifiedFileName (moved to spec in #55 Phase B) plus the kit layout
// constants DefaultCandyDir/DefaultBoxDir. The functions do the filesystem work and return; the
// CALLER owns user-facing output (so kit stays presentation-free).
//
// Wall-clock stays out of kit: ScaffoldCandy writes no version stamp (the candy `version:` field is
// gone with the schema-versioning removal cutover), mirroring how the migrate helpers avoid reading
// the clock.

// scaffoldCharlyYAML is the seed charly.yml written into a fresh project. The project is immediately
// usable — the default distro/builder/init/resource build vocabulary AND sidecar templates are embedded
// in the charly binary, so there is no build vocabulary to copy or wire.
const scaffoldCharlyYAML = `# charly.yml — unified project root: the single file a project needs.
# See https://github.com/opencharly/charly for documentation.
#
# Box (image) and candy (layer) definitions are DISCOVERED per name:
#   box/<name>/charly.yml   — one box per directory
#   candy/<name>/charly.yml — one candy per directory
# The default distro/builder/init build vocabulary is EMBEDDED in the charly
# binary; declare distro:/builder:/init:/resource: here only to EXTEND or
# OVERRIDE it.
#
# Cross-kind name reuse is permitted — a single name (e.g. my-app) MAY exist
# simultaneously as a candy, a box, a pod, a vm, a kubernetes, a local, AND a deploy
# entry. charly verbs disambiguate by command context.

discover:
  - path: box
    recursive: true
  - path: candy
    recursive: true

# Where this project publishes its boxes: <image_registry>/<box>:<tag>.
default:
  image_registry: ghcr.io/example
`

// scaffoldGitignore keeps the build artefact dir + common scratch files out of git so a fresh
// project is committable as-is.
const scaffoldGitignore = `# Build artefacts
.build/

# Editor / OS
.DS_Store
*.swp
`

// ScaffoldCandy creates a new candy directory at dir/<DefaultCandyDir>/<name> with a placeholder
// manifest in the compact name-first node form. ADE mandates a description + at least one deterministic
// check: step, so the scaffold ships a minimal passing pair the author replaces. Errors if the candy
// already exists. The caller prints the created path.
func ScaffoldCandy(dir, name string) error {
	candyDir := filepath.Join(dir, DefaultCandyDir, name)

	if _, err := os.Stat(candyDir); err == nil {
		return fmt.Errorf("candy %q already exists at %s", name, candyDir)
	}

	if err := os.MkdirAll(candyDir, 0755); err != nil {
		return fmt.Errorf("creating candy directory: %w", err)
	}

	candyYml := filepath.Join(candyDir, spec.UnifiedFileName)
	candyContent := fmt.Sprintf(`# %s candy config
%s:
    candy:
        description: |
            TODO: one-line purpose of the %s candy
        # Add packages:  charly candy add-rpm %s <pkg>   (also add-deb / add-pac / add-aur / add-apk)
        plan:
            - check: the /etc/os-release marker exists (replace with a real check)
              file: /etc/os-release

# ---- HARNESS SKILL (optional) ----
# Declare this candy's harness skill as a sibling skill: node. The node carries the routing and
# names the skill's file by its location; the prose is that file, never the node (DESIGN §15). The
# file's frontmatter name is the skill's moniker, and a harness reaches it as /<bundle>:<moniker>.
# family names a family of the repo's marketplace: node; owner is this candy's name.
#   %s-skill:
#       skill:
#           description: one-line "use when …" dispatch keyword
#           location: .agents/skills/%s/SKILL.md
#           family: <marketplace-family>
#           owner: %s
#           trigger: [<the words that load the skill>]
#
# ---- MARKETPLACE (once per repo) ----
#   <marketplace-name>:
#       marketplace:
#           description: The skill corpus this repo publishes.
#           caption: <the words a harness shows>
#           imprint: <the name harness installers distribute it under>
#           keeper: <who answers for the corpus>
#           codebase: <owner>/<repo the corpus is published in>
#           license: <license>
#           family:
#               <family>: {bundle: <the name a harness installs it as>, category: images|commands|kind|development, description: …, keyword: […], profile: [developer|user|container]}
#
# ---- HARNESS HOOK (optional) ----
#   <hook-name>:
#       hook:
#           description: what the hook does
#           location: .agents/hooks/<script file>
#           event: pre_tool_use
#           matcher: Bash
`, name, name, name, name, name, name, name)
	if err := os.WriteFile(candyYml, []byte(candyContent), 0644); err != nil {
		return fmt.Errorf("creating %s: %w", spec.UnifiedFileName, err)
	}
	return nil
}

// ScaffoldProject creates an empty charly project at dir. Idempotency: errors out if dir already
// contains an charly.yml so we never silently clobber an existing project. The dir itself may exist.
func ScaffoldProject(dir string) error {
	if dir == "" {
		return fmt.Errorf("project directory must be specified")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("creating project directory: %w", err)
	}
	charlyPath := filepath.Join(dir, spec.UnifiedFileName)
	if _, err := os.Stat(charlyPath); err == nil {
		return fmt.Errorf("charly.yml already exists at %s; refusing to overwrite", charlyPath)
	}
	seed := scaffoldCharlyYAML
	if err := os.WriteFile(charlyPath, []byte(seed), 0o644); err != nil {
		return fmt.Errorf("writing charly.yml: %w", err)
	}
	if err := os.MkdirAll(filepath.Join(dir, DefaultBoxDir), 0o755); err != nil {
		return fmt.Errorf("creating box/: %w", err)
	}
	if err := os.MkdirAll(filepath.Join(dir, DefaultCandyDir), 0o755); err != nil {
		return fmt.Errorf("creating candy/: %w", err)
	}
	gitignorePath := filepath.Join(dir, ".gitignore")
	if _, err := os.Stat(gitignorePath); os.IsNotExist(err) {
		if err := os.WriteFile(gitignorePath, []byte(scaffoldGitignore), 0o644); err != nil {
			return fmt.Errorf("writing .gitignore: %w", err)
		}
	}
	return nil
}

// AddBox writes a new box to its discovered per-box file box/<name>/charly.yml as a keyless candy
// node — `<name>: {description, from: <source>, require: [...]}` — starting from the named source
// node (DESIGN §14.1, §16.1): the source names its os, and the os fixes the package format. If
// layers is non-nil it populates the box's `require:` composition list. Errors if source is empty
// or if box/<name>/charly.yml exists.
func AddBox(dir, name, source string, layers []string) error {
	if name == "" {
		return fmt.Errorf("box name must be specified")
	}
	if source == "" {
		return fmt.Errorf("box %q: name the source node it starts from (from), e.g. arch-image", name)
	}
	dest := filepath.Join(dir, DefaultBoxDir, name, spec.UnifiedFileName)
	if FileExists(dest) {
		return fmt.Errorf("box %q already exists at %s", name, dest)
	}
	inner := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	inner.Content = append(inner.Content,
		yamlScalar("description"), yamlScalar("TODO: one-line purpose of the "+name+" box"),
		yamlScalar("from"), yamlScalar(source),
	)
	if len(layers) > 0 {
		reqNode := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		for _, l := range layers {
			reqNode.Content = append(reqNode.Content, yamlScalar(l))
		}
		inner.Content = append(inner.Content, yamlScalar("require"), reqNode)
	}
	wrapper := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	wrapper.Content = append(wrapper.Content, yamlScalar(name), inner)
	doc := &yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{wrapper}}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return fmt.Errorf("creating box directory: %w", err)
	}
	return SaveYAMLNodeFile(dest, doc)
}

// yamlScalar is one `!!str` scalar YAML node of v.
func yamlScalar(v string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: v}
}
