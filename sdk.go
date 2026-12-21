// Package sdk is the importable surface an out-of-tree charly plugin builds
// against. An external plugin serves the rows of the ONE Charly service
// (github.com/opencharly/spec/proto) it provides and calls sdk.Main or sdk.Serve
// from its main; charly connects to it over the D-PROTO-2 Unix-socket transport.
// The transport definitions live once in spec/transport so both charly and an
// external plugin share ONE definition.
package sdk

import (
	"github.com/opencharly/spec/transport"
)

// IsServeMode reports whether this process was started by core with
// CHARLY_PLUGIN_SOCKET (D-PROTO-2) rather than invoked directly as a CLI.
var IsServeMode = transport.IsServeMode

// Main is the dual-mode entry point a plugin's main() delegates to. In serve mode it serves the
// plugin's rows of the one Charly service on the descriptor CHARLY_PLUGIN_SOCKET numbers
// (D-PROTO-1, D-PROTO-2).
// Otherwise pluginMain runs cli with os.Args[1:] and exits with its status.
//
//	func main() { sdk.Main(NewServer(), cliMain) }
var Main = transport.Main

// Serve exposes a plugin's rows of the one Charly service on the descriptor CHARLY_PLUGIN_SOCKET
// numbers and blocks serving. A plugin with no CLI mode may call it directly:
//
//	func main() { sdk.Serve(NewServer()) }
var Serve = transport.Serve

// Conn is core's connected handle to a plugin's Charly method-table service.
type Conn = transport.Conn
