// Command grantedtype is a plugin of one capability type that has no binding of its own, for the tests of plugintest.
package main

import (
	"github.com/opencharly/sdk"
	"github.com/opencharly/spec/transport"
)

func main() {
	transport.Main(sdk.NewTypeServer("example.com/grantedtype", "lamp", nil), func([]string) int { return 2 })
}
