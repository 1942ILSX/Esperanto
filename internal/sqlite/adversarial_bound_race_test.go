//go:build race

package sqlite

import "time"

// adversarialSearchMaxLatency is widened under -race because instrumentation
// and CPU contention can slow worst-case synthetic searches by several multiples.
const adversarialSearchMaxLatency = 10 * time.Second
