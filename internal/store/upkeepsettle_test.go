package store

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// This file checks what an upkeep epic's end does to the items it was made to fix, and what a set aside stores: a shipped
// epic closes its items, an epic closed as superseded or abandoned returns them to open with its report, a stopped or
// unfinished epic holds them and the slot, and a set aside stores its row and its notice. The records are invented and
// their times are unix seconds the test gives the store, so no test reads a clock.

const (
	// settleEpic is the upkeep epic each test makes over the failure items it fixes.
	settleEpic = "orrery-0a1b2c3/upkeep-settle"
	// settleStep is the drafting step that sets an item aside in the tests.
	settleStep = "orrery-0a1b2c3/upkeep-draft"
	// settleReason is the reason an item is set aside for in the tests.
	settleReason = "Only a vendored tool fails here, and no change in this repository can fix it"
)

// settleMakeEpic makes settleEpic, an accepted epic of ledgerRepo, and records it as an upkeep epic under authorization
// that fixes items, at unix second 1_700_000_800.
func settleMakeEpic(t *testing.T, s *Store, authorization int64, items ...int64) {
	t.Helper()
	createLedgerEpic(t, s, settleEpic, ledgerRepo)
	if err := s.RecordUpkeepEpic(
		context.Background(), settleEpic, ledgerRepo, authorization, items, time.Unix(1_700_000_800, 0),
	); err != nil {
		t.Fatalf("RecordUpkeepEpic %s: %v", settleEpic, err)
	}
}

// settleSetPhase sets the phase of epic to phase, with the epic that replaces it and the report it was ended with, by a
// fixture write, so a test ends its epic in the phase it needs.
func settleSetPhase(t *testing.T, s *Store, epic, phase, supersededBy, report string) {
	t.Helper()
	if _, err := s.fixtureExec(context.Background(),
		`UPDATE epics SET phase = ?, superseded_by = ?, report_why = ? WHERE id = ?`,
		phase, supersededBy, report, epic,
	); err != nil {
		t.Fatalf("set epic %s to %s: %v", epic, phase, err)
	}
}

// settledRow returns the settled time, in unix seconds, and the settled phase of upkeep epic epic as its row holds them.
func settledRow(t *testing.T, s *Store, epic string) (int64, string) {
	t.Helper()
	var (
		settled int64
		phase   string
	)
	if err := s.read.QueryRowContext(context.Background(),
		`SELECT settled, settled_phase FROM upkeep_epics WHERE epic = ?`, epic,
	).Scan(&settled, &phase); err != nil {
		t.Fatalf("read upkeep epic %s: %v", epic, err)
	}
	return settled, phase
}

// settleItem returns the failure item with id, as the store reads it.
func settleItem(t *testing.T, s *Store, id int64) FailureItem {
	t.Helper()
	item, _, err := s.FailureItemOccurrences(context.Background(), id)
	if err != nil {
		t.Fatalf("FailureItemOccurrences(%d): %v", id, err)
	}
	return item
}

// itemNamed returns the id of the item among items whose test is test, failing the test when none is.
func itemNamed(t *testing.T, items []FailureItem, test string) int64 {
	t.Helper()
	for _, item := range items {
		if item.Identity.Test == test {
			return item.ID
		}
	}
	t.Fatalf("no failure item of %s among %d items", test, len(items))
	return 0
}

