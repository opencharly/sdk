package deploykit

import (
	"testing"
)

// A box that composes the init candy through its WRAPPER REPO is satisfied, and must
// not be reported. A candy at the root of a repository has the name of the repository, so
// `@github.com/opencharly/layer-supervisord` scans as "layer-supervisord" while the
// entity it defines - the one depends_candy names - is "supervisord". Judged
// by the scanned name alone, a box that composes the candy explicitly would count as
// unsatisfied.
func TestOrderSatisfiesInitDependsAcrossWrapperRepoNames(t *testing.T) {
	for _, tc := range []struct {
		name  string
		order []string
		want  bool
	}{
		{"the entity itself, in-repo", []string{"supervisord"}, true},
		{"the wrapper repo, bare ref", []string{"github.com/opencharly/layer-supervisord"}, true},
		{"a pod- wrapper", []string{"github.com/opencharly/pod-supervisord"}, true},
		{"a sub-path candy ref", []string{"github.com/opencharly/x/candy/supervisord"}, true},
		{"an unrelated candy", []string{"github.com/opencharly/pod-dbus"}, false},
		{"a near-miss substring must NOT match", []string{"supervisord-extras"}, false},
		{"empty order", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := orderSatisfiesInitDepends(tc.order, "supervisord"); got != tc.want {
				t.Errorf("orderSatisfiesInitDepends(%v) = %v, want %v", tc.order, got, tc.want)
			}
		})
	}
}
