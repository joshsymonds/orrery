package stage

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// ledgerServedRow returns the contract row of contract named row, as a discovery finding's affects lists it.
func ledgerServedRow(contract, row string) map[string]string {
	return map[string]string{"contract": contract, "row": row}
}

// ledgerServedFinding returns the discovery finding id, which concerns contract. Its affects list holds the rows given,
// and is absent when none is given, as a finding of an older return has none.
func ledgerServedFinding(id, contract string, affects ...map[string]string) map[string]any {
	finding := map[string]any{
		"id": id, "contract": contract, "impact": "impact of " + id, "evidence": "evidence of " + id,
		"change": "change " + id,
	}
	if len(affects) > 0 {
		finding["affects"] = affects
	}
	return finding
}

// ledgerServedReturn returns a counted discovery return with the findings given.
func ledgerServedReturn(t *testing.T, findings ...map[string]any) string {
	t.Helper()
	return ledgerReturn(t, map[string]any{
		"status": "done", "pass": "discovery", "verdict": "REVISE",
		"strongest_case": "the draft holds", "strongest_alternative": "a queue",
		"findings": findings, "evidence_and_coverage": "read the repository",
	})
}

// TestLedgerItemServedAffectedRowsNameOnlyTheirContracts checks that an open finding with typed affected rows blocks
// the accept of the contracts its rows are on, and no other. S1 names no contract by its string and its row is on
// contract A, so it blocks A and not B. S2 names contract B by its string, but its row is on contract A, so it blocks
// A and not B as well.
func TestLedgerItemServedAffectedRowsNameOnlyTheirContracts(t *testing.T) {
	t.Parallel()
	fx, _ := newStageAcceptFixture(t)
	seedLedgerStep(t, fx, ledgerDiscovery, store.StepDiscovery, ledgerServedReturn(t,
		ledgerServedFinding("S1", "", ledgerServedRow(acceptContract, "R1")),
		ledgerServedFinding("S2", acceptOther, ledgerServedRow(acceptContract, "R2")),
	))

	requireAccepted(t, fx, acceptOther)
	requireAcceptRefusal(t, fx, acceptContract,
		"item S1 is open and names contract "+acceptContract+"; design_dispose stores its disposition")
	disposeAcceptItem(t, fx, "S1", store.DispositionAdopted, "")
	requireAcceptRefusal(t, fx, acceptContract,
		"item S2 is open and names contract "+acceptContract+"; design_dispose stores its disposition")
	disposeAcceptItem(t, fx, "S2", store.DispositionAdopted, "")
	requireAccepted(t, fx, acceptContract)
	requireAccepted(t, fx, acceptOther)
}

// TestLedgerItemServedOlderReturnMatchedByContract checks that a finding of an older return, which holds no affected
// rows, is matched by its contract string, as an item always was. The finding S1 names contract B by its string and
// blocks B alone. The finding S2 names no contract by its string but has its row on contract A, so it blocks A, and
// once S1 is settled it does not block B.
func TestLedgerItemServedOlderReturnMatchedByContract(t *testing.T) {
	t.Parallel()
	fx, _ := newStageAcceptFixture(t)
	seedLedgerStep(t, fx, ledgerDiscovery, store.StepDiscovery, ledgerServedReturn(t,
		ledgerServedFinding("S1", acceptOther),
		ledgerServedFinding("S2", "", ledgerServedRow(acceptContract, "R1")),
	))

	requireAcceptRefusal(t, fx, acceptOther,
		"item S1 is open and names contract "+acceptOther+"; design_dispose stores its disposition")
	requireAcceptRefusal(t, fx, acceptContract,
		"item S2 is open and names contract "+acceptContract+"; design_dispose stores its disposition")
	disposeAcceptItem(t, fx, "S1", store.DispositionAdopted, "")
	requireAccepted(t, fx, acceptOther)
	disposeAcceptItem(t, fx, "S2", store.DispositionAdopted, "")
	requireAccepted(t, fx, acceptContract)
}
