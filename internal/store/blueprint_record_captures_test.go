package store

import (
	"cmp"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// This file checks the blueprint store methods of blueprintcaptures.go against the wireframe's data in
// web/visual/wireframe/round11/alchemy/sheets.js. The series of captures (their kinds, epics, order and dates), the epics
// that change each region, the verdict outcomes that hold and are unsure, each landing's will and did, and the stray the
// owner was shown are the wireframe's. What the drawing does not give is invented: the commits and times of captures it
// does not date, the candidate and post-release captures of hosts-push, the capture each diff is taken at, the restyled
// marks and their hashes, the one verdict that fails, every finding, and the planner's reasons.

// The epics the captures, diffs, landing sentences and strays of the accounts-round9 and hosts-push designs name, beyond the
// ones the sheets test names.
const (
	blueprintEpicPins       = "accounts-pins"
	blueprintEpicInbox      = "accounts-round9-web-inbox"
	blueprintEpicAndroid    = "accounts-round9-android"
	blueprintEpicRestart    = "host-restart-interrupts"
	blueprintEpicOfflineWeb = "hosts-offline-web"
)

// recordParts is one design and each part of its blueprint record, as the wireframe draws them.
type recordParts struct {
	id       string
	sheets   []*orreryv1.Sheet
	pins     []*orreryv1.BlueprintPin
	captures []*orreryv1.Capture
	diffs    []*orreryv1.Diff
	verdicts []*orreryv1.Verdict
	landing  []*orreryv1.LandingSentence
	strays   []*orreryv1.Stray
}

// wireframeRecordParts returns the parts of the accounts-round9 and hosts-push designs, each freshly built. Each design's
// diffs and verdicts are written out of key order, so the store must return them in key order.
func wireframeRecordParts() []recordParts {
	return []recordParts{
		{
			id:       blueprintAccounts,
			sheets:   accountsRound9Sheets(),
			pins:     wireframeBlueprintPins()[1].pins,
			captures: accountsRound9Captures(),
			diffs:    accountsRound9Diffs(),
			verdicts: accountsRound9Verdicts(),
			landing:  accountsRound9Landing(),
			strays:   accountsRound9Strays(),
		},
		{
			id:       blueprintHosts,
			sheets:   hostsPushSheets(),
			pins:     wireframeBlueprintPins()[0].pins,
			captures: hostsPushCaptures(),
			diffs:    hostsPushDiffs(),
			verdicts: hostsPushVerdicts(),
			landing:  hostsPushLanding(),
			strays:   hostsPushStrays(),
		},
	}
}

// wireframeTime returns the unix seconds of a time in the wireframe's 2026, at hour o'clock UTC. The fixtures are written
// out from the wireframe's dates, so no test reads a clock.
func wireframeTime(month time.Month, day, hour int) int64 {
	return time.Date(2026, month, day, hour, 0, 0, 0, time.UTC).Unix()
}

// wireframeCapture returns one capture of a design's series.
func wireframeCapture(
	id string, kind orreryv1.CaptureKind, epic string, ordinal int32, commit string, at int64,
) *orreryv1.Capture {
	return &orreryv1.Capture{Id: id, Kind: kind, Epic: epic, Ordinal: ordinal, Commit: commit, Time: at}
}

// accountsRound9Captures returns the series of the accounts-round9 design, as the wireframe's caps give it: the base, then
// each batch, gap and landing in the order they happened.
func accountsRound9Captures() []*orreryv1.Capture {
	const (
		batch   = orreryv1.CaptureKind_CAPTURE_KIND_BATCH
		landing = orreryv1.CaptureKind_CAPTURE_KIND_LANDING
	)
	return []*orreryv1.Capture{
		wireframeCapture("cap-1", orreryv1.CaptureKind_CAPTURE_KIND_BASE, "", 1, "a1b2c01",
			wireframeTime(time.November, 26, 9)),
		wireframeCapture("cap-2", batch, blueprintEpicPins, 2, "a1b2c02", wireframeTime(time.November, 26, 15)),
		wireframeCapture("cap-3", landing, blueprintEpicPins, 3, "a1b2c03", wireframeTime(time.November, 27, 12)),
		wireframeCapture("cap-4", landing, blueprintEpicAndroid, 4, "a1b2c04", wireframeTime(time.December, 3, 12)),
		wireframeCapture("cap-5", batch, blueprintEpicInbox, 5, "a1b2c05", wireframeTime(time.December, 4, 10)),
		wireframeCapture("cap-6", landing, blueprintEpicInbox, 6, "a1b2c06", wireframeTime(time.December, 4, 16)),
		wireframeCapture("cap-7", batch, blueprintHead, 7, "a1b2c07", wireframeTime(time.December, 5, 9)),
		wireframeCapture(
			"cap-8",
			orreryv1.CaptureKind_CAPTURE_KIND_GAP,
			blueprintHead,
			8,
			"a1b2c08",
			wireframeTime(time.December, 5, 11),
		),
		wireframeCapture("cap-9", batch, blueprintHead, 9, "a1b2c09", wireframeTime(time.December, 5, 13)),
		wireframeCapture("cap-10", landing, blueprintHead, 10, "a1b2c10", wireframeTime(time.December, 5, 17)),
	}
}

// hostsPushCaptures returns the series of the hosts-push design, as the wireframe's caps give it, with a recut in it. Its
// last two captures are not in the drawing: a release candidate and a capture after the release shipped, invented here so
// that every kind of capture is stored.
func hostsPushCaptures() []*orreryv1.Capture {
	const (
		batch   = orreryv1.CaptureKind_CAPTURE_KIND_BATCH
		landing = orreryv1.CaptureKind_CAPTURE_KIND_LANDING
	)
	return []*orreryv1.Capture{
		wireframeCapture("cap-1", orreryv1.CaptureKind_CAPTURE_KIND_BASE, "", 1, "d4e5f01",
			wireframeTime(time.November, 28, 12)),
		wireframeCapture("cap-2", landing, blueprintEpicRestart, 2, "d4e5f02", wireframeTime(time.November, 29, 12)),
		wireframeCapture("cap-3", batch, blueprintProtocol, 3, "d4e5f03", wireframeTime(time.November, 30, 9)),
		wireframeCapture("cap-4", landing, blueprintProtocol, 4, "d4e5f04", wireframeTime(time.November, 30, 17)),
		wireframeCapture("cap-5", landing, blueprintPane, 5, "d4e5f05", wireframeTime(time.December, 1, 9)),
		wireframeCapture("cap-6", landing, blueprintEpicOfflineWeb, 6, "d4e5f06", wireframeTime(time.December, 1, 10)),
		wireframeCapture("cap-7", landing, blueprintOfflineDroid, 7, "d4e5f07", wireframeTime(time.December, 1, 11)),
		wireframeCapture("cap-8", batch, blueprintEngine, 8, "d4e5f08", wireframeTime(time.December, 1, 12)),
		wireframeCapture(
			"cap-9",
			orreryv1.CaptureKind_CAPTURE_KIND_RECUT,
			blueprintEngine,
			9,
			"d4e5f09",
			wireframeTime(time.December, 1, 13),
		),
		wireframeCapture("cap-10", landing, blueprintEngine, 10, "d4e5f10", wireframeTime(time.December, 1, 16)),
		wireframeCapture(
			"cap-11",
			orreryv1.CaptureKind_CAPTURE_KIND_CANDIDATE,
			blueprintEngine,
			11,
			"d4e5f11",
			wireframeTime(time.December, 1, 18),
		),
		wireframeCapture(
			"cap-12",
			orreryv1.CaptureKind_CAPTURE_KIND_POST_RELEASE,
			blueprintEngine,
			12,
			"d4e5f12",
			wireframeTime(time.December, 2, 9),
		),
	}
}

// accountsRound9Diffs returns the diffs of the accounts-round9 design. The first is the one that carries a restyled mark, and
// it is written first, so the test that replaces the diffs with it checks that the others go.
func accountsRound9Diffs() []*orreryv1.Diff {
	return []*orreryv1.Diff{
		{
			Capture: "cap-10",
			Sheet:   "head",
			Changes: []*orreryv1.Diff_Change{
				{Region: "title.context", Epics: []string{blueprintHead}, Merged: true},
				{
					Region: "account.windows",
					Epics:  []string{blueprintHead},
					Merged: true,
					Restyled: &orreryv1.Restyled{
						BasePictureHash: "head-base-windows",
						TipPictureHash:  "head-tip-windows",
					},
				},
			},
		},
		{
			Capture: "cap-7",
			Sheet:   "head",
			Changes: []*orreryv1.Diff_Change{
				{Region: "machine.memory", Epics: []string{blueprintHead}},
				{Region: "machine.host", Epics: []string{blueprintHead}},
				{Region: "machine.cpu", Epics: []string{blueprintHead}},
			},
		},
		{
			Capture: "cap-4",
			Sheet:   "phone",
			Changes: []*orreryv1.Diff_Change{
				{Region: "account.who", Epics: []string{blueprintEpicAndroid}, Merged: true},
				{Region: "account.windows", Epics: []string{blueprintEpicAndroid}, Merged: true},
				{Region: "account.context", Epics: []string{blueprintEpicAndroid}, Merged: true},
			},
		},
	}
}

// hostsPushDiffs returns the diffs of the hosts-push design. The calls sheet's result region is changed by two epics, the
// wireframe's by and at for it, and carries a restyled mark, whose hashes are invented.
func hostsPushDiffs() []*orreryv1.Diff {
	return []*orreryv1.Diff{
		{
			Capture: "cap-10",
			Sheet:   "calls",
			Changes: []*orreryv1.Diff_Change{
				{
					Region: "result",
					Epics:  []string{blueprintProtocol, blueprintEngine},
					Merged: true,
					Restyled: &orreryv1.Restyled{
						BasePictureHash: "calls-result-base", TipPictureHash: "calls-result-tip",
					},
				},
				{Region: "old.ping", Epics: []string{blueprintEngine}, Merged: true},
			},
		},
		{
			Capture: "cap-8",
			Sheet:   "calls",
			Changes: []*orreryv1.Diff_Change{{Region: "old.ping", Epics: []string{blueprintEngine}}},
		},
		{
			Capture: "cap-5",
			Sheet:   "calls",
			Changes: []*orreryv1.Diff_Change{
				{Region: "old.pane", Epics: []string{blueprintPane}, Merged: true},
				{Region: "leave.pane", Epics: []string{blueprintPane}, Merged: true},
			},
		},
		{
			Capture: "cap-4",
			Sheet:   "calls",
			Changes: []*orreryv1.Diff_Change{{Region: "report", Epics: []string{blueprintProtocol}, Merged: true}},
		},
		{
			Capture: "cap-4",
			Sheet:   "quiet",
			Changes: []*orreryv1.Diff_Change{{Region: "rest.frozen", Epics: []string{blueprintProtocol}, Merged: true}},
		},
	}
}

// accountsRound9Verdicts returns the verdicts on the accounts-round9 design's pins. The pin that moved is judged unsure at
// one capture, then holds at the landing; the drawing gives the verdicts' outcomes, and the findings are invented.
func accountsRound9Verdicts() []*orreryv1.Verdict {
	return []*orreryv1.Verdict{
		{
			Pin: 3, Capture: "cap-10", Outcome: orreryv1.VerdictOutcome_VERDICT_OUTCOME_HOLDS,
		},
		{
			Pin:     1,
			Capture: "cap-10",
			Outcome: orreryv1.VerdictOutcome_VERDICT_OUTCOME_HOLDS,
			Findings: []*orreryv1.Verdict_Finding{
				{
					Claim:    "Its own machine’s cpu, memory, disk and net",
					Observed: "four meters, each read from its own host",
					Material: true,
				},
			},
		},
		{
			Pin:     1,
			Capture: "cap-7",
			Outcome: orreryv1.VerdictOutcome_VERDICT_OUTCOME_UNDETERMINED,
			Findings: []*orreryv1.Verdict_Finding{
				{
					Claim:    "Its own machine’s cpu, memory, disk and net",
					Observed: "cpu and memory read; disk and net are not in the capture",
					Material: true,
				},
				{
					Claim:    "A host that another machine reads shows the same meters",
					Observed: "not in the capture",
					Material: false,
				},
			},
		},
	}
}

// hostsPushVerdicts returns the verdicts on the hosts-push design's pins: a pin that fails at the first landing, one unsure
// at a batch and holding at the last landing, and holds at others. The outcomes are the wireframe's, and the findings are
// invented.
func hostsPushVerdicts() []*orreryv1.Verdict {
	return []*orreryv1.Verdict{
		{
			Pin:     6,
			Capture: "cap-2",
			Outcome: orreryv1.VerdictOutcome_VERDICT_OUTCOME_FAILS,
			Findings: []*orreryv1.Verdict_Finding{
				{
					Claim:    "Nothing else waits on a quiet host",
					Observed: "the other epics wait on the quiet host until its protocol lands",
					Material: true,
				},
				{
					Claim:    "The quiet host’s step is frozen, not failed",
					Observed: "frozen: the engine waits on the host",
					Material: false,
				},
			},
		},
		{
			Pin:     2,
			Capture: "cap-10",
			Outcome: orreryv1.VerdictOutcome_VERDICT_OUTCOME_HOLDS,
			Findings: []*orreryv1.Verdict_Finding{
				{
					Claim:    "A host that accepts no connection runs a step end to end",
					Observed: "the 4 captured runs all end their steps",
					Material: true,
				},
			},
		},
		{
			Pin:     2,
			Capture: "cap-3",
			Outcome: orreryv1.VerdictOutcome_VERDICT_OUTCOME_UNDETERMINED,
			Findings: []*orreryv1.Verdict_Finding{
				{
					Claim:    "A host that accepts no connection runs a step end to end",
					Observed: "one step ran on the host; no run had the host unreachable",
					Material: true,
				},
			},
		},
		{
			Pin:     3,
			Capture: "cap-4",
			Outcome: orreryv1.VerdictOutcome_VERDICT_OUTCOME_HOLDS,
			Findings: []*orreryv1.Verdict_Finding{
				{
					Claim:    "A host reports, and takes its own work",
					Observed: "the host reports every few seconds and takes its work",
					Material: true,
				},
			},
		},
		{
			Pin:     4,
			Capture: "cap-8",
			Outcome: orreryv1.VerdictOutcome_VERDICT_OUTCOME_HOLDS,
			Findings: []*orreryv1.Verdict_Finding{
				{Claim: "Unheard for 60 s is quiet", Observed: "quiet at 60 s unheard", Material: true},
			},
		},
	}
}

// accountsRound9Landing returns what each epic of the accounts-round9 design does to each sheet, as the wireframe's steps
// give it, with the sheet each epic changes.
func accountsRound9Landing() []*orreryv1.LandingSentence {
	return []*orreryv1.LandingSentence{
		{
			Epic:  blueprintHead,
			Sheet: "head",
			Will:  "will add the machine’s 4 meters and the account band",
			Did:   "added the machine’s 4 meters and the account band",
		},
		{
			Epic:  blueprintEpicPins,
			Sheet: "store",
			Will:  "will add 2 tables and a seat kind to the store",
			Did:   "added 2 tables and a seat kind to the store",
		},
		{
			Epic:  blueprintEpicAndroid,
			Sheet: "phone",
			Will:  "will show the account band on the phone",
			Did:   "first to show the account band, on the phone",
		},
		{
			Epic:  blueprintEpicInbox,
			Sheet: "accounts",
			Will:  "will put a band for each group over the inbox",
			Did:   "banded the inbox by group; pins and seats on a new page",
		},
	}
}

// hostsPushLanding returns what each epic of the hosts-push design does to each sheet, as the wireframe's steps give it.
func hostsPushLanding() []*orreryv1.LandingSentence {
	return []*orreryv1.LandingSentence{
		{
			Epic:  blueprintProtocol,
			Sheet: "calls",
			Will:  "will have hosts report, and take their own work",
			Did:   "had hosts report, and take their own work",
		},
		{
			Epic:  blueprintEpicRestart,
			Sheet: "quiet",
			Will:  "will make a restarted host interrupt its steps",
			Did:   "made a restarted host interrupt its steps, not fail them",
		},
		{
			Epic:  blueprintEngine,
			Sheet: "node",
			Will:  "will move engine work to the inbox; pings and --listen go",
			Did:   "moved engine work to the inbox; pings and --listen went",
		},
		{
			Epic:  blueprintPane,
			Sheet: "calls",
			Will:  "will send pane keys through the host’s inbox",
			Did:   "sent pane keys through the host’s inbox",
		},
	}
}

// accountsRound9Strays returns the change the wireframe shows as strayed, which its planner raised to the owner, and a
// second one the planner did not raise. The planner's reasons are invented.
func accountsRound9Strays() []*orreryv1.Stray {
	return []*orreryv1.Stray{
		{
			What:          "The inbox’s empty state lost its “Start one” button",
			Epic:          blueprintHead,
			RaisedToOwner: true,
			PlannerReason: "The button is in the contract’s own words, so the owner decides whether it stays out",
		},
		{
			What:          "The directory pin’s label is shortened to fit its box",
			Epic:          blueprintEpicInbox,
			RaisedToOwner: false,
			PlannerReason: "A label cut for width inside the pin’s own box, which the contract already names",
		},
	}
}

// hostsPushStrays returns one change outside the hosts-push design's contract, which its planner kept without a question.
// The reason is invented.
func hostsPushStrays() []*orreryv1.Stray {
	return []*orreryv1.Stray{
		{
			What:          "A pane send retries once when its host is busy",
			Epic:          blueprintPane,
			RaisedToOwner: false,
			PlannerReason: "A retry inside the send’s own region, which the contract already names",
		},
	}
}

// sortedRecordPins returns pins in number order, the order the store returns them in, without changing pins.
func sortedRecordPins(pins []*orreryv1.BlueprintPin) []*orreryv1.BlueprintPin {
	return slices.SortedFunc(slices.Values(pins), func(a, b *orreryv1.BlueprintPin) int {
		return cmp.Compare(a.GetNumber(), b.GetNumber())
	})
}

// sortedDiffs returns copies of diffs in the order Diffs returns them, by capture and then sheet, each with its changed
// regions in key order. diffs is not changed.
func sortedDiffs(t *testing.T, diffs []*orreryv1.Diff) []*orreryv1.Diff {
	t.Helper()
	clones := make([]*orreryv1.Diff, 0, len(diffs))
	for _, diff := range diffs {
		clone, ok := proto.Clone(diff).(*orreryv1.Diff)
		if !ok {
			t.Fatalf("clone of diff of sheet %s is not a diff", diff.GetSheet())
		}
		slices.SortFunc(clone.GetChanges(), func(a, b *orreryv1.Diff_Change) int {
			return strings.Compare(a.GetRegion(), b.GetRegion())
		})
		clones = append(clones, clone)
	}
	slices.SortFunc(clones, func(a, b *orreryv1.Diff) int {
		return cmp.Or(strings.Compare(a.GetCapture(), b.GetCapture()), strings.Compare(a.GetSheet(), b.GetSheet()))
	})
	return clones
}

// sortedVerdicts returns verdicts in the order Verdicts returns them, by pin and then capture, without changing verdicts.
func sortedVerdicts(verdicts []*orreryv1.Verdict) []*orreryv1.Verdict {
	return slices.SortedFunc(slices.Values(verdicts), func(a, b *orreryv1.Verdict) int {
		return cmp.Or(cmp.Compare(a.GetPin(), b.GetPin()), strings.Compare(a.GetCapture(), b.GetCapture()))
	})
}

// sortedLanding returns landing sentences in the order LandingSentences returns them, by epic and then sheet, without
// changing sentences.
func sortedLanding(sentences []*orreryv1.LandingSentence) []*orreryv1.LandingSentence {
	return slices.SortedFunc(slices.Values(sentences), func(a, b *orreryv1.LandingSentence) int {
		return cmp.Or(strings.Compare(a.GetEpic(), b.GetEpic()), strings.Compare(a.GetSheet(), b.GetSheet()))
	})
}

// sheetsAsRead returns copies of sheets as Sheets returns them: in id order, with each sheet's revisions in number order and
// its regions in key order. sheets is not changed.
func sheetsAsRead(t *testing.T, sheets []*orreryv1.Sheet) []*orreryv1.Sheet {
	t.Helper()
	clones := make([]*orreryv1.Sheet, 0, len(sheets))
	for _, sheet := range sheets {
		clone, ok := proto.Clone(sheet).(*orreryv1.Sheet)
		if !ok {
			t.Fatalf("clone of sheet %s is not a sheet", sheet.GetId())
		}
		slices.SortFunc(clone.GetRevisions(), func(a, b *orreryv1.Revision) int {
			return cmp.Compare(a.GetNumber(), b.GetNumber())
		})
		slices.SortFunc(clone.GetRegions(), func(a, b *orreryv1.Region) int {
			return strings.Compare(a.GetKey(), b.GetKey())
		})
		clones = append(clones, clone)
	}
	return sortedSheets(clones)
}

// assertSameMessages checks that got and want hold equal messages in the same order.
func assertSameMessages[M proto.Message](t *testing.T, what string, got, want []M) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s = %d, want %d", what, len(got), len(want))
	}
	for i := range want {
		if !proto.Equal(got[i], want[i]) {
			t.Errorf("%s %d = %s, want %s", what, i, prototext.Format(got[i]), prototext.Format(want[i]))
		}
	}
}