// TestUpkeepEpicEndSettlesItems_ShippedClosesAndFreesSlot checks that an upkeep epic in released, done or closed_shipped
// closes its items with words naming the epic, settles its upkeep row with its phase so the repository's slot is free,
// and changes no epics row.
func TestUpkeepEpicEndSettlesItems_ShippedClosesAndFreesSlot(t *testing.T) {
	t.Parallel()
	for _, phase := range []string{"released", "done", PhaseClosedShipped} {
		t.Run(phase, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			s := openEpicStore(t)
			authorization := upkeepGrant(t, s, ledgerRepo)
			createLedgerEpic(t, s, ledgerEpicA, ledgerRepo)
			recordLedger(t, s, ledgerEpicA, "gate:one", ledgerIdentity("TestShipped", "boom"), 1_700_000_200)
			item := ledgerItems(t, s, ledgerRepo, 1)[0].ID
			settleMakeEpic(t, s, authorization, item)
			settleSetPhase(t, s, settleEpic, phase, "", "")
			before, err := s.Epic(ctx, settleEpic)
			if err != nil {
				t.Fatalf("Epic %s: %v", settleEpic, err)
			}
			at := time.Unix(1_700_000_900, 0)

			settled, err := s.SettleUpkeepEpics(ctx, at)
			if err != nil {
				t.Fatalf("SettleUpkeepEpics: %v", err)
			}
			if len(settled) != 1 || settled[0].Epic != settleEpic || settled[0].SettledPhase != phase ||
				!slices.Equal(settled[0].Items, []int64{item}) || !settled[0].Settled.Equal(at) {
				t.Fatalf("SettleUpkeepEpics = %+v, want %s settled as %s with item %d at %v",
					settled, settleEpic, phase, item, at)
			}
			got := settleItem(t, s, item)
			if got.State != FailureClosed || !strings.Contains(got.Words, settleEpic) ||
				!strings.Contains(got.Words, phase) {
				t.Fatalf("item %d = state %q, words %q, want closed, naming %s and %s",
					item, got.State, got.Words, settleEpic, phase)
			}
			if settledAt, settledPhase := settledRow(t, s, settleEpic); settledAt != at.Unix() || settledPhase != phase {
				t.Fatalf("upkeep epic row settled = %d as %q, want %d as %q", settledAt, settledPhase, at.Unix(), phase)
			}
			if held, _, err := s.UpkeepSlot(ctx, ledgerRepo); err != nil || held {
				t.Fatalf("UpkeepSlot after the epic settled = %v, %v, want the slot free", held, err)
			}
			after, err := s.Epic(ctx, settleEpic)
			if err != nil {
				t.Fatalf("Epic %s after settling: %v", settleEpic, err)
			}
			before.Revision, after.Revision = 0, 0
			if !reflect.DeepEqual(before, after) {
				t.Fatalf("the epic row changed when the upkeep epic settled:\nbefore %+v\nafter  %+v", before, after)
			}
			if again, err := s.SettleUpkeepEpics(ctx, at); err != nil || len(again) != 0 {
				t.Fatalf("second SettleUpkeepEpics = %+v, %v, want none", again, err)
			}
		})
	}
}

