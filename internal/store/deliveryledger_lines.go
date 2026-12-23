package store

import (
	"fmt"
	"strings"
)

// ledgerClaimBytes shortens a claim on its index line. The exact claim is in change_get part requirement.
const ledgerClaimBytes = 160

// LedgerLines renders the ledger for the owner and Director. Each receipt appears once: under the Requirement
// it was accepted for, or else under the first one its task serves. Lines leaves them out, so a planner prompt
// carries counts only.
func (p *DeliveryProgress) LedgerLines() []string {
	if len(p.Ledger.Requirements) == 0 {
		return nil
	}
	delivered := "plan_get part requirement"
	if p.Contract != "" {
		delivered = fmt.Sprintf("plan_get contract %s part requirement", p.Contract)
	}
	lines := []string{
		"Before and candidate by Requirement, from task receipts. Assembled candidate: " + orNone(p.Ledger.Candidate) +
			". Each receipt names the revision it measured.",
		"None of these show delivery. Delivered evidence, Change-level runs and verdicts: " + delivered + ".",
	}
	shown := map[int64]string{}
	for _, r := range p.Ledger.Requirements {
		lines = append(lines, r.ID+" "+firstLine(r.Claim, ledgerClaimBytes))
		if len(r.Tasks) == 0 {
			lines = append(lines, "  no task covers it, before and candidate unknown")
		}
		for _, link := range r.Tasks {
			task := p.Ledger.Tasks[link.Task]
			first, ok := shown[link.Task]
			if !ok {
				shown[link.Task] = r.ID
			}
			if ok && task.Subjects == nil {
				lines = append(lines, fmt.Sprintf("  T%d%s as under %s", link.Task, link.role(), first))
				continue
			}
			lines = append(lines, task.lines(link, r.ID, first)...)
		}
	}
	return lines
}

func (link LedgerLink) role() string {
	if link.Contributes {
		return " (contributes)"
	}
	return ""
}

// lines renders the proofs of requirement. Where subjects are known it leaves out another Requirement's proof and names
// support, whose receipts are already under first when that is set.
func (task LedgerTask) lines(link LedgerLink, requirement, first string) []string {
	label := fmt.Sprintf("  T%d %s%s", link.Task, task.Status, link.role())
	if task.Note != "" {
		return []string{label + ": " + task.Note}
	}
	lines := make([]string, 0, len(task.Proofs))
	for pos, proof := range task.Proofs {
		line := label
		if len(task.Proofs) > 1 {
			line += fmt.Sprintf(" proof %d", pos+1)
		}
		if pos < len(task.Subjects) && task.Subjects[pos] != requirement {
			if task.Subjects[pos] != "" {
				continue
			}
			if first != "" {
				lines = append(lines, fmt.Sprintf("  T%d proof %d (%s) as under %s",
					link.Task, pos+1, supportsAssignment, first))
				continue
			}
			line += " (" + supportsAssignment + ")"
		}
		if proof.AfterRelease {
			lines = append(lines, line+": due after release, unknown here")
			continue
		}
		lines = append(lines, line+": before "+proof.Before.text()+" | candidate "+proof.Candidate.text())
	}
	return lines
}

func (receipt *LedgerReceipt) text() string {
	if receipt == nil {
		return "missing"
	}
	var fields []string
	if receipt.Stale {
		fields = append(fields, "stale")
	}
	if receipt.Unknown != "" {
		fields = append(fields, "unknown ("+firstLine(receipt.Unknown, ledgerClaimBytes)+")")
	} else {
		fields = append(fields, exitText(receipt.Exit, receipt.TimedOut))
		if receipt.Verdict != "" {
			fields = append(fields, "judged "+receipt.Verdict)
		}
	}
	kind := "receipt"
	if receipt.Run {
		kind = "run"
	}
	return strings.Join(append(fields, fmt.Sprintf("%s %s at %s", kind, receipt.ID, orNone(receipt.Revision))), ", ")
}

// exitText says how a check ended, in the ledger and in the reviewer's evidence.
func exitText(exit int, timedOut bool) string {
	text := fmt.Sprintf("exit %d", exit)
	if timedOut {
		text += ", timed out"
	}
	return text
}
