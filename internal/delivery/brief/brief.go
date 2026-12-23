// Package brief states what each delivery role is given to start and what it may return.
package brief

import v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"

// Prompt is absent.
func Prompt(_ *v1.Design, _ *v1.Invocation) string { return "" }

// Schema is absent.
func Schema(_ string) string { return "" }

// Parse is absent.
func Parse(_, _ string) (status, summary string, err error) { return "", "", nil }

// DefaultProfile is absent.
func DefaultProfile(_ string) string { return "" }
