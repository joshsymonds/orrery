package interpret

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
)

// These tests check the Open ledger items section of a gate triage's prompt over a large ledger: it lists whole only
// the open items the epic reported, never an item because its package, test or sign matches the failure, counts the
// others and names the commands that search them and read one, for a node check and a step gate alike, and a triage
// that names an open item the section did not list is recorded against it. They also check that the triage's prompt and schema offer no empty kind. The records are invented, and every
// time is the test runner's fixed clock.

// sliceNoise is the number of open items of the large ledger that do not relate to the failure.
const sliceNoise = 997

// sliceMatched is the number of open items of the large ledger the epic did not report that a matcher would relate to
// the failure: one whose package the gate's output names and one whose sign is the failure's.
const sliceMatched = 2

// recordSliceNoise records sliceNoise open items under repository, as upkeep with no epic, so the epic under test
// reported none of them: each a test of its own in one of ten packages under internal/noise, with no sign, none of which
// a test's gate output names.
func recordSliceNoise(t *testing.T, s *store.Store, repository string) {
	t.Helper()
	for n := range sliceNoise {
		recordSliceItem(t, s, store.FailureRecord{Repository: repository}, fmt.Sprintf("noise:%d", n),
			store.FailureIdentity{
				Package: fmt.Sprintf("internal/noise/p%d", n%10), Test: fmt.Sprintf("TestNoise%04d", n),
				Kind: store.FailureKindAssertion, Description: fmt.Sprintf("noise failure %04d", n),
			})
	}
}

// recordSliceItem records one occurrence of identity from source, under the epic or repository at names.
func recordSliceItem(
	t *testing.T,
	s *store.Store,
	at store.FailureRecord,
	source string,
	identity store.FailureIdentity,
) {
	t.Helper()
	at.Source, at.Commit, at.Ruling, at.KeyLines, at.Identity = source, "c0ffee", store.FailureRulingUpkeep,
		identity.Description, identity
	if err := s.RecordFailure(context.Background(), at, runClock()); err != nil {
		t.Fatalf("RecordFailure %s: %v", source, err)
	}
}

// sliceItemID returns the id of the one open item of repository whose description is description.
func sliceItemID(t *testing.T, s *store.Store, repository, description string) int64 {
	t.Helper()
	items, err := s.FailureItems(context.Background(), store.FailureFilter{
		Repository: repository, Open: true, Search: description,
	})
	if err != nil || len(items) != 1 {
		t.Fatalf("open items described %q = %+v, %v; want one", description, items, err)
	}
	return items[0].ID
}

// checkReportedSection fails the test unless section, an Open ledger items section, lists exactly the items want
// names, whole with their occurrence counts and descriptions, then says others are open in repository, names both
// commands and tells the triage to search before it gives a new identity. No noise item is listed.
func checkReportedSection(t *testing.T, section, repository string, want []int64, others int) {
	t.Helper()
	var listed []string
	for line := range strings.Lines(section) {
		if strings.HasPrefix(line, "- item ") {
			listed = append(listed, line)
		}
	}
	if len(listed) != len(want) {
		t.Errorf("section lists %d items, want %d:\n%s", len(listed), len(want), section)
	}
	for _, id := range want {
		prefix := fmt.Sprintf("- item %d: package ", id)
		if !slices.ContainsFunc(listed, func(line string) bool {
			return strings.HasPrefix(line, prefix) && strings.Contains(line, " occurrence") &&
				strings.Contains(line, ". Said: ")
		}) {
			t.Errorf("section lacks the line of item %d starting %q:\n%s", id, prefix, section)
		}
	}
	for _, phrase := range []string{
		fmt.Sprintf("%d other open items of the failure ledger of %s are not listed here.", others, repository),
		"failure_list with {\"repository\":\"" + repository + "\",\"open\":true,\"search\":\"<word>\"} prints each open item",
		"failure_get with {\"item\":<n>} prints one item whole",
		"listed above or found with the commands above",
		"Only environment and flake verdicts record occurrences.",
	} {
		if !strings.Contains(section, phrase) {
			t.Errorf("section lacks %q:\n%s", phrase, section)
		}
	}
	if strings.Contains(section, "TestNoise") {
		t.Errorf("section lists a noise item, want none of them whole:\n%s", section)
	}
}

// sliceGateOutput is the output of the failed Done gate the node check tests triage.
const sliceGateOutput = "--- FAIL: TestX (0.10s)\n    b_test.go:12: boom\nFAIL\tgithub.com/x/b\t0.2s\n"

