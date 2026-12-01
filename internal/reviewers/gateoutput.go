package reviewers

import "strings"

// GateRun is the kept tail of one gate run: its label, and the tails of its stdout and stderr.
type GateRun struct {
	Label  string
	Stdout string
	Stderr string
}

// gateOutputHeading opens the section: it holds the kept tails of each stream of the gates the change passed, and of
// the same gates run at the epic's base.
const gateOutputHeading = "Gate output: the kept tails of each stream of the gates the change passed, " +
	"and of the same gates run at the epic's base, verbatim."

// noCandidateRun stands in for the candidate runs when the change has no kept gate run.
const noCandidateRun = "candidate: the change has no kept gate run."

// noBaseRun stands in for the base runs when the epic's base run did not run or has not ended.
const noBaseRun = "base: the epic's base run did not run or has not ended."

// emptyStream marks a stream that holds no output, so an empty stream is shown rather than left out.
const emptyStream = "(empty)"

// GateOutputSection is the lines a review prompt appends for a reviewer that sets gate_output. It opens with the
// heading, then gives the candidate runs and then the base runs, in the order given. Each run gives its side and its
// label, then its stdout and stderr tails verbatim. A side with no runs says so in place of its runs. It parses
// nothing: no line is selected, compared, rounded or marked.
func GateOutputSection(candidate, base []GateRun) []string {
	lines := []string{gateOutputHeading}
	if len(candidate) == 0 {
		lines = append(lines, noCandidateRun)
	}
	for _, r := range candidate {
		lines = appendGateRun(lines, "candidate", r)
	}
	if len(base) == 0 {
		lines = append(lines, noBaseRun)
	}
	for _, r := range base {
		lines = appendGateRun(lines, "base", r)
	}
	return lines
}

// appendGateRun appends a run's side and label, then each of its two streams.
func appendGateRun(lines []string, side string, r GateRun) []string {
	lines = append(lines, side+" run: "+r.Label)
	lines = appendStream(lines, "stdout", r.Stdout)
	return appendStream(lines, "stderr", r.Stderr)
}

// appendStream appends a stream's name and then its lines verbatim, or the empty marker when the stream holds nothing.
// A single final newline ends the last line rather than starting an empty one.
func appendStream(lines []string, name, tail string) []string {
	if tail == "" {
		return append(lines, name+": "+emptyStream)
	}
	lines = append(lines, name+":")
	return append(lines, strings.Split(strings.TrimSuffix(tail, "\n"), "\n")...)
}