// TestUpkeepEpicEndSettlesItems_ClosedReturnsOpenWithReport checks that an upkeep epic closed as superseded or abandoned
// returns its items to open, with words holding its id, its phase and its report, and superseded_by when it names one,
// and frees the repository's slot.
func TestUpkeepEpicEndSettlesItems_ClosedReturnsOpenWithReport(t *testing.T) {
	t.Parallel()
	cases := []struct {
		phase, supersededBy, report string
	}{
		{PhaseClosedSuperseded, "orrery-0a1b2c3/upkeep-next", "Rewritten as one epic"},
		{PhaseClosedAbandoned, "", "Dropped by the owner"},
	}
	for _, c := range cases {
		t.Run(c.phase, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			s := openEpicStore(t)
			authorization := upkeepGrant(t, s, ledgerRepo)
			createLedgerEpic(t, s, ledgerEpicA, ledgerRepo)
			recordLedger(t, s, ledgerEpicA, "gate:one", ledgerIdentity("TestReturned", "boom"), 1_700_000_200)
			item := ledgerItems(t, s, ledgerRepo, 1)[0].ID
			settleMakeEpic(t, s, authorization, item)
			settleSetPhase(t, s, settleEpic, c.phase, c.supersededBy, c.report)

			settled, err := s.SettleUpkeepEpics(ctx, time.Unix(1_700_000_900, 0))
			if err != nil || len(settled) != 1 || settled[0].SettledPhase != c.phase {
				t.Fatalf("SettleUpkeepEpics = %+v, %v, want %s settled as %s", settled, err, settleEpic, c.phase)
			}
			got := settleItem(t, s, item)
			if got.State != FailureOpen {
				t.Fatalf("item %d state = %q, want open", item, got.State)
			}
			for _, want := range []string{settleEpic, c.phase, c.report} {
				if !strings.Contains(got.Words, want) {
					t.Fatalf("item %d words %q do not name %q", item, got.Words, want)
				}
			}
			if c.supersededBy != "" && !strings.Contains(got.Words, c.supersededBy) {
				t.Fatalf("item %d words %q do not name the epic that replaces it, %s", item, got.Words, c.supersededBy)
			}
			if c.supersededBy == "" && strings.Contains(got.Words, "superseded") {
				t.Fatalf("item %d words %q name a superseding epic it does not have", item, got.Words)
			}
			if open, err := s.OpenFailureItems(ctx, ledgerRepo); err != nil || len(open) != 1 || open[0].ID != item {
				t.Fatalf("open items after the epic settled = %+v, %v, want item %d", open, err, item)
			}
			if held, _, err := s.UpkeepSlot(ctx, ledgerRepo); err != nil || held {
				t.Fatalf("UpkeepSlot after the epic settled = %v, %v, want the slot free", held, err)
			}
		})
	}
}

// TestUpkeepEpicEndSettlesItems_StoppedAndGapsHoldSlot checks that an upkeep epic stopped, ended with gaps or still live
// settles nothing: its items stay fixing and its slot stays held, until a later phase settles it.
func TestUpkeepEpicEndSettlesItems_StoppedAndGapsHoldSlot(t *testing.T) {
	t.Parallel()
	for _, phase := range []string{"stopped", "ended_with_gaps", "accepted"} {
		t.Run(phase, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			s := openEpicStore(t)
			authorization := upkeepGrant(t, s, ledgerRepo)
			createLedgerEpic(t, s, ledgerEpicA, ledgerRepo)
			recordLedger(t, s, ledgerEpicA, "gate:one", ledgerIdentity("TestHeld", "boom"), 1_700_000_200)
			item := ledgerItems(t, s, ledgerRepo, 1)[0].ID
			settleMakeEpic(t, s, authorization, item)
			fixing := settleItem(t, s, item)
			settleSetPhase(t, s, settleEpic, phase, "", "")

			settled, err := s.SettleUpkeepEpics(ctx, time.Unix(1_700_000_900, 0))
			if err != nil || len(settled) != 0 {
				t.Fatalf("SettleUpkeepEpics while %s = %+v, %v, want none", phase, settled, err)
			}
			if got := settleItem(t, s, item); got.State != FailureFixing || got.Words != fixing.Words {
				t.Fatalf("item %d while %s = state %q, words %q, want fixing, words %q",
					item, phase, got.State, got.Words, fixing.Words)
			}
			if held, by, err := s.UpkeepSlot(ctx, ledgerRepo); err != nil || !held || by != settleEpic {
				t.Fatalf("UpkeepSlot while %s = %v, %q, %v, want held by %s", phase, held, by, err, settleEpic)
			}
			if settledAt, _ := settledRow(t, s, settleEpic); settledAt != 0 {
				t.Fatalf("upkeep epic settled at %d while %s, want unsettled", settledAt, phase)
			}

			settleSetPhase(t, s, settleEpic, PhaseClosedShipped, "", "")
			settled, err = s.SettleUpkeepEpics(ctx, time.Unix(1_700_001_000, 0))
			if err != nil || len(settled) != 1 {
				t.Fatalf("SettleUpkeepEpics once the epic shipped = %+v, %v, want one", settled, err)
			}
			if got := settleItem(t, s, item); got.State != FailureClosed {
				t.Fatalf("item %d after the epic shipped = state %q, want closed", item, got.State)
			}
			if held, _, err := s.UpkeepSlot(ctx, ledgerRepo); err != nil || held {
				t.Fatalf("UpkeepSlot after the epic shipped = %v, %v, want the slot free", held, err)
			}
		})
	}
}

