package upkeep_test

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/upkeep"
)

// settleEpicID is the upkeep epic the settle tests record items under.
const settleEpicID = "orrery-3c4d5e6/upkeep-settle"

// settleSetAside is one set-aside entry of a drafting return: the item, and the reason it is set aside for.
type settleSetAside struct {
	Item   int64  `json:"item"`
	Reason string `json:"reason"`
}

// settleReturn returns a done drafting return. It drafts the contract "Upkeep fix" when withContract is set, fixes items,
// and sets aside each entry of setAside.
func settleReturn(t *testing.T, withContract bool, items []int64, setAside ...settleSetAside) string {
	t.Helper()
	if items == nil {
		items = []int64{}
	}
	if setAside == nil {
		setAside = []settleSetAside{}
	}
	value := map[string]any{"status": "done", "items": items, "set_aside": setAside}
	if withContract {
		value["contract"] = map[string]any{"title": "Upkeep fix"}
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("encode return: %v", err)
	}
	return string(encoded)
}

// createSettleEpic creates the epic settleEpicID of repository as an accepted epic. An upkeep epic's slot is held while
// its epic has not ended, so the epic must exist for its slot to be held.
func createSettleEpic(t *testing.T, s *store.Store, repository string) {
	t.Helper()
	created := time.Unix(1_700_000_150, 0)
	if err := s.CreateEpic(t.Context(), store.EpicRow{
		ID: settleEpicID, Repository: repository, Title: "Synthetic upkeep epic", Phase: "accepted", Created: created,
		Changed: created,
	}); err != nil {
		t.Fatalf("CreateEpic %s: %v", settleEpicID, err)
	}
}

// TestUpkeepEpicEndSettlesItems_PassSettlesAndFreesSlot checks that the pass settles an upkeep epic whose epic has ended
// before it decides drafts: while the epic is live the repository's slot is held and no draft starts, and once the epic
// is released the pass closes its item and starts the draft its freed slot allows.
func TestUpkeepEpicEndSettlesItems_PassSettlesAndFreesSlot(t *testing.T) {
	ctx := t.Context()
	repo, base := draftRepo(t)
	s, path := openNoticeStore(t)
	auth := grantFor(t, s, repo)
	createLedger(t, s, repo)
	recordFailure(t, s, "TestAlpha", "gate-alpha", 1_700_000_100)
	alpha := itemIDs(t, s, repo)["TestAlpha"]
	createSettleEpic(t, s, repo)
	if err := s.RecordUpkeepEpic(
		ctx,
		settleEpicID,
		repo,
		auth.ID,
		[]int64{alpha},
		time.Unix(1_700_000_200, 0),
	); err != nil {
		t.Fatalf("RecordUpkeepEpic: %v", err)
	}
	recordFailure(t, s, "TestBeta", "gate-beta", 1_700_000_300)
	steps := &fakeSteps{}
	clk := &fakeClock{at: time.Unix(1_700_000_500, 0)}
	pass := newDraftPass(t, s, steps, &fakeEpics{base: base}, clk)

	pass.Once(ctx)
	if n := len(steps.started()); n != 0 {
		t.Fatalf("drafting steps started = %d while the upkeep epic holds the slot, want 0", n)
	}

	execRaw(t, path, `UPDATE epics SET phase = 'released' WHERE id = ?`, settleEpicID)
	clk.at = time.Unix(1_700_000_600, 0)
	pass.Once(ctx)

	closed, _, err := s.FailureItemOccurrences(ctx, alpha)
	if err != nil || closed.State != store.FailureClosed {
		t.Fatalf("item %d after its epic was released = %+v, %v, want closed", alpha, closed, err)
	}
	started := steps.started()
	if len(started) != 1 {
		t.Fatalf("drafting steps started = %d after the slot freed, want 1 over the open item", len(started))
	}
	if !strings.Contains(started[0].Prompt, "gate-beta") {
		t.Errorf("drafting step's prompt does not carry the open item TestBeta")
	}
}

