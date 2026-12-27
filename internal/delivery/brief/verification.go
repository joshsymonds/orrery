package brief

import (
	"cmp"
	"fmt"
	"strings"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// VerificationPage keeps each inspection as small as a list in the brief.
const VerificationPage = maxListed

// Extract bounds a piece of evidence like a brief entry and marks any cut.
func Extract(text string) string { return clip(text, maxExtract) }

// VerificationRow shows recorded command facts and the comparison to the requested
// target. Output stays behind the attempt ID, even for a short command.
func VerificationRow(a *v1.CommandAttempt, o *v1.Observation, delta, inputs, paths string) string {
	m := a.Manifest
	receipt := "no receipt"
	if o != nil {
		receipt = "no observed exit"
		if o.ExitCode != nil && o.GetExitCode() >= 0 {
			receipt = fmt.Sprintf("exit=%d", o.GetExitCode())
		}
		if o.Truncated {
			receipt += " truncated"
		}
		if o.Redacted {
			receipt += " redacted"
		}
		if limit := o.Evidence.GetLimitations(); limit != "" {
			receipt += " " + Extract(quote(limit))
		}
	}
	command := m.GetArgv()
	if len(command) == 0 {
		command = o.GetArgv()
	}
	var p page
	p.line(a.Id, facts(
		a.Origin+" "+named(a.Subject), fmt.Sprintf("generation %d", a.Agreement),
		at("Blueprints ", Extract(strings.Join(a.Blueprints, ", "))),
		cmp.Or(a.Status.GetPhase(), "unknown")+" "+receipt, at("retry of ", a.Previous),
		Extract(fmt.Sprintf("%q", command)),
	))
	p.line("  Inputs", facts(delta, Extract(inputs), Extract(paths)))
	return p.out.String()
}
