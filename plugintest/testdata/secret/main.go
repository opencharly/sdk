// Command secret serves the secret driver `drawer`, which keeps its secrets in memory.
package main

import (
	"context"
	"slices"
	"sync"

	"github.com/opencharly/sdk"
	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/transport"
)

func main() {
	var one sync.Mutex
	kept := map[spec.Name]spec.Base64{}
	transport.Main(sdk.NewDriverServer("example.com/drawer", "drawer", sdk.DriverMethods{
		Read: func(_ context.Context, in spec.SecretKey) (spec.SecretValue, error) {
			one.Lock()
			defer one.Unlock()
			value, held := kept[in.Name]
			if in.Name == "stuck" {
				return spec.SecretValue{}, callerror.Errorf("unavailable", "the drawer is stuck")
			}
			if in.Name == "spoiled" {
				return spec.SecretValue{Value: "hunter2!"}, nil
			}
			if !held {
				return spec.SecretValue{}, callerror.Errorf("not_found", "the drawer holds no secret %q", in.Name)
			}
			return spec.SecretValue{Value: value}, nil
		},
		Write: func(_ context.Context, in spec.SecretWrite) error {
			one.Lock()
			defer one.Unlock()
			kept[in.Name] = in.Value
			return nil
		},
		Enumerate: func(context.Context, spec.EnumerateInput) (spec.NameList, error) {
			one.Lock()
			defer one.Unlock()
			names := spec.NameList{Name: []spec.Name{}}
			for name := range kept {
				names.Name = append(names.Name, name)
			}
			slices.Sort(names.Name)
			return names, nil
		},
		Erase: func(_ context.Context, in spec.SecretKey) error {
			one.Lock()
			defer one.Unlock()
			if _, held := kept[in.Name]; !held {
				return callerror.Errorf("not_found", "the drawer holds no secret %q", in.Name)
			}
			delete(kept, in.Name)
			return nil
		},
	}), func([]string) int { return 2 })
}
