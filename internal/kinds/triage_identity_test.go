package kinds

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// identityGate is the gate the checks of the identity tests ran for.
const identityGate = "lint"

// identityOutput is the output of a failed check of the identity tests: a test run whose failing subtest is printed as
// TestSlow/case_one, and whose package line names github.com/x/y.
func identityOutput() store.NodeCheck {
	return store.NodeCheck{
		ID: workID("check"), State: store.NodeEnded, Exit: 1,
		Stdout:   "--- FAIL: TestSlow/case_one (0.01s)\n    slow_test.go:40: too slow\nFAIL\n",
		Stderr:   "FAIL\tgithub.com/x/y\t0.2s\n",
		KeyLines: []string{"--- FAIL: TestSlow/case_one (0.01s)", "FAIL\tgithub.com/x/y\t0.2s"},
	}
}

// namingRow returns the ended step row of a triage whose return is ret, the JSON it returned.
func namingRow(ret string) store.StepRow {
	return store.StepRow{ID: triageStepID("check"), End: stepDone, Result: ret}
}

// openItem returns the open ledger item with id and identity.
func openItem(id int64, identity store.FailureIdentity) store.FailureItem {
	return store.FailureItem{ID: id, State: store.FailureOpen, Identity: identity}
}

// TestFailureLedgerTriageNamesWhatFailed_NamesAnOpenItem: a triage whose return names an item among the open items gets
// that item's id and identity, and the item wins over an identity the return gives too.
func TestFailureLedgerTriageNamesWhatFailed_NamesAnOpenItem(t *testing.T) {
	t.Parallel()
	check := identityOutput()
	seven := openItem(7, store.FailureIdentity{Package: "github.com/x/y", Test: "TestSlow", Kind: "assertion"})
	nine := openItem(9, store.FailureIdentity{Sign: "lint exit 1", Kind: "lint", Description: "vet: unreachable"})
	open := []store.FailureItem{seven, nine}

	id, identity := TriageIdentity(check, namingRow(`{"item":9}`), open, identityGate)
	if id != 9 || identity != nine.Identity {
		t.Errorf("TriageIdentity() of item 9 = %d, %+v; want item 9 with its identity %+v", id, identity, nine.Identity)
	}

	given := `{"item":7,"identity":{"package":"github.com/x/y","test":"TestSlow/case_one","file":"",` +
		`"kind":"assertion","description":"slow"}}`
	id, identity = TriageIdentity(check, namingRow(given), open, identityGate)
	if id != 7 || identity != seven.Identity {
		t.Errorf("TriageIdentity() of item 7 with an identity = %d, %+v; want item 7 with its identity", id, identity)
	}
}

// TestFailureLedgerTriageNamesWhatFailed_ItemNotOpenIsNotUsed: an item the return names that is not among the open
// items names nothing, so the failure is named by the identity the return gives when that stands, and by its sign when
// not.
func TestFailureLedgerTriageNamesWhatFailed_ItemNotOpenIsNotUsed(t *testing.T) {
	t.Parallel()
	check := identityOutput()
	open := []store.FailureItem{openItem(7, store.FailureIdentity{Package: "github.com/x/y", Kind: "assertion"})}

	id, identity := TriageIdentity(check, namingRow(`{"item":3}`), open, identityGate)
	if want := SignIdentity(check, identityGate); id != 0 || identity != want {
		t.Errorf("TriageIdentity() of item 3, not open = %d, %+v; want no item and the sign %+v", id, identity, want)
	}

	valid := `{"item":3,"identity":{"package":"github.com/x/y","test":"","file":"","kind":"assertion","description":"x"}}`
	id, identity = TriageIdentity(check, namingRow(valid), open, identityGate)
	want := store.FailureIdentity{Package: "github.com/x/y", Kind: "assertion", Description: "x"}
	if id != 0 || identity != want {
		t.Errorf("TriageIdentity() of item 3, not open, with an identity = %d, %+v; want no item and %+v",
			id, identity, want)
	}
}

