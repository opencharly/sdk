package buildkit

import (
	"encoding/json"
	"slices"

	"github.com/opencontainers/go-digest"

	"github.com/opencharly/spec/spec"
)

// OwnCandy is the content a box writes itself, as the candy that is last in its stack (DESIGN
// D-CANDY-2), and the name that candy has in the load. ok is false for a box without such content.
//
// The name carries the digest of the content: boxes of one name in two namespaces have two candies,
// and a box that starts from another never meets its base's under its own name. The box's checks and
// description stay the box's (D-CANDY-9).
func OwnCandy(box string, img spec.BoxConfig) (name string, own *spec.CandyYAML, ok bool) {
	steps := slices.DeleteFunc(slices.Clone(img.Step), func(s spec.Step) bool { return s.Run == "" })
	if len(steps) == 0 {
		return "", nil, false
	}
	own = &spec.CandyYAML{Step: steps}
	raw, err := json.Marshal(own)
	if err != nil {
		panic("OwnCandy: " + err.Error()) // a decoded candy always marshals
	}
	name = box + "-own-" + digest.FromBytes(raw).Encoded()[:12]
	own.Name = name
	return name, own, true
}

// BoxCandies is every candy of a box in the order it is written: what it requires, then its own.
func BoxCandies(box string, img spec.BoxConfig) []spec.CandyRef {
	if name, _, ok := OwnCandy(box, img); ok {
		return append(slices.Clone(img.Require), name)
	}
	return img.Require
}
