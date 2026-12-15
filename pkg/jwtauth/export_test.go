package jwtauth

import "time"

// WithClockForTest sets the clock of the key cache state (fixture F2). Waits,
// the fetch timeout, and token expiry keep the real clock.
func WithClockForTest(now func() time.Time) Option {
	return func(o *options) { o.now = now }
}

// WithTimingsForTest sets the fetch timeout, the longest wait, and the
// cooldown (fixture F3).
func WithTimingsForTest(fetchTimeout, maxWait, cooldown time.Duration) Option {
	return func(o *options) {
		o.tm.fetchTimeout = fetchTimeout
		o.tm.maxWait = maxWait
		o.tm.cooldown = cooldown
	}
}
