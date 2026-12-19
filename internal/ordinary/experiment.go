// Package ordinary temporarily joins callers while their delivery selectors are removed.
package ordinary

// Enabled is unconditional during integration. Remove this function with its last caller.
func Enabled() bool { return true }