// TestUpkeepEpicEndSettlesItems_DraftSetsAside checks that a drafting step's return stores each item it sets aside, with
// its reason, whether or not it returns a contract: the item it leaves out is set aside and the owner is sent a notice
// naming it and the reason, and the item it fixes becomes an upkeep epic's item.
func TestUpkeepEpicEndSettlesItems_DraftSetsAside(t *testing.T) {
	repo, base := draftRepo(t)
	s, _ := openNoticeStore(t)
	grantFor(t, s, repo)
	createLedger(t, s, repo)
	recordFailure(t, s, "TestAlpha", "gate-alpha", 1_700_000_100)
	recordFailure(t, s, "TestBeta", "gate-beta", 1_700_000_200)
	ids := itemIDs(t, s, repo)
	steps := &fakeSteps{}
	epics := &fakeEpics{base: base, epic: settleEpicID, records: s}
	clk := &fakeClock{at: time.Unix(1_700_000_500, 0)}
	pass := newDraftPass(t, s, steps, epics, clk)
	pass.Once(t.Context())
	started := steps.started()
	if len(started) != 1 {
		t.Fatalf("drafting steps started = %d, want 1", len(started))
	}
	const reason = "no change in this repository can make the sanitizer pass"
	check := started[0].ReturnCheck
	if lines := check(json.RawMessage(settleReturn(t, false, nil,
		settleSetAside{Item: ids["TestAlpha"], Reason: " "}))); len(lines) != 1 {
		t.Errorf("return check of a set aside with no reason = %q, want one line", lines)
	}
	if lines := check(json.RawMessage(settleReturn(t, false, []int64{ids["TestAlpha"]},
		settleSetAside{Item: ids["TestAlpha"], Reason: reason}))); len(lines) != 1 {
		t.Errorf("return check of an item both fixed and set aside = %q, want one line", lines)
	}

	steps.subscription(t, 0).Offer(endRow(started[0].ID, "done",
		settleReturn(t, true, []int64{ids["TestAlpha"]}, settleSetAside{Item: ids["TestBeta"], Reason: reason}), ""))
	pass.Wait()

	beta, _, err := s.FailureItemOccurrences(t.Context(), ids["TestBeta"])
	if err != nil || beta.State != store.FailureSetAside || beta.Words != reason {
		t.Fatalf("item TestBeta = %+v, %v; want set aside with the reason", beta, err)
	}
	alpha, _, err := s.FailureItemOccurrences(t.Context(), ids["TestAlpha"])
	if err != nil || alpha.State != store.FailureFixing {
		t.Fatalf("item TestAlpha = %+v, %v; want fixing in the epic the return made", alpha, err)
	}
	sets, err := s.SetAsideFailures(t.Context(), repo)
	if err != nil || len(sets) != 1 || sets[0].Reason != reason || sets[0].Step != started[0].ID {
		t.Fatalf("SetAsideFailures = %+v, %v; want TestBeta set aside by %s with the reason", sets, err, started[0].ID)
	}
	last, ok, err := s.LastUpkeepDraft(t.Context(), repo)
	if err != nil || !ok || last.Outcome != store.UpkeepDraftStarted {
		t.Fatalf("last draft = %+v, %v, %v; want outcome started", last, ok, err)
	}

	router := &fakeRouter{}
	notices := upkeep.NewNoticePass(upkeep.Config{Store: s, Router: router, Now: clk.now})
	notices.Once(t.Context())
	var told bool
	for _, n := range router.notices {
		desk, deskErr := n.Desk(t.Context())
		if deskErr != nil {
			t.Fatalf("desk notice: %v", deskErr)
		}
		if strings.Contains(desk.Body, reason) &&
			strings.Contains(desk.Body, fmt.Sprintf("failure item %d", ids["TestBeta"])) {
			told = true
		}
	}
	if !told {
		t.Fatalf("the owner was not sent a notice naming TestBeta and the reason, in %d notices", len(router.notices))
	}
}

