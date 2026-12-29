package buildkit

import "github.com/opencharly/spec/spec"

// candy_reader_fake_test.go — a minimal spec.CandyReader test double shared by every
// buildkit test that needs to hand a candy to status.go / capabilities.go / init_config.go.
//
// buildkit needs its own spec.CandyReader double.
//
// Rather than hand-duplicate all ~65 CandyReader accessors those adapters carry (R3), this
// EMBEDS the spec.CandyReader interface itself (nil by default), which makes *fakeCandyReader
// satisfy the full interface for free, and overrides ONLY the handful of accessors buildkit's
// own functions under test actually read (Capabilities/RequiresCapabilities/GetStatus/HasInit/
// GetName). Any other accessor would panic on the nil embedded interface if a test
// ever called it through this double — which is the correct failure: it means the double needs
// a new override, not a silent zero value.
type fakeCandyReader struct {
	spec.CandyReader

	name         string
	status       string
	caps         *spec.CandyCapability
	requiresCaps []string
	hasInit      map[string]bool
}

func (f *fakeCandyReader) GetName() string                     { return f.name }
func (f *fakeCandyReader) GetStatus() string                   { return f.status }
func (f *fakeCandyReader) Capabilities() *spec.CandyCapability { return f.caps }
func (f *fakeCandyReader) RequiresCapabilities() []string      { return f.requiresCaps }
func (f *fakeCandyReader) HasInit(initName string) bool        { return f.hasInit[initName] }

var _ spec.CandyReader = (*fakeCandyReader)(nil)
