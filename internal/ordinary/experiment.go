// Package ordinary selects the private delivery experiment. Only a specially
// built controller in an explicitly selected disposable world can opt in.
// The entire world, including every restart, uses one delivery implementation.
package ordinary

import "os"

// Enabled is fixed at process startup. A project cannot turn it on.
func Enabled() bool { return selected }

var selected = experiment && os.Getenv("ORRERY_PRIVATE_DELIVERY") == "ordinary-v1"