// TestFailureLedgerTriageNamesWhatFailed_NewIdentityCheckedAgainstOutput: a new identity a return gives stands when its
// kind is one of store.FailureKinds, its package is non-empty and the output holds it, and its test, when given, is
// held too. One that breaks any of those falls to the sign.
func TestFailureLedgerTriageNamesWhatFailed_NewIdentityCheckedAgainstOutput(t *testing.T) {
	t.Parallel()
	check := identityOutput()
	sign := SignIdentity(check, identityGate)

	stands := `{"identity":{"package":"github.com/x/y","test":"TestSlow/case_one","file":"slow_test.go",` +
		`"kind":"assertion","description":"too slow"}}`
	id, identity := TriageIdentity(check, namingRow(stands), nil, identityGate)
	want := store.FailureIdentity{
		Package: "github.com/x/y", Test: "TestSlow/case_one", File: "slow_test.go", Kind: "assertion",
		Description: "too slow",
	}
	if id != 0 || identity != want {
		t.Errorf("TriageIdentity() of a checked identity = %d, %+v; want %+v", id, identity, want)
	}

	for name, ret := range map[string]string{
		"a kind that is none of the kinds": `{"identity":{"package":"github.com/x/y","test":"","file":"",` +
			`"kind":"crash","description":"x"}}`,
		"an empty kind": `{"identity":{"package":"github.com/x/y","test":"","file":"","kind":"",` +
			`"description":"x"}}`,
		"an empty package": `{"identity":{"package":"","test":"TestSlow/case_one","file":"",` +
			`"kind":"assertion","description":"x"}}`,
	} {
		id, identity = TriageIdentity(check, namingRow(ret), nil, identityGate)
		if id != 0 || identity != sign {
			t.Errorf("TriageIdentity() of %s = %d, %+v; want the sign %+v", name, id, identity, sign)
		}
	}
}

// TestFailureLedgerTriageNamesWhatFailed_PackageNotInOutputFallsToSign: an identity whose package the check's output does
// not hold is not kept, and the failure is named by its sign, though its test is in the output.
func TestFailureLedgerTriageNamesWhatFailed_PackageNotInOutputFallsToSign(t *testing.T) {
	t.Parallel()
	check := identityOutput()
	ret := `{"identity":{"package":"github.com/other/z","test":"TestSlow/case_one","file":"",` +
		`"kind":"assertion","description":"x"}}`
	id, identity := TriageIdentity(check, namingRow(ret), nil, identityGate)
	if want := SignIdentity(check, identityGate); id != 0 || identity != want {
		t.Errorf("TriageIdentity() of a package not in the output = %d, %+v; want the sign %+v", id, identity, want)
	}
}

// TestFailureLedgerTriageNamesWhatFailed_TestNotInOutputFallsToSign: an identity whose test the check's output does not
// hold is not kept, and the failure is named by its sign, though its package is in the output.
func TestFailureLedgerTriageNamesWhatFailed_TestNotInOutputFallsToSign(t *testing.T) {
	t.Parallel()
	check := identityOutput()
	ret := `{"identity":{"package":"github.com/x/y","test":"TestGone","file":"","kind":"assertion","description":"x"}}`
	id, identity := TriageIdentity(check, namingRow(ret), nil, identityGate)
	if want := SignIdentity(check, identityGate); id != 0 || identity != want {
		t.Errorf("TriageIdentity() of a test not in the output = %d, %+v; want the sign %+v", id, identity, want)
	}
}

// TestFailureLedgerTriageNamesWhatFailed_SubtestNamedByItself: a subtest the output prints as TestSlow/case_one may be
// named by itself, case_one, and that identity stands as the triage gave it.
func TestFailureLedgerTriageNamesWhatFailed_SubtestNamedByItself(t *testing.T) {
	t.Parallel()
	check := identityOutput()
	for _, test := range []string{"case_one", "TestSlow/case_one"} {
		ret := `{"identity":{"package":"github.com/x/y","test":"` + test + `","file":"","kind":"assertion",` +
			`"description":"too slow"}}`
		id, identity := TriageIdentity(check, namingRow(ret), nil, identityGate)
		if id != 0 || identity.Test != test || identity.Package != "github.com/x/y" || identity.Kind != "assertion" {
			t.Errorf("TriageIdentity() of subtest %q = %d, %+v; want its identity kept", test, id, identity)
		}
	}
}

// TestFailureLedgerTriageNamesWhatFailed_HangByPackageWithNoTest: a timed-out check whose output shows a package and no
// test is that package with kind hang and no test.
func TestFailureLedgerTriageNamesWhatFailed_HangByPackageWithNoTest(t *testing.T) {
	t.Parallel()
	check := store.NodeCheck{
		ID: workID("check"), State: store.NodeEnded, Exit: 124, TimedOut: true,
		Stdout: "ok  \tgithub.com/x/y\t257.075s\n",
		Stderr: "tests exceeded 360s budget\n",
	}
	ret := `{"identity":{"package":"github.com/x/y","test":"","file":"","kind":"hang","description":"timed out"}}`
	id, identity := TriageIdentity(check, namingRow(ret), nil, identityGate)
	want := store.FailureIdentity{Package: "github.com/x/y", Kind: "hang", Description: "timed out"}
	if id != 0 || identity != want {
		t.Errorf("TriageIdentity() of a hang by its package = %d, %+v; want %+v", id, identity, want)
	}
}

