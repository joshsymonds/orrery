package main

import (
	"context"
	"fmt"
	"strings"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// Keep the accepted identity and all expected witnesses together with the
// original evidence. Matching identifies observations only, never truth.
func (b *batch) claim(ctx context.Context, claim Claim) {
	current := b.start("accepted-claim", "accepted-claim")
	current.record("claim", claim)
	if len(claim.Argv) == 0 || current.run(ctx, claim.Argv...) {
		current.Outputs = append(current.Outputs, claim.Evidence...)
		current.Reason = "claim witnesses recorded for review"
		if claim.Structured != nil && claim.Phase != "red" && !claim.Structured.SolutionReport(current.stdout) {
			current.stop(missing, "required tests or literal not established by this command")
		}
		for _, witness := range claim.Witnesses {
			state := claimWitness(claim, witness, current.stdout)
			if state != observed {
				if current.State == observed {
					current.stop(state, "required witnesses")
				}
				current.Reason += " " + witness + " " + state.String()
			}
		}
	}
	agreement := claim.Agreement
	current.Reason = fmt.Sprintf(
		"%s v%d plan %d %s %s: %s",
		agreement.Contract,
		agreement.Version,
		agreement.Plan,
		claim.Requirement,
		claim.Phase,
		current.Reason,
	)
	b.add(current)
}

func claimWitness(claim Claim, witness, stdout string) v1.ProofRecord_Outcome {
	if len(claim.Argv) > 0 {
		return commandWitness(stdout, witness, true)
	}
	state := missing
	for _, out := range claim.Evidence {
		if out.Name != witness {
			continue
		}
		if out.Integrity == v1.ProofRecord_OUTCOME_UNSPECIFIED {
			return unavailableState
		}
		if out.Integrity != observed {
			return out.Integrity
		}
		state = observed
	}
	return state
}

func commandWitness(stdout, witness string, literal bool) v1.ProofRecord_Outcome {
	state := missing
	for line := range strings.SplitSeq(stdout, "\n") {
		line = strings.TrimSpace(line)
		fields := strings.Fields(line)
		if len(fields) >= 3 && fields[0] == "---" && fields[2] == witness {
			switch fields[1] {
			case "SKIP:":
				return skipped
			case "FAIL:":
				return failed
			case "PASS:":
				state = observed
			}
		}
		if literal && line == witness {
			state = observed
		}
	}
	return state
}