// TestTriageLedgerSlice_NodeCheckListsReportedAndCountsOthers: a failed Done gate over a ledger of 1,000 open items, of
// which the epic reported one, the gate's output names the package of one and one has the failure's sign, starts a
// triage whose Open ledger items section lists only the reported one whole, says 999 others are open, and names the
// search and show commands: the items a matcher would relate are counted, not listed. A triage that names one of the
// 999, which the section did not list, is recorded against it.
func TestTriageLedgerSlice_NodeCheckListsReportedAndCountsOthers(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w, candidate := triageWorld(t)
	repository, err := w.s.LedgerRepository(ctx, runEpic)
	if err != nil {
		t.Fatalf("LedgerRepository: %v", err)
	}
	gate := workID(t, w.s, integrateBatch, "done 1")
	endCheckWith(t, w.s, gate, store.NodeCheckEnd{Exit: 1, Stdout: sliceGateOutput})
	check, err := w.s.NodeCheck(ctx, gate)
	if err != nil {
		t.Fatalf("NodeCheck: %v", err)
	}
	recordSliceNoise(t, w.s, repository)
	recordSliceItem(t, w.s, store.FailureRecord{Epic: runEpic}, "reported", store.FailureIdentity{
		Package: "internal/cold", Test: "TestReported", Kind: store.FailureKindHang, Description: "reported here",
	})
	recordSliceItem(t, w.s, store.FailureRecord{Repository: repository}, "package", store.FailureIdentity{
		Package: "github.com/x/b", Test: "TestElsewhere", Kind: store.FailureKindAssertion, Description: "in b",
	})
	sign := kinds.SignIdentity(check, integrateDoneGate).Sign
	recordSliceItem(t, w.s, store.FailureRecord{Repository: repository}, "sign", store.FailureIdentity{
		Sign: sign, Kind: store.FailureKindOther, Description: "the same sign",
	})
	w.pass()

	start := w.triageAt(candidate)
	checkReportedSection(t, ledgerSection(t, start.Prompt), repository,
		[]int64{sliceItemID(t, w.s, repository, "reported here")}, sliceNoise+sliceMatched)

	unlisted := sliceItemID(t, w.s, repository, "noise failure 0500")
	endTaskStep(t, w.s, start.ID, "done", "done", map[string]any{
		"status": "done", "verdict": kinds.TriageEnvironment, "evidence": "b_test.go:12: boom", "citation": "",
		"reason": "judged so", "item": unlisted,
	})
	w.pass()
	_, occurrences, err := w.s.FailureItemOccurrences(ctx, unlisted)
	if err != nil || len(occurrences) != 2 {
		t.Fatalf("occurrences of unlisted item %d = %+v, %v; want its own and the triage's", unlisted, occurrences, err)
	}
	if got := occurrences[1]; got.Source != gate || got.Ruling != kinds.TriageEnvironment {
		t.Errorf("triage occurrence = %+v, want source %s with ruling environment", got, gate)
	}
}

// TestTriageLedgerSlice_StepGateListsReportedAndCountsOthers: a failed step gate over a ledger of 1,000 open items, of
// which the epic reported one, the gate's output names the package of one and one has the gate's sign as the step loop
// records it, starts a triage whose Open ledger items section lists only the reported one whole, says 999 others are
// open and names the search and show commands. A triage that names one of the 999 returns that item.
func TestTriageLedgerSlice_StepGateListsReportedAndCountsOthers(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	rig := newStepGateRig(t, roleFile(t, claudeRole(roleTriage)), "done", "")
	failure := rig.failure()
	failure.Check.Stderr = stepGateStderr + "FAIL\tgithub.com/x/gatepkg\t0.1s\n"
	recordSliceNoise(t, rig.s, rig.repo)
	recordSliceItem(t, rig.s, store.FailureRecord{Epic: stepGateEpic}, "reported", store.FailureIdentity{
		Package: "internal/cold", Test: "TestReported", Kind: store.FailureKindHang, Description: "reported here",
	})
	recordSliceItem(t, rig.s, store.FailureRecord{Repository: rig.repo}, "package", store.FailureIdentity{
		Package: "github.com/x/gatepkg", Test: "TestElsewhere", Kind: store.FailureKindAssertion,
		Description: "in gatepkg",
	})
	recordSliceItem(t, rig.s, store.FailureRecord{Repository: rig.repo}, "sign", store.FailureIdentity{
		Sign: failure.Gate + " " + failure.Sign, Kind: store.FailureKindOther, Description: "the same sign",
	})
	unlisted := sliceItemID(t, rig.s, rig.repo, "noise failure 0500")
	rig.steps.result = fmt.Sprintf(`{"status":"done","verdict":"flake",`+
		`"evidence":"gate_test.go:12: the gate broke here","citation":"","reason":"racy","item":%d}`, unlisted)

	got, err := rig.triage.TriageStepGate(ctx, failure)
	if err != nil {
		t.Fatalf("TriageStepGate = %v, want the verdict its triage gave", err)
	}
	checkReportedSection(t, ledgerSection(t, onlyStepGateStart(t, rig.steps).Prompt), rig.repo,
		[]int64{sliceItemID(t, rig.s, rig.repo, "reported here")}, sliceNoise+sliceMatched)
	if got.Item != unlisted {
		t.Errorf("verdict item = %d, want the unlisted open item %d the triage named", got.Item, unlisted)
	}
}

