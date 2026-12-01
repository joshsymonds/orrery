package reviewers

import (
	"slices"
	"testing"
)

// TestReviewersHaveNoRepository_SectionRendersBothSidesVerbatim: the candidate runs and then the base runs are rendered
// in the order given, each stream's lines verbatim, so a test-budget line passes through unchanged with no mark added.
func TestReviewersHaveNoRepository_SectionRendersBothSidesVerbatim(t *testing.T) {
	t.Parallel()
	candidate := []GateRun{
		{
			Label:  "test",
			Stdout: "test-budget: cost internal/store 195.0\ntest-budget: internal/store 195 cpu-s > 124 (+57%)\n",
			Stderr: "warning: slow\n",
		},
		{Label: "lint", Stdout: "lint ok\n", Stderr: "line one\nline two\n"},
	}
	base := []GateRun{
		{Label: "test", Stdout: "test-budget: cost internal/store 190.0\n", Stderr: "warning: slow\n"},
	}
	got := GateOutputSection(candidate, base)
	want := []string{
		"Gate output: the kept tails of each stream of the gates the change passed, " +
			"and of the same gates run at the epic's base, verbatim.",
		"candidate run: test",
		"stdout:",
		"test-budget: cost internal/store 195.0",
		"test-budget: internal/store 195 cpu-s > 124 (+57%)",
		"stderr:",
		"warning: slow",
		"candidate run: lint",
		"stdout:",
		"lint ok",
		"stderr:",
		"line one",
		"line two",
		"base run: test",
		"stdout:",
		"test-budget: cost internal/store 190.0",
		"stderr:",
		"warning: slow",
	}
	if !slices.Equal(got, want) {
		t.Errorf("GateOutputSection = %q, want %q", got, want)
	}
}

// TestReviewersHaveNoRepository_SectionEmptyCandidate: with no candidate run the section says the change has no kept
// gate run in place of the candidate runs, and still gives the base run.
func TestReviewersHaveNoRepository_SectionEmptyCandidate(t *testing.T) {
	t.Parallel()
	base := []GateRun{{Label: "test", Stdout: "ok\n", Stderr: "warn\n"}}
	got := GateOutputSection(nil, base)
	want := []string{
		"Gate output: the kept tails of each stream of the gates the change passed, " +
			"and of the same gates run at the epic's base, verbatim.",
		"candidate: the change has no kept gate run.",
		"base run: test",
		"stdout:",
		"ok",
		"stderr:",
		"warn",
	}
	if !slices.Equal(got, want) {
		t.Errorf("GateOutputSection = %q, want %q", got, want)
	}
}

// TestReviewersHaveNoRepository_SectionEmptyBase: with no base run the section says the epic's base run did not run or
// has not ended in place of the base runs, and still gives the candidate run.
func TestReviewersHaveNoRepository_SectionEmptyBase(t *testing.T) {
	t.Parallel()
	candidate := []GateRun{{Label: "test", Stdout: "ok\n", Stderr: "warn\n"}}
	got := GateOutputSection(candidate, nil)
	want := []string{
		"Gate output: the kept tails of each stream of the gates the change passed, " +
			"and of the same gates run at the epic's base, verbatim.",
		"candidate run: test",
		"stdout:",
		"ok",
		"stderr:",
		"warn",
		"base: the epic's base run did not run or has not ended.",
	}
	if !slices.Equal(got, want) {
		t.Errorf("GateOutputSection = %q, want %q", got, want)
	}
}

// TestReviewersHaveNoRepository_SectionEmptyStreamMarker: a stream that holds nothing is shown with the empty marker
// and no lines, on either side, so the reader sees the stream was empty and not left out.
func TestReviewersHaveNoRepository_SectionEmptyStreamMarker(t *testing.T) {
	t.Parallel()
	candidate := []GateRun{{Label: "lint", Stdout: "", Stderr: "boom\n"}}
	base := []GateRun{{Label: "lint", Stdout: "ok\n", Stderr: ""}}
	got := GateOutputSection(candidate, base)
	want := []string{
		"Gate output: the kept tails of each stream of the gates the change passed, " +
			"and of the same gates run at the epic's base, verbatim.",
		"candidate run: lint",
		"stdout: (empty)",
		"stderr:",
		"boom",
		"base run: lint",
		"stdout:",
		"ok",
		"stderr: (empty)",
	}
	if !slices.Equal(got, want) {
		t.Errorf("GateOutputSection = %q, want %q", got, want)
	}
}