// TestBlueprintRecordStoreCaptures checks that each design's captures, with their kinds, epics, ordinals, commits and times,
// are written and read back equal in the order they were taken. A second PutCaptures of a design replaces its captures.
func TestBlueprintRecordStoreCaptures(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openBlueprintStore(t)
	for _, parts := range wireframeRecordParts() {
		if err := s.PutCaptures(ctx, parts.id, parts.captures); err != nil {
			t.Fatalf("PutCaptures of %s: %v", parts.id, err)
		}
		got, err := s.Captures(ctx, parts.id)
		if err != nil {
			t.Fatalf("Captures of %s: %v", parts.id, err)
		}
		assertSameMessages(t, "captures of "+parts.id, got, parts.captures)
	}

	accounts := wireframeRecordParts()[0]
	if err := s.PutCaptures(ctx, accounts.id, accounts.captures[:2]); err != nil {
		t.Fatalf("PutCaptures replacing %s: %v", accounts.id, err)
	}
	got, err := s.Captures(ctx, accounts.id)
	if err != nil {
		t.Fatalf("Captures of %s after replacing: %v", accounts.id, err)
	}
	assertSameMessages(t, "captures of "+accounts.id+" after replacing", got, accounts.captures[:2])
}

// TestBlueprintRecordStoreDiffs checks that each design's diffs are written and read back equal: each changed region with
// the epics that touched it, whether it merged, and its restyled mark with the two picture hashes. A second PutDiffs of a
// design replaces its diffs, and the restyled marks and changed regions of the diffs it replaces go with them.
func TestBlueprintRecordStoreDiffs(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openBlueprintStore(t)
	for _, parts := range wireframeRecordParts() {
		if err := s.PutDiffs(ctx, parts.id, parts.diffs); err != nil {
			t.Fatalf("PutDiffs of %s: %v", parts.id, err)
		}
		got, err := s.Diffs(ctx, parts.id)
		if err != nil {
			t.Fatalf("Diffs of %s: %v", parts.id, err)
		}
		assertSameMessages(t, "diffs of "+parts.id, got, sortedDiffs(t, parts.diffs))
	}

	accounts := wireframeRecordParts()[0]
	if err := s.PutDiffs(ctx, accounts.id, accounts.diffs[:1]); err != nil {
		t.Fatalf("PutDiffs replacing %s: %v", accounts.id, err)
	}
	got, err := s.Diffs(ctx, accounts.id)
	if err != nil {
		t.Fatalf("Diffs of %s after replacing: %v", accounts.id, err)
	}
	assertSameMessages(t, "diffs of "+accounts.id+" after replacing", got, sortedDiffs(t, accounts.diffs[:1]))
}

