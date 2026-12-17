package enginehost

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/store"
)

// notBeforeReason is the reason the tests' owner amendments give.
const notBeforeReason = "the item is read after release"

// notBeforeAt is the time the tests' amendments are stored at. The epic service reads the clock for each call itself,
// so notBeforeClock stores each amendment at this time instead, and the tests read it back.
func notBeforeAt() time.Time { return time.Unix(1700000600, 0) }

// notBeforeClock is the store as the epic service of these tests sees it: every call is the store's, except
// AmendEvidence, which stores the amendment at notBeforeAt.
type notBeforeClock struct {
	EpicCommands
}

// AmendEvidence stores the amendment at notBeforeAt, whatever time it is given.
func (c notBeforeClock) AmendEvidence(
	ctx context.Context, epic string, amend store.Amendment, maker store.Maker, _ time.Time,
) (store.EvidenceAmendment, error) {
	return c.EpicCommands.AmendEvidence(ctx, epic, amend, maker, notBeforeAt())
}

// notBeforeItem returns R1's item in the tests: epicTestItem, marked read after release when marked is set.
func notBeforeItem(marked bool) *v1.EvidenceItem {
	item := epicTestItem()
	item.AfterRelease = marked
	return item
}

// notBeforeAsked returns the item the owner asks R1 to hold in the tests: amendTestItem, marked read after release when
// marked is set, with its conclusion changed when conclusion is set. Its kind is the same either way.
func notBeforeAsked(marked, conclusion bool) *v1.EvidenceItem {
	item := amendTestItem()
	item.AfterRelease = marked
	if conclusion {
		item.Conclusion = "Synthetic sharpened conclusion."
	}
	return item
}

// notBeforeEpic creates the epic of the tests, with R1's item marked read after release when marked is set. It then
// moves the epic's stored base past its base, as a passed batch does, so an amendment that captures at the stored base
// would show it. The Epics service is served over the store as notBeforeClock. It returns the store, the client and
// the epic as created.
func notBeforeEpic(t *testing.T, marked bool) (*store.Store, enginev1connect.EpicsClient, *v1.StoredEpic) {
	t.Helper()
	st, path := openPlannerStore(t)
	client := newEpicsClient(t, startEpicServer(t, notBeforeClock{EpicCommands: st}))
	req := fullEpicRequest(stepGitTestRepo(t), epicServiceID)
	req.Contract.Requirements[0].Item.AfterRelease = marked
	created := createEpicOK(t, st, client, req)
	execStoreFile(t, path, `UPDATE epics SET stored_base = $1 WHERE id = $2`, "stored-2", epicServiceID)
	return st, client, created
}

// notBeforeAmend asks, as the owner, for R1 to hold item, and returns the amendment the reply carries.
func notBeforeAmend(t *testing.T, client enginev1connect.EpicsClient, item *v1.EvidenceItem) *v1.EpicAmendment {
	t.Helper()
	amended, err := client.AmendEvidence(t.Context(), connect.NewRequest(&v1.AmendEvidenceRequest{
		Id: epicServiceID, Requirement: "R1", Item: item, Reason: notBeforeReason,
	}))
	if err != nil {
		t.Fatalf("AmendEvidence: %v", err)
	}
	return amended.Msg.GetAmendment()
}

// notBeforeWant returns the first amendment of R1 in the tests, the owner's, from prior to item, in state, stored at
// notBeforeAt and settled at settled, which is 0 while it checks.
func notBeforeWant(
	created *v1.StoredEpic, prior, item *v1.EvidenceItem, state string, settled int64,
) *v1.EpicAmendment {
	return &v1.EpicAmendment{
		Seq: 1, Requirement: "R1", Amender: store.AmenderOwner, PriorItem: prior, Item: item,
		Reason: notBeforeReason, Base: created.GetContract().GetBase(), State: state,
		RedRun:  store.AmendmentWorkID(epicServiceID, 1, store.AmendmentRed, 0),
		Created: notBeforeAt().Unix(), Settled: settled,
	}
}

