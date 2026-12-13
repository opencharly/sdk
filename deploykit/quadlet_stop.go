package deploykit

import (
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/opencharly/spec/spec"
)

const (
	// engineStopSeconds is the engine's own stop timeout for a container that declares none.
	engineStopSeconds = 10
	// stopTeardownSeconds is what the unit allows past the container's stop timeout, for the engine
	// to remove the container and release its network and ports.
	stopTeardownSeconds = 30
)

// StopTimeoutSeconds is how long stopping a box's container waits for its services: the sum of
// their stop_timeout values, because an init system stops them in turn. A value is a duration
// ("20s", "2m") or a bare number of seconds. Zero means no service declares one.
func StopTimeoutSeconds(services []spec.CapabilityService) (int, error) {
	total := 0
	for i := range services {
		v := services[i].StopTimeout
		if v == "" {
			continue
		}
		seconds, err := strconv.Atoi(v)
		if err != nil {
			d, derr := time.ParseDuration(v)
			if derr != nil {
				return 0, fmt.Errorf("service %q: stop_timeout %q is neither a number of seconds nor a duration", services[i].Name, v)
			}
			seconds = int(math.Ceil(d.Seconds()))
		}
		total += seconds
	}
	return total, nil
}
