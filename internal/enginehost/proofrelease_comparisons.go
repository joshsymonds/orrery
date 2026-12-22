package enginehost

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// comparisonsField names the pairs in the brief and the reviewer's entry for each.
const comparisonsField = "comparisons"

// ReleaseComparison is one before and after pair the integrated review challenges. Before is the validated capture of
// the isolated test overlay, or of the base directly, and After the capture of the candidate. The brief encodes only
// a compact reference to it. Its captures' outputs reach the reviewer through BeforeAfter.
type ReleaseComparison struct {
	Task          string                  `json:"-"`
	Slot          int                     `json:"-"`
	Basis         proof.Basis             `json:"-"`
	Claim         *proof.ClaimExpectation `json:"-"`
	Before, After store.NodeCheck         `json:"-"`
}

// comparisonRef is the encoded form of a ReleaseComparison. Before and After are check IDs.
type comparisonRef struct {
	Task       string      `json:"task"`
	Slot       int         `json:"slot"`
	Basis      proof.Basis `json:"basis"`
	Assertion  string      `json:"assertion"`
	Conclusion string      `json:"conclusion"`
	Tests      []string    `json:"tests,omitempty"`
	Literal    string      `json:"literal,omitempty"`
	Before     string      `json:"before"`
	After      string      `json:"after"`
}

// MarshalJSON encodes the compact reference, never a capture or the claim's receiver.
func (c ReleaseComparison) MarshalJSON() ([]byte, error) {
	ref := comparisonRef{Task: c.Task, Slot: c.Slot, Basis: c.Basis, Before: c.Before.ID, After: c.After.ID}
	if c.Claim != nil {
		ref.Assertion, ref.Tests, ref.Literal = c.Claim.Assertion, c.Claim.Tests, c.Claim.Literal
		ref.Conclusion = c.Claim.Conclusion
	}
	data, err := json.Marshal(ref)
	if err != nil {
		return nil, fmt.Errorf("release comparison: %w", err)
	}
	return data, nil
}

// releaseComparisonInstruction is given only to a review whose brief has comparisons.
const releaseComparisonInstruction = "The comparisons field pairs two captures of one agreed assertion. Before is the " +
	"check that ran its tests on the base, directly or as an isolated overlay. After is the check that ran them on " +
	"the candidate. Read their outputs in beforeAfter by check ID. Return exactly one comparisons entry per pair, " +
	"with its 1-based index in the order given. Challenge each pair. Are the assertion and its tests relevant to the " +
	"agreement? Does the before capture isolate the behavior in question, with only tests added to the base? " +
	"Did the build, setup or unrelated code interfere? Does the result still apply to the integrated candidate? " +
	"Was any test weakened, skipped or narrowed to pass? Judge what each capture should show from the pair's basis. " +
	"Copy into before and after one exact line you observed in each capture. Set holds to true only when the pair " +
	"withstands every challenge. Otherwise set it to false. A candid negative is a complete answer and may leave a " +
	"quote empty. Give the concrete finding in reason either way, and every open question in uncertainties. The host " +
	"checks the quotes of a pair that holds against its captures. A pair that does not hold, is uncertain or is " +
	"misquoted blocks every claim of this release, so judge each claim on its own evidence."

// validateComparisons requires each pair to name its task and claim and to have two distinct finished captures.
func (brief ReleaseBrief) validateComparisons() error {
	for i, c := range brief.Comparisons {
		if blank(c.Task) || c.Claim == nil || c.Before.ID == c.After.ID || !captured(c.Before) || !captured(c.After) {
			return fmt.Errorf("release comparison %d lacks a task, a claim or two finished captures: %w", i+1,
				proof.ErrInvalid)
		}
	}
	return nil
}

func captured(check store.NodeCheck) bool {
	return !blank(check.ID) && check.State == store.NodeEnded && !check.TimedOut && check.NotRun == "" &&
		check.Stopped == ""
}

func comparisonRowsSchema() map[string]any {
	const itemsKey = "items"
	text := map[string]string{nodeType: schemaString}
	return map[string]any{nodeType: schemaArray, itemsKey: schemaObjectFields(map[string]any{
		indexField:      map[string]string{nodeType: schemaInteger},
		"before":        text,
		"after":         text,
		"holds":         map[string]string{nodeType: schemaBoolean},
		reasonKey:       text,
		"uncertainties": map[string]any{nodeType: schemaArray, itemsKey: text},
	})}
}

type releaseComparisonAnswer struct {
	Index         int      `json:"index"`
	Before        string   `json:"before"`
	After         string   `json:"after"`
	Holds         bool     `json:"holds"`
	Reason        string   `json:"reason"`
	Uncertainties []string `json:"uncertainties"`
}