// TestUpkeepEpicEndSettlesItems_LaterDraftSeesSetAsideAndTakesUp checks that a later drafting step is shown the set-aside
// item with the occurrences it gained since it was set aside, and that a return naming that item in items moves it to
// fixing.
func TestUpkeepEpicEndSettlesItems_LaterDraftSeesSetAsideAndTakesUp(t *testing.T) {
	repo, base := draftRepo(t)
	s, _ := openNoticeStore(t)
	grantFor(t, s, repo)
	createLedger(t, s, repo)
	recordFailure(t, s, "TestAlpha", "gate-alpha", 1_700_000_100)
	recordFailure(t, s, "TestBeta", "gate-beta", 1_700_000_200)
	ids := itemIDs(t, s, repo)
	steps := &fakeSteps{}
	epics := &fakeEpics{base: base, epic: settleEpicID, records: s}
	clk := &fakeClock{at: time.Unix(1_700_000_500, 0)}
	pass := newDraftPass(t, s, steps, epics, clk)
	pass.Once(t.Context())
	first := steps.started()
	if len(first) != 1 {
		t.Fatalf("drafting steps started = %d, want 1", len(first))
	}
	const reason = "the fixture it needs is not in this repository"
	steps.subscription(t, 0).Offer(endRow(first[0].ID, "done",
		settleReturn(t, false, nil, settleSetAside{Item: ids["TestBeta"], Reason: reason}), ""))
	pass.Wait()

	recordFailure(t, s, "TestBeta", "gate-beta-again", 1_700_000_550)
	clk.at = time.Unix(1_700_000_600, 0)
	pass.Once(t.Context())
	later := steps.started()
	if len(later) != 2 {
		t.Fatalf("drafting steps started = %d after the mark moved, want 2", len(later))
	}
	for _, want := range []string{fmt.Sprintf("### Item %d", ids["TestBeta"]), "key lines of gate-beta-again", reason} {
		if !strings.Contains(later[1].Prompt, want) {
			t.Errorf("later drafting step's prompt does not carry %q", want)
		}
	}
	if lines := later[1].ReturnCheck(
		json.RawMessage(settleReturn(t, true, []int64{ids["TestBeta"]})),
	); len(
		lines,
	) != 0 {
		t.Fatalf("return check refused taking the set-aside item up: %q", lines)
	}
	if lines := later[1].ReturnCheck(json.RawMessage(settleReturn(t, false, nil,
		settleSetAside{Item: ids["TestBeta"], Reason: "again"}))); len(lines) != 1 {
		t.Errorf("return check of a set-aside item set aside again = %q, want one line", lines)
	}

	steps.subscription(t, 1).Offer(endRow(later[1].ID, "done",
		settleReturn(t, true, []int64{ids["TestBeta"]}), ""))
	pass.Wait()

	beta, _, err := s.FailureItemOccurrences(t.Context(), ids["TestBeta"])
	if err != nil || beta.State != store.FailureFixing {
		t.Fatalf("item TestBeta after the return named it = %+v, %v; want fixing", beta, err)
	}
	if sets, err := s.SetAsideFailures(t.Context(), repo); err != nil || len(sets) != 0 {
		t.Fatalf("set-aside items after TestBeta was taken up = %+v, %v; want none", sets, err)
	}
	if starts := epics.upkeepStarts(); len(starts) != 1 || !slices.Equal(starts[0].Items, []int64{ids["TestBeta"]}) {
		t.Fatalf("upkeep epic starts = %+v, want one epic fixing TestBeta", starts)
	}
}

// TestUpkeepEpicEndSettlesItems_RecurrenceStartsNoDraft checks that an occurrence of a set-aside item starts no drafting
// step and sends no notice: the ledger mark does not move for it, so no draft starts at the mark a draft already ended
// at. An occurrence of the open item, which moves the mark, starts the next draft.
func TestUpkeepEpicEndSettlesItems_RecurrenceStartsNoDraft(t *testing.T) {
	ctx := t.Context()
	repo, base := draftRepo(t)
	s, _ := openNoticeStore(t)
	grantFor(t, s, repo)
	createLedger(t, s, repo)
	recordFailure(t, s, "TestAside", "gate-aside", 1_700_000_100)
	recordFailure(t, s, "TestOpen", "gate-open", 1_700_000_200)
	ids := itemIDs(t, s, repo)
	if err := s.SetAsideFailure(ctx, ids["TestAside"], "step-earlier", "not a ledger fix",
		time.Unix(1_700_000_300, 0)); err != nil {
		t.Fatalf("SetAsideFailure: %v", err)
	}
	steps := &fakeSteps{}
	clk := &fakeClock{at: time.Unix(1_700_000_400, 0)}
	pass := newDraftPass(t, s, steps, &fakeEpics{base: base}, clk)
	pass.Once(ctx)
	started := steps.started()
	if len(started) != 1 {
		t.Fatalf("drafting steps started = %d, want 1", len(started))
	}
	steps.subscription(t, 0).Offer(endRow(started[0].ID, "done", settleReturn(t, false, nil), ""))
	pass.Wait()
	untold, err := s.UpkeepNotices(ctx)
	if err != nil {
		t.Fatalf("UpkeepNotices: %v", err)
	}
	mark := fmt.Sprintf("%d:1", ids["TestOpen"])
	if got, err := s.UpkeepLedgerMark(ctx, repo); err != nil || got != mark {
		t.Fatalf("ledger mark = %q, %v; want %q", got, err, mark)
	}

	recordFailure(t, s, "TestAside", "gate-aside-again", 1_700_000_500)
	clk.at = time.Unix(1_700_000_600, 0)
	pass.Once(ctx)

	if got, err := s.UpkeepLedgerMark(ctx, repo); err != nil || got != mark {
		t.Fatalf("ledger mark after a set-aside occurrence = %q, %v; want %q", got, err, mark)
	}
	if n := len(steps.started()); n != 1 {
		t.Fatalf("drafting steps started = %d after a set-aside occurrence, want 1", n)
	}
	if after, err := s.UpkeepNotices(ctx); err != nil || len(after) != len(untold) {
		t.Fatalf(
			"untold notices after a set-aside occurrence = %d, %v; want the %d before",
			len(after),
			err,
			len(untold),
		)
	}

	recordFailure(t, s, "TestOpen", "gate-open-again", 1_700_000_610)
	pass.Once(ctx)
	if n := len(steps.started()); n != 2 {
		t.Fatalf("drafting steps started = %d after an open item's occurrence, want 2", n)
	}
}
