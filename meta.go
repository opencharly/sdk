package sdk

import (
	"context"
	"io/fs"

	pb "github.com/opencharly/spec/proto"
)

// meta.go carries the ONE shared PluginMetaServer implementation. A plugin's meta constructor is
// a single `sdk.NewMeta(caps, schemaFS)` call carrying only the genuinely per-plugin data (its
// provided capabilities and its embedded schema FS); the release identity Describe advertises is
// DERIVED (version.go), never a hand-kept literal.

// MetaOption configures a plugin's meta server.
type MetaOption func(*fixedMeta)

// FromModule names the plugin's own Go module. A plugin COMPILED INTO the host passes it so its
// version resolves from the host binary's build info (its go.mod dependency version); the default
// external placement needs no option — the builder injects PluginVersion from the ref it resolved.
func FromModule(path string) MetaOption {
	return func(m *fixedMeta) { m.modulePath = path }
}

// fixedMeta is the shared PluginMeta implementation NewMeta returns. Its Describe advertises the
// plugin's capabilities + its CUE schema via BuildCapabilities (schema dir fixed to "schema" by
// convention), composing that schema as a module instance and failing loudly before serving if it
// is broken or empty.
type fixedMeta struct {
	pb.UnimplementedPluginMetaServer
	version    string
	modulePath string
	caps       []ProvidedCapability
	requires   []Requirement
	schemaFS   fs.FS
}

func (m *fixedMeta) Describe(context.Context, *pb.Empty) (*pb.Capabilities, error) {
	return BuildCapabilitiesWithRequires(m.version, m.caps, m.requires, m.schemaFS, "schema")
}

// NewMeta returns the shared PluginMetaServer for a plugin: its Describe reply carries caps, the
// derived release identity and the CUE schema embedded at schemaFS's "schema" dir.
func NewMeta(caps []ProvidedCapability, schemaFS fs.FS, opts ...MetaOption) pb.PluginMetaServer {
	return NewMetaWithRequires(caps, nil, schemaFS, opts...)
}

// NewMetaWithRequires is NewMeta plus the plugin's declared inter-plugin dependencies (the wire
// Capabilities.requires field), so a plugin that depends on peers advertises them over Describe
// for the host to resolve + connect declaratively.
func NewMetaWithRequires(caps []ProvidedCapability, requires []Requirement, schemaFS fs.FS, opts ...MetaOption) pb.PluginMetaServer {
	m := &fixedMeta{caps: caps, requires: requires, schemaFS: schemaFS}
	for _, opt := range opts {
		opt(m)
	}
	m.version = version(m.modulePath)
	return m
}