// TestUpkeepEpicEndSettlesItems_RecurrenceReopensClosedKeepsSetAside checks that an occurrence of a closed item reopens it,
// and that an occurrence of a set-aside item leaves it set aside and is listed among the occurrences it gained since it
// was set aside.
func TestUpkeepEpicEndSettlesItems_RecurrenceReopensClosedKeepsSetAside(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	authorization := upkeepGrant(t, s, ledgerRepo)
	createLedgerEpic(t, s, ledgerEpicA, ledgerRepo)
	recordLedger(t, s, ledgerEpicA, "gate:closed", ledgerIdentity("TestClosed", "boom"), 1_700_000_200)
	recordLedger(t, s, ledgerEpicA, "gate:aside", ledgerIdentity("TestAside", "boom two"), 1_700_000_210)
	items := ledgerItems(t, s, ledgerRepo, 2)
	closed, aside := itemNamed(t, items, "TestClosed"), itemNamed(t, items, "TestAside")
	if err := s.SetAsideFailure(ctx, aside, settleStep, settleReason, time.Unix(1_700_000_220, 0)); err != nil {
		t.Fatalf("SetAsideFailure: %v", err)
	}
	settleMakeEpic(t, s, authorization, closed)
	settleSetPhase(t, s, settleEpic, PhaseClosedShipped, "", "")
	if _, err := s.SettleUpkeepEpics(ctx, time.Unix(1_700_000_230, 0)); err != nil {
		t.Fatalf("SettleUpkeepEpics: %v", err)
	}
	if got := settleItem(t, s, closed); got.State != FailureClosed {
		t.Fatalf("item %d before its recurrence = state %q, want closed", closed, got.State)
	}

	recordLedger(t, s, ledgerEpicA, "gate:closed-again", ledgerIdentity("TestClosed", "boom"), 1_700_000_300)
	recordLedger(t, s, ledgerEpicA, "gate:aside-again", ledgerIdentity("TestAside", "boom two"), 1_700_000_310)

	reopened := settleItem(t, s, closed)
	if reopened.State != FailureOpen || reopened.Words != "" || reopened.Occurrences != 2 {
		t.Fatalf("closed item %d after its recurrence = state %q, words %q, %d occurrences; want open, no words, 2",
			closed, reopened.State, reopened.Words, reopened.Occurrences)
	}
	stayed := settleItem(t, s, aside)
	if stayed.State != FailureSetAside || stayed.Occurrences != 2 {
		t.Fatalf("set-aside item %d after its recurrence = state %q, %d occurrences; want set aside, 2",
			aside, stayed.State, stayed.Occurrences)
	}
	sets, err := s.SetAsideFailures(ctx, ledgerRepo)
	if err != nil || len(sets) != 1 {
		t.Fatalf("SetAsideFailures = %+v, %v, want the one set-aside item", sets, err)
	}
	set := sets[0]
	if set.Item.ID != aside || set.Reason != settleReason || set.Step != settleStep ||
		!set.At.Equal(time.Unix(1_700_000_220, 0)) {
		t.Fatalf("SetAsideFailures[0] = item %d, reason %q, step %q, at %v; want item %d, %q, %q, at 1700000220",
			set.Item.ID, set.Reason, set.Step, set.At, aside, settleReason, settleStep)
	}
	if len(set.Since) != 1 || set.Since[0].Source != "gate:aside-again" {
		t.Fatalf("occurrences since the set aside = %+v, want only gate:aside-again", set.Since)
	}
}