// comparisonDefects names every structural gap in the review's answers for n pairs: a pair with no entry, an entry
// for no pair or a repeated one, and an entry without a reason or its list of uncertainties.
func (a releaseAnswer) comparisonDefects(n int) []string {
	var defects []string
	seen := make([]bool, n)
	for _, got := range a.Comparisons {
		switch {
		case got.Index < 1 || got.Index > n:
			defects = append(defects, fmt.Sprintf("comparison %d is unknown", got.Index))
			continue
		case seen[got.Index-1]:
			defects = append(defects, fmt.Sprintf("comparison %d is repeated", got.Index))
		case blank(got.Reason) || got.Uncertainties == nil || slices.ContainsFunc(got.Uncertainties, blank):
			defects = append(defects, fmt.Sprintf("comparison %d is unexplained or lacks its uncertainties", got.Index))
		}
		seen[got.Index-1] = true
	}
	for i, answered := range seen {
		if !answered {
			defects = append(defects, fmt.Sprintf("comparison %d is unanswered", i+1))
		}
	}
	return defects
}

// Record each answer once, retaining every gap for correction. The stored
// review can have incomplete indices, even when a new review would refuse them.
func (a releaseAnswer) comparisonResults(pairs []ReleaseComparison) (string, []ReleaseFinding) {
	var summary strings.Builder
	var findings []ReleaseFinding
	for _, got := range a.Comparisons {
		if got.Index < 1 || got.Index > len(pairs) {
			continue
		}
		pair := pairs[got.Index-1]
		label := pair.label(got.Index)
		text := got.unresolved(pair)
		if text == "" {
			text = fmt.Sprintf("holds from %q to %q: %s", got.Before, got.After, got.Reason)
		} else {
			findings = append(findings, ReleaseFinding{Challenge: label, Finding: text})
		}
		fmt.Fprintf(&summary, " %s %s.", label, text)
	}
	return summary.String(), findings
}

func (c ReleaseComparison) label(index int) string {
	return fmt.Sprintf("Comparison %d, task %s slot %d (%s, before %s, after %s)", index, c.Task, c.Slot, c.Basis,
		c.Before.ID, c.After.ID)
}

// unresolved gives what keeps the pair from holding, or "" when the reviewer found that it holds without doubt and
// its captures bear the answer out. Only a pair said to hold is checked, so a candid negative needs no quote.
func (got releaseComparisonAnswer) unresolved(pair ReleaseComparison) string {
	var open []string
	if !got.Holds {
		open = append(open, "does not hold: "+got.Reason)
	} else if err := pair.check(got); err != nil {
		open = append(open, fmt.Sprintf("its captures do not support the review: %v. The review quoted %q before and "+
			"%q after: %s", err, got.Before, got.After, got.Reason))
	}
	return strings.Join(slices.Concat(open, got.Uncertainties), "; ")
}

func (c ReleaseComparison) check(got releaseComparisonAnswer) error {
	for _, capture := range []store.NodeCheck{c.Before, c.After} {
		if !captured(capture) {
			return fmt.Errorf("capture %s is unavailable: %w", capture.ID, proof.ErrUnavailable)
		}
	}
	if err := c.Claim.CheckComparison(c.Basis, captureOutput(c.Before), captureOutput(c.After), c.Before.Exit,
		c.After.Exit, got.Before, got.After); err != nil {
		return fmt.Errorf("check comparison: %w", err)
	}
	return nil
}

func captureOutput(check store.NodeCheck) string { return check.Stdout + "\n" + check.Stderr }

// storedComparisons restores the pairs a review was asked about from the references in its prompt, with the captures
// found in checks. A capture that is not there keeps only its ID and supports nothing.
func storedComparisons(prompt string, checks []store.NodeCheck) ([]ReleaseComparison, error) {
	_, release, found := strings.Cut(prompt, "\nRelease ")
	if !found {
		return nil, nil
	}
	release, _, _ = strings.Cut(release, "\n")
	var brief struct {
		Comparisons []comparisonRef `json:"comparisons"`
	}
	if err := json.Unmarshal([]byte(release), &brief); err != nil {
		return nil, fmt.Errorf("stored release brief: %w", err)
	}
	capture := func(id string) store.NodeCheck {
		if i := slices.IndexFunc(checks, func(c store.NodeCheck) bool { return c.ID == id }); i >= 0 {
			return checks[i]
		}
		return store.NodeCheck{ID: id}
	}
	pairs := make([]ReleaseComparison, len(brief.Comparisons))
	for i, ref := range brief.Comparisons {
		pairs[i] = ReleaseComparison{
			Task:   ref.Task,
			Slot:   ref.Slot,
			Basis:  ref.Basis,
			Before: capture(ref.Before),
			After:  capture(ref.After),
			Claim: &proof.ClaimExpectation{
				Assertion:  ref.Assertion,
				Conclusion: ref.Conclusion,
				Tests:      ref.Tests,
				Literal:    ref.Literal,
			},
		}
	}
	return pairs, nil
}

// priorComparisons gives the comparison findings and structural gaps a stored review left open.
func (a releaseAnswer) priorComparisons(step store.StepRow, checks []store.NodeCheck) []ReleaseFinding {
	pairs, err := storedComparisons(step.Prompt, checks)
	if err != nil {
		return []ReleaseFinding{{Finding: "The stored comparisons cannot be read: " + err.Error()}}
	}
	_, findings := a.comparisonResults(pairs)
	for _, defect := range a.comparisonDefects(len(pairs)) {
		findings = append(findings, ReleaseFinding{Finding: "The review is incomplete: " + defect})
	}
	return findings
}