// TestFailureLedgerTriageNamesWhatFailed_EmptySignByGateAndExit: a check with no failure line in its output is signed by
// its gate and its exit, with kind other, when its triage names nothing.
func TestFailureLedgerTriageNamesWhatFailed_EmptySignByGateAndExit(t *testing.T) {
	t.Parallel()
	check := store.NodeCheck{ID: workID("check"), State: store.NodeEnded, Exit: 1}
	want := store.FailureIdentity{Sign: "lint exit 1", Kind: store.FailureKindOther, Description: "lint exit 1"}
	if got := SignIdentity(check, identityGate); got != want {
		t.Errorf("SignIdentity() = %+v, want %+v", got, want)
	}
	id, identity := TriageIdentity(check, namingRow(`{}`), nil, identityGate)
	if id != 0 || identity != want {
		t.Errorf("TriageIdentity() of a return that names nothing = %d, %+v; want %+v", id, identity, want)
	}
}

// TestFailureLedgerTriageNamesWhatFailed_EmptySignByGateTimedOut: a check that timed out with no failure line in its
// output is signed by its gate and the timeout, with kind hang.
func TestFailureLedgerTriageNamesWhatFailed_EmptySignByGateTimedOut(t *testing.T) {
	t.Parallel()
	check := store.NodeCheck{ID: workID("check"), State: store.NodeEnded, Exit: 124, TimedOut: true}
	want := store.FailureIdentity{Sign: "lint timed out", Kind: store.FailureKindHang, Description: "lint timed out"}
	if got := SignIdentity(check, identityGate); got != want {
		t.Errorf("SignIdentity() = %+v, want %+v", got, want)
	}
}

// TestFailureLedgerTriageNamesWhatFailed_CostCheckBySign: a cost check takes the signature identity too: its sign is
// store.CheckSign of its output, and its kind is other.
func TestFailureLedgerTriageNamesWhatFailed_CostCheckBySign(t *testing.T) {
	t.Parallel()
	check := store.NodeCheck{
		ID: workID("check"), State: store.NodeEnded, Exit: 3, Argv: []string{"orrery-cost", "--budget"},
		Stdout: "budget exceeded (exit 3)\n",
	}
	sign := store.CheckSign(check)
	if sign == "" || !strings.Contains(sign, "budget exceeded") {
		t.Fatalf("CheckSign() of the cost check = %q, want the line it printed", sign)
	}
	want := store.FailureIdentity{Sign: sign, Kind: store.FailureKindOther, Description: sign}
	if got := SignIdentity(check, "cost"); got != want {
		t.Errorf("SignIdentity() of a cost check = %+v, want %+v", got, want)
	}
}

// TestTriageKindOffered_OtherKeepsTheIdentity: a triage return whose identity has a package and a test the output names
// and kind other, the kind it gives when no other fits, is kept under that identity, not the check's sign.
func TestTriageKindOffered_OtherKeepsTheIdentity(t *testing.T) {
	t.Parallel()
	check := identityOutput()
	ret := `{"identity":{"package":"github.com/x/y","test":"TestSlow/case_one","file":"",` +
		`"kind":"other","description":"an odd failure"}}`
	id, identity := TriageIdentity(check, namingRow(ret), nil, identityGate)
	want := store.FailureIdentity{
		Package:     "github.com/x/y",
		Test:        "TestSlow/case_one",
		Kind:        store.FailureKindOther,
		Description: "an odd failure",
	}
	if id != 0 || identity != want {
		t.Errorf("TriageIdentity() of an identity of kind other = %d, %+v; want %+v, not the sign", id, identity, want)
	}
}

// TestTriageLedgerSlice_OutputNames: OutputNames holds a text the check's stdout, stderr or key lines hold, with runs of
// white space read as one space, and holds no empty text and no text the output lacks.
func TestTriageLedgerSlice_OutputNames(t *testing.T) {
	t.Parallel()
	names := OutputNames(identityOutput())
	for text, want := range map[string]bool{
		"github.com/x/y":      true,
		"x/y":                 true,
		"TestSlow/case_one":   true,
		"FAIL github.com/x/y": true,
		"  TestSlow ":         true,
		"github.com/x/z":      false,
		"TestFast":            false,
		"":                    false,
		"   ":                 false,
	} {
		if got := names(text); got != want {
			t.Errorf("OutputNames()(%q) = %t, want %t", text, got, want)
		}
	}
}

// TestTriageLedgerSlice_UnlistedOpenItemIsUsed: an item the triage names is used when it is any open item of the
// repository, which TriageIdentity is given whole, though the triage's prompt listed only the related ones.
func TestTriageLedgerSlice_UnlistedOpenItemIsUsed(t *testing.T) {
	t.Parallel()
	check := identityOutput()
	open := make([]store.FailureItem, 0, 1000)
	for id := int64(1); id <= 1000; id++ {
		open = append(open, openItem(id, store.FailureIdentity{
			Package: "internal/noise", Test: "TestNoise", Kind: "assertion", Description: "noise",
		}))
	}
	id, identity := TriageIdentity(check, namingRow(`{"item":777}`), open, identityGate)
	if id != 777 || identity != open[776].Identity {
		t.Errorf("TriageIdentity() of unlisted item 777 = %d, %+v; want item 777 with its identity", id, identity)
	}
}
