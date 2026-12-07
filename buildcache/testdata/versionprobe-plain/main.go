package main

// A distinct module source: the plain arm must MISS the cache on content, not on a name.
import (
	"fmt"

	"github.com/opencharly/sdk"
)

func main() { fmt.Println(sdk.PluginVersion) }