// TestTriageLedgerSlice_NothingReported: a triage for an epic that reported none of the open items says so, and still
// counts the others and names the commands.
func TestTriageLedgerSlice_NothingReported(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w, candidate := triageWorld(t)
	repository, err := w.s.LedgerRepository(ctx, runEpic)
	if err != nil {
		t.Fatalf("LedgerRepository: %v", err)
	}
	recordSliceNoise(t, w.s, repository)
	gate := workID(t, w.s, integrateBatch, "done 1")
	endCheckWith(t, w.s, gate, store.NodeCheckEnd{Exit: 1, Stdout: sliceGateOutput})
	w.pass()

	section := ledgerSection(t, w.triageAt(candidate).Prompt)
	checkReportedSection(t, section, repository, nil, sliceNoise)
	if !strings.Contains(section, "This epic reported none of its open items.") {
		t.Errorf("section does not say the epic reported no item:\n%s", section)
	}
}

// TestTriageKindOffered_SchemaAndGuideOfferNoEmptyKind: the triage's schema offers exactly store.FailureKinds as an
// identity's kind, with no empty value, and neither the schema nor the prompt's naming guide says the kind may be
// empty; both say other is the kind when no other fits.
func TestTriageKindOffered_SchemaAndGuideOfferNoEmptyKind(t *testing.T) {
	t.Parallel()
	var schema struct {
		Properties struct {
			Identity struct {
				Properties struct {
					Kind struct {
						Enum        []string `json:"enum"`
						Description string   `json:"description"`
					} `json:"kind"`
				} `json:"properties"`
			} `json:"identity"`
		} `json:"properties"`
	}
	if err := json.Unmarshal([]byte(TriageSchema), &schema); err != nil {
		t.Fatalf("TriageSchema is not JSON: %v", err)
	}
	kind := schema.Properties.Identity.Properties.Kind
	if !slices.Equal(kind.Enum, store.FailureKinds()) || slices.Contains(kind.Enum, "") {
		t.Errorf("identity kind enum = %q, want exactly %q with no empty kind", kind.Enum, store.FailureKinds())
	}
	if strings.Contains(kind.Description, "Empty") || !strings.Contains(kind.Description, "other when no other kind") {
		t.Errorf("identity kind description = %q, want other for no fitting kind and no empty kind", kind.Description)
	}
	guide := fmt.Sprintf(triageNamingGuide, strings.Join(store.FailureKinds(), ", "))
	if strings.Contains(guide, "or empty when you cannot tell") ||
		!strings.Contains(guide, "other when no other kind fits") {
		t.Errorf("naming guide = %q, want other for no fitting kind and no empty kind", guide)
	}
}

// TestTriageKindOffered_OtherIdentityIsRecorded: a triage that judges a failed Done gate environment and names an
// identity with a package and a test from the gate's output and kind other is recorded in the ledger under that
// identity, not under the check's sign.
func TestTriageKindOffered_OtherIdentityIsRecorded(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w, candidate := triageWorld(t)
	gate := workID(t, w.s, integrateBatch, "done 1")
	endCheckWith(t, w.s, gate, store.NodeCheckEnd{Exit: 1, Stdout: sliceGateOutput})
	w.pass()
	endTaskStep(t, w.s, w.triageAt(candidate).ID, "done", "done", map[string]any{
		"status": "done", "verdict": kinds.TriageEnvironment, "evidence": "b_test.go:12: boom", "citation": "",
		"reason": "judged so", "identity": map[string]any{
			"package": "github.com/x/b", "test": "TestX", "file": "", "kind": store.FailureKindOther,
			"description": "an odd failure",
		},
	})
	w.pass()

	repository, err := w.s.LedgerRepository(ctx, runEpic)
	if err != nil {
		t.Fatalf("LedgerRepository: %v", err)
	}
	items, err := w.s.FailureItems(ctx, store.FailureFilter{Repository: repository})
	if err != nil || len(items) != 1 {
		t.Fatalf("ledger items = %+v, %v; want the one the triage named", items, err)
	}
	want := store.FailureIdentity{
		Package: "github.com/x/b", Test: "TestX", Kind: store.FailureKindOther, Description: "an odd failure",
	}
	if items[0].Identity != want {
		t.Errorf("recorded identity = %+v, want %+v, not the check's sign", items[0].Identity, want)
	}
}