// notBeforeWantHolds fails the test unless the epic read back through client holds item as R1's.
func notBeforeWantHolds(t *testing.T, client enginev1connect.EpicsClient, item *v1.EvidenceItem) {
	t.Helper()
	got := getEpicOK(t, client).GetContract().GetRequirements()[0].GetItem()
	if !proto.Equal(got, item) {
		t.Fatalf("R1 item = %v, want %v", got, item)
	}
}

// notBeforeWantNoRuns fails the test unless the epic stores no evidence run, red or green.
func notBeforeWantNoRuns(t *testing.T, st *store.Store) {
	t.Helper()
	runs, err := st.EvidenceRuns(t.Context(), epicServiceID)
	if err != nil {
		t.Fatalf("EvidenceRuns: %v", err)
	}
	if len(runs) != 0 {
		t.Fatalf("%d evidence runs stored, want none", len(runs))
	}
}

// notBeforeAppliedAtOnce asks for item, which is marked read after release, for R1 of an epic that has not landed. The
// amendment is applied in its reply, with no red or green run stored and no capture at the moved stored base, and R1
// holds item, which the after-release check reads.
func notBeforeAppliedAtOnce(t *testing.T, item *v1.EvidenceItem) {
	t.Helper()
	st, client, created := notBeforeEpic(t, true)
	got := notBeforeAmend(t, client, item)
	want := notBeforeWant(created, notBeforeItem(true), item, store.AmendmentApplied, notBeforeAt().Unix())
	if !proto.Equal(got, want) {
		t.Fatalf("amendment = %v, want %v", got, want)
	}
	notBeforeWantNoRuns(t, st)
	notBeforeWantHolds(t, client, item)
}

// TestAfterReleaseNotBeforeAmendChangedConclusionAppliesAtOnce: the owner changes the conclusion of R1, marked read
// after release, on an epic that has not landed. The change applies at once, with no run stored.
func TestAfterReleaseNotBeforeAmendChangedConclusionAppliesAtOnce(t *testing.T) {
	t.Parallel()
	notBeforeAppliedAtOnce(t, notBeforeAsked(true, true))
}

// TestAfterReleaseNotBeforeAmendKeptConclusionAppliesAtOnce: the owner changes how R1, marked read after release, is
// shown and keeps its conclusion, on an epic that has not landed. That applies at once too, with no run stored.
func TestAfterReleaseNotBeforeAmendKeptConclusionAppliesAtOnce(t *testing.T) {
	t.Parallel()
	notBeforeAppliedAtOnce(t, notBeforeAsked(true, false))
}

// TestAfterReleaseNotBeforeAmendUnmarkedItemChecks: the owner changes the conclusion of R1, not marked read after
// release. The amendment goes to checking with its red run, and R1 keeps its item until that run settles it.
func TestAfterReleaseNotBeforeAmendUnmarkedItemChecks(t *testing.T) {
	t.Parallel()
	_, client, created := notBeforeEpic(t, false)
	item := notBeforeAsked(false, true)
	got := notBeforeAmend(t, client, item)
	want := notBeforeWant(created, notBeforeItem(false), item, store.AmendmentChecking, 0)
	if !proto.Equal(got, want) {
		t.Fatalf("amendment = %v, want %v", got, want)
	}
	notBeforeWantHolds(t, client, notBeforeItem(false))
}

// TestAfterReleaseNotBeforeAmendAfterLandingChecks: the epic has landed, and the owner changes the conclusion of R1,
// marked read after release. The amendment goes to checking with its red run, as it does for any change of conclusion,
// and R1 keeps its item until that run settles it.
func TestAfterReleaseNotBeforeAmendAfterLandingChecks(t *testing.T) {
	t.Parallel()
	st, client, created := notBeforeEpic(t, true)
	if err := st.SetEpicLanding(t.Context(), epicServiceID, time.Unix(1700000500, 0)); err != nil {
		t.Fatalf("SetEpicLanding: %v", err)
	}
	item := notBeforeAsked(true, true)
	got := notBeforeAmend(t, client, item)
	want := notBeforeWant(created, notBeforeItem(true), item, store.AmendmentChecking, 0)
	if !proto.Equal(got, want) {
		t.Fatalf("amendment = %v, want %v", got, want)
	}
	notBeforeWantHolds(t, client, notBeforeItem(true))
}