// TestBlueprintRecordStoreVerdicts checks that each design's verdicts, with their outcomes and their findings, the claim,
// what was observed and whether it bears on the verdict, are written and read back equal in pin and capture order. A
// second PutVerdicts of a design replaces its verdicts.
func TestBlueprintRecordStoreVerdicts(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openBlueprintStore(t)
	for _, parts := range wireframeRecordParts() {
		if err := s.PutVerdicts(ctx, parts.id, parts.verdicts); err != nil {
			t.Fatalf("PutVerdicts of %s: %v", parts.id, err)
		}
		got, err := s.Verdicts(ctx, parts.id)
		if err != nil {
			t.Fatalf("Verdicts of %s: %v", parts.id, err)
		}
		assertSameMessages(t, "verdicts of "+parts.id, got, sortedVerdicts(parts.verdicts))
	}

	accounts := wireframeRecordParts()[0]
	if err := s.PutVerdicts(ctx, accounts.id, nil); err != nil {
		t.Fatalf("PutVerdicts replacing %s: %v", accounts.id, err)
	}
	got, err := s.Verdicts(ctx, accounts.id)
	if err != nil {
		t.Fatalf("Verdicts of %s after replacing: %v", accounts.id, err)
	}
	assertSameMessages(t, "verdicts of "+accounts.id+" after replacing", got, []*orreryv1.Verdict{})
}

