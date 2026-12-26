// Command plaintype is a plugin of one capability type whose binding is its name, for the tests of plugintest.
package main

import (
	"github.com/opencharly/sdk"
	"github.com/opencharly/spec/transport"
)

func main() {
	transport.Main(sdk.NewTypeServer("example.com/plaintype", "badge", sdk.BindName), func([]string) int { return 2 })
}
