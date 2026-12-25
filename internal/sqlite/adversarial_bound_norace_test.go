//go:build !race

package sqlite

import "time"

const adversarialSearchMaxLatency = 2 * time.Second
