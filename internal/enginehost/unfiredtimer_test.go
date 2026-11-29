package enginehost

import "time"

// unfiredTimer is the NewTimer of the tests that never fire a retry: each timer it arms never sends.
func unfiredTimer(time.Duration) (<-chan time.Time, func() bool) {
	return make(chan time.Time), func() bool { return true }
}