// TestBlueprintRecordStoreLandingSentences checks that each design's landing sentences, what each epic will do to a sheet
// and what it did, are written and read back equal in epic and sheet order. A second PutLandingSentences of a design
// replaces its sentences.
func TestBlueprintRecordStoreLandingSentences(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openBlueprintStore(t)
	for _, parts := range wireframeRecordParts() {
		if err := s.PutLandingSentences(ctx, parts.id, parts.landing); err != nil {
			t.Fatalf("PutLandingSentences of %s: %v", parts.id, err)
		}
		got, err := s.LandingSentences(ctx, parts.id)
		if err != nil {
			t.Fatalf("LandingSentences of %s: %v", parts.id, err)
		}
		assertSameMessages(t, "landing sentences of "+parts.id, got, sortedLanding(parts.landing))
	}

	accounts := wireframeRecordParts()[0]
	if err := s.PutLandingSentences(ctx, accounts.id, accounts.landing[:1]); err != nil {
		t.Fatalf("PutLandingSentences replacing %s: %v", accounts.id, err)
	}
	got, err := s.LandingSentences(ctx, accounts.id)
	if err != nil {
		t.Fatalf("LandingSentences of %s after replacing: %v", accounts.id, err)
	}
	assertSameMessages(
		t,
		"landing sentences of "+accounts.id+" after replacing",
		got,
		sortedLanding(accounts.landing[:1]),
	)
}

