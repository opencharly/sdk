package packagekit

// variants.go — resolve a variant from the packaging section (DESIGN D-CANDY-6).
// Each `variant` entry is one package of the family: the variant keyed by the
// packaging `name` is the package of that name, and every other variant `<v>` is
// the package `<name>-<v>`. No format carries a default of its own: the family is
// the same in every format.

import (
	"fmt"
	"sort"

	"github.com/opencharly/spec/spec"
)

// ResolveVariant returns the package name and the variant for a (format, variant)
// pair. variant == "" selects the variant keyed by the packaging name. The format
// must be one the section builds (a `formats` entry).
func ResolveVariant(pkg *spec.Packaging, format, variant string) (name string, v *spec.PackagingVariant, err error) {
	if pkg == nil {
		return "", nil, fmt.Errorf("no packaging section")
	}
	if pkg.Name == "" {
		return "", nil, fmt.Errorf("packaging.name is empty")
	}
	if pkg.Formats[format] == nil {
		return "", nil, fmt.Errorf("packaging.formats has no %q entry", format)
	}
	if variant == "" {
		variant = pkg.Name
	}
	v = pkg.Variant[variant]
	if v == nil {
		return "", nil, fmt.Errorf("packaging.variant has no %q entry", variant)
	}
	return variantPackageName(pkg.Name, variant), v, nil
}

// variantPackageName is the one naming rule: the variant keyed by the packaging
// name is that name, and every other variant `<v>` is `<name>-<v>`.
func variantPackageName(name, variant string) string {
	if variant == name {
		return name
	}
	return name + "-" + variant
}

// FamilyNames returns every package name the packaging section produces, sorted.
// It is the input the nFPM config uses to declare the family's mutual
// Provides/Conflicts: every variant installs the SAME paths, so the family
// members are mutually-exclusive packages over a shared file set, with the base
// name provided by whichever member is installed and no Replaces between them (a
// mutual replace makes `-Syu` unresolvable — see nfpm_config.go).
func FamilyNames(pkg *spec.Packaging) []string {
	if pkg == nil {
		return nil
	}
	names := make([]string, 0, len(pkg.Variant))
	for variant := range pkg.Variant {
		names = append(names, variantPackageName(pkg.Name, variant))
	}
	sort.Strings(names)
	return names
}

// VariantNames returns the variant keys, the one keyed by the packaging name first
// and the rest sorted. The distro workflows loop over them.
func VariantNames(pkg *spec.Packaging) []string {
	if pkg == nil {
		return nil
	}
	var names []string
	for variant := range pkg.Variant {
		if variant != pkg.Name {
			names = append(names, variant)
		}
	}
	sort.Strings(names)
	if pkg.Variant[pkg.Name] != nil {
		names = append([]string{pkg.Name}, names...)
	}
	return names
}
