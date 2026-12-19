package interpret

import (
	"fmt"
	"time"
)

// Bound the diff stat in a release review prompt.
const verifyLinesMax = 400

// cappedLines returns the lines of text that are not blank, cut to verifyLinesMax with a last line that says how many
// it holds when it is longer.
func cappedLines(text string) []string {
	lines := nonEmptyLines(text)
	if len(lines) <= verifyLinesMax {
		return lines
	}
	return append(lines[:verifyLinesMax:verifyLinesMax], fmt.Sprintf(
		"These are the first %d of %d lines; read the rest with git.", verifyLinesMax, len(lines)))
}

// doneGateLines returns each Done gate of gates, in order, as a verification reads it. A command gate is `- <name>:
// command <argv>` with its argv as a JSON array, then its limit, the pools it needs, `always: runs on every
// verification, whatever the choice says` when it is declared always, and its note when it has one. A gate that does
// not resolve is `- <name>: does not resolve: <why>`, with the line that says it runs whatever the choice says.
func doneGateLines(gates []resolvedGate) []string {
	lines := make([]string, 0, 4*len(gates))
	for _, gate := range gates {
		if gate.unresolved != "" {
			lines = append(lines, fmt.Sprintf("- %s: does not resolve: %s", gate.name, gate.unresolved),
				"  it runs whatever the choice says, and fails as a gate that does not resolve does")
			continue
		}
		needs := make([]string, 0, len(gate.gate.Needs))
		for _, need := range gate.gate.Needs {
			needs = append(needs, fmt.Sprintf("%s x %d", need.Pool, need.Count))
		}
		lines = append(lines, fmt.Sprintf("- %s: command %s", gate.name, jsonList(gate.gate.Argv)),
			fmt.Sprintf("  limit: %ds", int64(gate.gate.Limit/time.Second)), "  needs: "+joinedOrNone(needs))
		if gate.gate.Always {
			lines = append(lines, "  always: runs on every verification, whatever the choice says")
		}
		if gate.gate.Note != "" {
			lines = append(lines, "  note: "+gate.gate.Note)
		}
	}
	return lines
}
