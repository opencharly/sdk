package deploykit

import (
	"testing"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/cuecontext"
	sdkschema "github.com/opencharly/spec/schema"
	"github.com/opencharly/spec/schemaconcat"
)

// TestVolumeDefaultsMatchTheSchema pins the defaults deploykit restates to the pinned spec schema's
// own CUE defaults (D-VOL-3, D-VOL-6): an unwritten lease is #MountPoint.lease's default and an
// unwritten backing is #VolumeFields.type's, so a schema change that moves either default fails here
// before it can drift from the code that applies it.
func TestVolumeDefaultsMatchTheSchema(t *testing.T) {
	src, _, err := schemaconcat.ConcatSchema(sdkschema.FS, ".", nil)
	if err != nil {
		t.Fatalf("concat the spec schema: %v", err)
	}
	schema := cuecontext.New().CompileString(src)
	if err := schema.Err(); err != nil {
		t.Fatalf("compile the spec schema: %v", err)
	}
	for _, tc := range []struct {
		path string
		want string
	}{
		{"#MountPoint.lease", DefaultVolumeLease},
		{"#VolumeFields.type", DefaultVolumeBacking},
	} {
		d, ok := schema.LookupPath(cue.ParsePath(tc.path)).Default()
		if !ok {
			t.Errorf("%s has no default in the schema", tc.path)
			continue
		}
		got, err := d.String()
		if err != nil {
			t.Errorf("%s default is not a string: %v", tc.path, err)
			continue
		}
		if got != tc.want {
			t.Errorf("%s default = %q, deploykit applies %q", tc.path, got, tc.want)
		}
	}
}

// TestVolumeWriterLease_UnwrittenModeIsExclusive proves an unwritten lease mode takes the schema
// default, `exclusive`: a second writer of the volume is refused while the first holds it.
func TestVolumeWriterLease_UnwrittenModeIsExclusive(t *testing.T) {
	root := t.TempDir()
	first := leaseRequest(root, "db", "deploy-a")
	first.Mode = ""
	held, err := AcquireVolumeWriterLease(first)
	if err != nil {
		t.Fatalf("first writer: %v", err)
	}
	defer func() {
		if err := held.Release(); err != nil {
			t.Errorf("release: %v", err)
		}
	}()
	second := leaseRequest(root, "db", "deploy-b")
	second.Mode = ""
	if _, err := AcquireVolumeWriterLease(second); err == nil {
		t.Fatal("a second writer with no written mode was admitted; want the exclusive refusal")
	}
}