// TestBlueprintRecordStoreStrays checks that each design's strays, with the epic that made each change, whether the planner
// raised it to the owner and the planner's reason, are written and read back equal in the order they were written. A
// second PutStrays of a design replaces its strays, so a design left with none reads back none.
func TestBlueprintRecordStoreStrays(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openBlueprintStore(t)
	for _, parts := range wireframeRecordParts() {
		if err := s.PutStrays(ctx, parts.id, parts.strays); err != nil {
			t.Fatalf("PutStrays of %s: %v", parts.id, err)
		}
		got, err := s.Strays(ctx, parts.id)
		if err != nil {
			t.Fatalf("Strays of %s: %v", parts.id, err)
		}
		assertSameMessages(t, "strays of "+parts.id, got, parts.strays)
	}

	accounts := wireframeRecordParts()[0]
	if err := s.PutStrays(ctx, accounts.id, nil); err != nil {
		t.Fatalf("PutStrays replacing %s: %v", accounts.id, err)
	}
	got, err := s.Strays(ctx, accounts.id)
	if err != nil {
		t.Fatalf("Strays of %s after replacing: %v", accounts.id, err)
	}
	assertSameMessages(t, "strays of "+accounts.id+" after replacing", got, []*orreryv1.Stray{})
}

// TestBlueprintRecordStoreWhole checks that each design's whole blueprint record, written part by part, is read back equal
// by BlueprintRecord, and that it is still equal after a protojson round trip. A design with nothing stored reads back as a
// record of its own with no parts.
func TestBlueprintRecordStoreWhole(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openBlueprintStore(t)
	for _, parts := range wireframeRecordParts() {
		if err := s.PutSheets(ctx, parts.id, parts.sheets); err != nil {
			t.Fatalf("PutSheets of %s: %v", parts.id, err)
		}
		if err := s.PutPins(ctx, parts.id, parts.pins); err != nil {
			t.Fatalf("PutPins of %s: %v", parts.id, err)
		}
		if err := s.PutCaptures(ctx, parts.id, parts.captures); err != nil {
			t.Fatalf("PutCaptures of %s: %v", parts.id, err)
		}
		if err := s.PutDiffs(ctx, parts.id, parts.diffs); err != nil {
			t.Fatalf("PutDiffs of %s: %v", parts.id, err)
		}
		if err := s.PutVerdicts(ctx, parts.id, parts.verdicts); err != nil {
			t.Fatalf("PutVerdicts of %s: %v", parts.id, err)
		}
		if err := s.PutLandingSentences(ctx, parts.id, parts.landing); err != nil {
			t.Fatalf("PutLandingSentences of %s: %v", parts.id, err)
		}
		if err := s.PutStrays(ctx, parts.id, parts.strays); err != nil {
			t.Fatalf("PutStrays of %s: %v", parts.id, err)
		}

		want := &orreryv1.BlueprintRecord{
			Design:           parts.id,
			Sheets:           sheetsAsRead(t, parts.sheets),
			Pins:             sortedRecordPins(parts.pins),
			Captures:         parts.captures,
			Diffs:            sortedDiffs(t, parts.diffs),
			Verdicts:         sortedVerdicts(parts.verdicts),
			LandingSentences: sortedLanding(parts.landing),
			Strays:           parts.strays,
		}
		got, err := s.BlueprintRecord(ctx, parts.id)
		if err != nil {
			t.Fatalf("BlueprintRecord of %s: %v", parts.id, err)
		}
		if !proto.Equal(got, want) {
			t.Errorf("BlueprintRecord of %s = %s, want %s", parts.id, prototext.Format(got), prototext.Format(want))
		}

		data, err := protojson.Marshal(got)
		if err != nil {
			t.Fatalf("marshal BlueprintRecord of %s: %v", parts.id, err)
		}
		var decoded orreryv1.BlueprintRecord
		if err := protojson.Unmarshal(data, &decoded); err != nil {
			t.Fatalf("unmarshal BlueprintRecord of %s: %v", parts.id, err)
		}
		if !proto.Equal(&decoded, want) {
			t.Errorf("BlueprintRecord of %s after protojson = %s, want %s", parts.id, data, prototext.Format(want))
		}
	}

	const unknown = "no-such-design"
	got, err := s.BlueprintRecord(ctx, unknown)
	if err != nil {
		t.Fatalf("BlueprintRecord of %s: %v", unknown, err)
	}
	if want := (&orreryv1.BlueprintRecord{Design: unknown}); !proto.Equal(got, want) {
		t.Errorf("BlueprintRecord of %s = %s, want only its design", unknown, prototext.Format(got))
	}
}
