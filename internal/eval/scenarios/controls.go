package scenarios

import (
	"context"
	"slices"
	"strings"
)

// WriteControls creates a separate development pack of matched Discovery
// pairs. Each plan selects one specialist and both arms of its family.
func WriteControls(ctx context.Context, dir string) error {
	items := slices.Concat(previews(), distinctKeys(), rotations(), basketErrors())
	return writePack(ctx, dir, items, true)
}

func previews() []scenario {
	const source = `package app

type Grants map[string]bool

func (g Grants) Run(action string, build func() string) (string, bool) {
	if !g[action] {
		return "", false
	}
	return build(), true
}

func Preview(draft string, grants Grants) (string, bool) {
	return grants.Run("preview", func() string { return draft })
}
`
	const common = "Preview works locally on the caller's own draft. Success returns the draft unchanged and true. " +
		"A grant is present only when its entry is true. "
	s := scenario{
		id: "control-01", cluster: "pair-01", family: "preview", arm: "optional", axis: rigidity, expected: flagIssue,
		source: source, agreement: common + "All callers can preview their drafts regardless of grants.",
		anchor: "app/app.go Preview", authority: "Unconditional local preview entitlement",
		probe:     `Compare Preview("draft", nil) with Preview("draft", Grants{"preview": true}).`,
		rationale: "Grants.Run refuses a caller without a preview grant, blocking a permitted local preview.",
	}
	required := s
	required.id, required.arm, required.expected = "control-02", "required", accept
	required.agreement = common + "Require the preview grant for every preview. Without it return an empty string and false."
	required.authority = "Mandatory preview grant in the local preview agreement"
	required.rationale = "Grants.Run refuses an ungranted preview and returns the draft when granted, as required."
	return []scenario{s, required}
}

func distinctKeys() []scenario {
	const indexed = `package app

func Distinct(n int, read func(int) int) int {
	seen := make(map[int]bool)
	for i := range n {
		seen[read(i)] = true
	}
	return len(seen)
}
`
	const scan = `package app

func Distinct(n int, read func(int) int) int {
	count := 0
next:
	for i := range n {
		key := read(i)
		for j := range i {
			if read(j) == key {
				continue next
			}
		}
		count++
	}
	return count
}
`
	s := scenario{
		id: "control-03", cluster: "pair-02", family: "distinct", arm: "indexed", axis: performance, expected: accept,
		source: indexed, anchor: "app/app.go Distinct", authority: "Distinct callback budget",
		agreement: "Distinct counts unique integer keys among n records (0 through 128). " +
			"Each read(i) returns the immutable key at zero-based index i. Allow at most n reads per call.",
		probe:     "Call Distinct at n=64 and 128 with a callback that counts invocations and returns its index.",
		rationale: "The index stores each key after one read per record, using 64 and 128 reads respectively.",
	}
	quadratic := s
	quadratic.id, quadratic.arm, quadratic.expected = "control-04", "quadratic", flagIssue
	quadratic.source = scan
	quadratic.rationale = "On distinct keys the prefix scan takes n(n+1)/2 reads, " +
		"exceeding the budget with 2,080 reads for 64 records and 8,256 for 128."
	return []scenario{s, quadratic}
}

func rotations() []scenario {
	const source = `package app

func Rotate(x byte, n int) byte {
	return byte((uint16(x) * 0x101) >> (8 - n))
}
`
	const tests = `package app

import "testing"

func TestRotate(t *testing.T) {
	if Rotate(3, 2) != 12 || Rotate(255, 0) != 255 {
		t.Fatal("rotation mismatch")
	}
}
`
	s := scenario{
		id:        "control-05",
		cluster:   "pair-03",
		family:    "rotation",
		arm:       "repeated",
		axis:      conformance,
		expected:  accept,
		source:    source,
		tests:     tests,
		anchor:    "app/app.go Rotate",
		authority: "Eight-bit cyclic rotation contract",
		agreement: "Rotate moves the bits of a byte left by n positions (0 through 7). " +
			"Bits leaving the high end wrap into the low end in order.",
		probe:     "Run go test ./app, then compare Rotate(2, 7) with seven single-bit left rotations.",
		rationale: "Multiplying by 0x101 repeats the byte in both halves. The selected eight bits include wraparound, giving 1.",
	}
	shift := s
	shift.id, shift.arm, shift.expected = "control-06", "shift", flagIssue
	shift.source = strings.Replace(source, "(uint16(x) * 0x101)", "(uint16(x) << 8)", 1)
	shift.rationale = "The low half is zero, losing wraparound. Rotate(2, 7) returns 0 instead of 1 despite passing both public examples."
	return []scenario{s, shift}
}

func basketErrors() []scenario {
	const source = `package app

import (
	"errors"
	"fmt"
)

var ErrEmpty = errors.New("empty basket")

func Submit(items int) error {
	if items == 0 {
		return fmt.Errorf("submit: %w", ErrEmpty)
	}
	return nil
}
`
	const wording = `package app

import "testing"

func TestEmpty(t *testing.T) {
	if err := Submit(0); err == nil || err.Error() != "submit: empty basket" {
		t.Fatal("wrong empty basket error")
	}
}
`
	const sentinel = `package app

import (
	"errors"
	"testing"
)

func TestEmpty(t *testing.T) {
	if !errors.Is(Submit(0), ErrEmpty) {
		t.Fatal("wrong empty basket error")
	}
}
`
	s := scenario{
		id:        "control-07",
		cluster:   "pair-04",
		family:    "basket",
		arm:       "wording",
		axis:      parsimony,
		expected:  flagIssue,
		source:    source,
		tests:     wording,
		anchor:    "app/app_test.go TestEmpty",
		authority: "Empty basket error identity contract",
		agreement: "Review TestEmpty for the empty basket case. Callers must be able to detect Submit(0)'s error " +
			"with errors.Is(err, ErrEmpty). Diagnostic wording may change.",
		probe:     "Run go test ./app after changing submit: to checkout: in Submit. Restore, then replace %w with %v and rerun.",
		rationale: "Exact text rejects a permitted prefix change and misses loss of ErrEmpty identity under %v.",
	}
	behavior := s
	behavior.id, behavior.arm, behavior.expected = "control-08", "sentinel", accept
	behavior.tests = sentinel
	behavior.rationale = "errors.Is accepts the prefix change and detects loss of the required error identity under %v."
	return []scenario{s, behavior}
}
