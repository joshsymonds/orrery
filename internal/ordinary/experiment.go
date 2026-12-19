// Package ordinary selects the private delivery experiment. Only a specially
// built controller in an explicitly selected disposable world can opt in.
// The entire world, including every restart, uses one delivery implementation.
package ordinary

import "os"

// Enabled requires both the private build and a daemon launch setting.
// The isolated supervisor supplies the same setting on every restart.
func Enabled() bool { return experiment && os.Getenv("ORRERY_PRIVATE_DELIVERY") == "ordinary-v1" }
