package deploykit

// need_union_empty_test.go — the nil/empty distinction the need contract carries (D-HW-9): a
// `gpu: {}` need is an EMPTY, non-nil map ("any vendor"), while an absent need is nil. The
// clone and the union must preserve that distinction, or a vendorless gpu need is dropped.

import (
	"testing"

	"github.com/opencharly/spec/spec"
)

type gpuMap = map[string]struct {
	Memory    spec.Size `yaml:"memory,omitempty" json:"memory,omitempty"`
	Exclusive bool      `yaml:"exclusive,omitempty" json:"exclusive"`
}

func TestNeedUnionPreservesTheEmptyGpuNeed(t *testing.T) {
	box := spec.Need{}
	candy := spec.Need{Gpu: gpuMap{}}
	if got := unionNeed(box, candy); got.Gpu == nil {
		t.Fatal("unionNeed dropped `gpu: {}` (empty non-nil) instead of preserving the any-vendor need")
	}
	if got := unionNeed(spec.Need{Gpu: gpuMap{}}, spec.Need{}); got.Gpu == nil {
		t.Fatal("unionNeed dropped the box's `gpu: {}` when the candy declares no gpu need")
	}
	if got := unionNeed(spec.Need{}, spec.Need{}); got.Gpu != nil {
		t.Fatal("unionNeed invented a gpu need from two nil maps")
	}
}

func TestCloneNeedPreservesTheEmptyGpuNeed(t *testing.T) {
	if got := cloneNeed(spec.Need{Gpu: gpuMap{}}); got.Gpu == nil {
		t.Fatal("cloneNeed collapsed `gpu: {}` to nil")
	}
	if got := cloneNeed(spec.Need{}); got.Gpu != nil {
		t.Fatal("cloneNeed invented a gpu need from nil")
	}
}