// TestUpkeepEpicEndSettlesItems_SetAsideNotice checks that SetAsideFailure moves an open item to set aside with its
// reason as its words, stores its upkeep_set_asides row and a set_aside notice naming the item and reason, and that a
// refused set aside writes none of them.
func TestUpkeepEpicEndSettlesItems_SetAsideNotice(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	createLedgerEpic(t, s, ledgerEpicA, ledgerRepo)
	recordLedger(t, s, ledgerEpicA, "gate:one", ledgerIdentity("TestAside", "boom"), 1_700_000_200)
	recordLedger(t, s, ledgerEpicA, "gate:two", ledgerIdentity("TestOpen", "boom two"), 1_700_000_210)
	items := ledgerItems(t, s, ledgerRepo, 2)
	aside, open := itemNamed(t, items, "TestAside"), itemNamed(t, items, "TestOpen")
	at := time.Unix(1_700_000_300, 0)

	if err := s.SetAsideFailure(ctx, aside, settleStep, settleReason, at); err != nil {
		t.Fatalf("SetAsideFailure: %v", err)
	}
	if got := settleItem(t, s, aside); got.State != FailureSetAside || got.Words != settleReason {
		t.Fatalf("item %d = state %q, words %q, want set aside with the reason", aside, got.State, got.Words)
	}
	if n := upkeepCount(t, s,
		`SELECT COUNT(*) FROM upkeep_set_asides WHERE item = ? AND reason = ? AND step = ? AND at = ?`,
		aside, settleReason, settleStep, at.Unix(),
	); n != 1 {
		t.Fatalf("set aside rows of item %d = %d, want 1 with the reason, step and time", aside, n)
	}
	notices, err := s.UpkeepNotices(ctx)
	if err != nil || len(notices) != 1 {
		t.Fatalf("untold upkeep notices = %+v, %v, want the one set_aside notice", notices, err)
	}
	notice := notices[0]
	if notice.Kind != UpkeepNoticeSetAside || notice.Repository != ledgerRepo || !slices.Equal(notice.Items, []int64{aside}) {
		t.Fatalf("notice = kind %q, repository %q, items %v; want set_aside of %s about item %d",
			notice.Kind, notice.Repository, notice.Items, ledgerRepo, aside)
	}
	for _, want := range []string{fmt.Sprintf("failure item %d (TestAside)", aside), settleReason} {
		if !strings.Contains(notice.Text, want) {
			t.Fatalf("notice text %q does not name %q", notice.Text, want)
		}
	}

	if err := s.SetAsideFailure(ctx, aside, settleStep, "another reason", at); err == nil {
		t.Fatalf("setting an item aside that is set aside = nil error, want a refusal")
	}
	if err := s.SetAsideFailure(ctx, open, settleStep, " ", at); err == nil {
		t.Fatalf("setting an item aside with a blank reason = nil error, want a refusal")
	}
	if err := s.SetAsideFailure(ctx, 999, settleStep, settleReason, at); !errors.Is(err, ErrFailureItemNotFound) {
		t.Fatalf("setting an unknown item aside = %v, want %v", err, ErrFailureItemNotFound)
	}
	if got := settleItem(t, s, aside); got.Words != settleReason {
		t.Fatalf("item %d words after the refusals = %q, want %q", aside, got.Words, settleReason)
	}
	if got := settleItem(t, s, open); got.State != FailureOpen {
		t.Fatalf("item %d after the refusals = state %q, want open", open, got.State)
	}
	if n := upkeepCount(t, s, `SELECT COUNT(*) FROM upkeep_set_asides`); n != 1 {
		t.Fatalf("set aside rows after the refusals = %d, want 1", n)
	}
	if notices, err := s.UpkeepNotices(ctx); err != nil || len(notices) != 1 {
		t.Fatalf("untold upkeep notices after the refusals = %+v, %v, want the one notice", notices, err)
	}
}
