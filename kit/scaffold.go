package kit

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

// scaffold.go — what `charly box new` writes: a project, a candy or a box. The functions write files
// and return; the caller prints.

// scaffoldCharlyYAML is the root document of a new project. `repo:` makes its directory a project
// (DESIGN §11.2); the author replaces both placeholders.
const scaffoldCharlyYAML = `# The root document of this project. https://github.com/opencharly/charly
#
#   box/<name>/charly.yml    one box per directory
#   candy/<name>/charly.yml  one candy per directory
#
# A name is defined once in a project.

# The repository of this project: <owner>/<name>.
repo: example/my-project

discover: [box, candy]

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

// scaffoldHarnessExamples is the commented harness section a new candy ends with; %[1]s is the
// candy's name.
const scaffoldHarnessExamples = `# ---- HARNESS SKILL (optional) ----
# Declare this candy's harness skill as a sibling skill: node. The node carries the routing and
# names the skill's file by its location; the prose is that file, never the node (DESIGN §15). The
# file's frontmatter name is the skill's moniker, and a harness reaches it as /<bundle>:<moniker>.
# family names a family of the repo's marketplace: node; owner is this candy's name.
#   %[1]s-skill:
#       skill:
#           description: one-line "use when …" dispatch keyword
#           location: .agents/skills/%[1]s/SKILL.md
#           family: <marketplace-family>
#           owner: %[1]s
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
#           matcher: Bash`

// ScaffoldCandy writes a new candy to dir/<DefaultCandyDir>/<name>: one package and a check of it,
// which the author replaces, because a candy has content of its own (D-VAL-8). Errors if the candy
// already exists. The caller prints the created path.
func ScaffoldCandy(dir, name string) error {
	return writeCandyNode(dir, DefaultCandyDir, name, fmt.Sprintf(scaffoldHarnessExamples, name),
		yamlScalar("package"), yamlList("jq"),
		yamlScalar("step"), &yaml.Node{Kind: yaml.SequenceNode, Content: []*yaml.Node{yamlMap(
			yamlScalar("check"), yamlScalar("jq is installed"),
			yamlScalar("package"), yamlMap(yamlScalar("name"), yamlScalar("jq")),
		)}},
	)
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

// AddBox writes a new box to box/<name>/charly.yml, starting from the named source node (DESIGN
// §14.1, §16.1): the source names its os, and the os fixes the package format. candies, when there are
// any, become its `require:` list. Errors if source is empty or the box exists.
func AddBox(dir, name, source string, candies []string) error {
	if source == "" {
		return fmt.Errorf("box %q: name the source node it starts from (from), e.g. arch-image", name)
	}
	field := []*yaml.Node{yamlScalar("from"), yamlScalar(source)}
	if len(candies) > 0 {
		field = append(field, yamlScalar("require"), yamlList(candies...))
	}
	return writeCandyNode(dir, DefaultBoxDir, name, "", field...)
}

// writeCandyNode writes the document of one new candy, dir/<sub>/<name>/charly.yml: the node, with a
// placeholder description before field, and foot as the comment below it. A box is a candy with
// `from:` (`#Candy`), so both have this one form.
func writeCandyNode(dir, sub, name, foot string, field ...*yaml.Node) error {
	if name == "" {
		return fmt.Errorf("%s name must be specified", sub)
	}
	if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
		return fmt.Errorf("creating %s/: %w", sub, err)
	}
	dest := filepath.Join(dir, sub, name)
	if err := os.Mkdir(dest, 0o755); err != nil {
		return fmt.Errorf("creating %s %q: %w", sub, name, err)
	}
	body := yamlMap(append([]*yaml.Node{
		yamlScalar("description"), yamlScalar(fmt.Sprintf("TODO: one-line purpose of the %s %s", name, sub)),
	}, field...)...)
	return SaveYAMLNodeFile(filepath.Join(dest, spec.UnifiedFileName), &yaml.Node{
		Kind: yaml.DocumentNode, Content: []*yaml.Node{yamlMap(yamlScalar(name), body)}, FootComment: foot,
	})
}

// yamlMap is a mapping of the given keys and values, in order.
func yamlMap(content ...*yaml.Node) *yaml.Node {
	return &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: content}
}

// yamlList is a sequence of plain values.
func yamlList(value ...string) *yaml.Node {
	list := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	for _, v := range value {
		list.Content = append(list.Content, yamlScalar(v))
	}
	return list
}

// yamlScalar is one `!!str` scalar YAML node of v.
func yamlScalar(v string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: v}
}
