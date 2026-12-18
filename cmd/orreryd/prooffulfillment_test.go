package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

func (f *activationPlacement) suffix(work proof.RunWork) string {
	if f.sources == nil {
		return ""
	}
	return "-" + work.WardenRequest
}

type fulfillmentSource struct{ two bool }

func (f fulfillmentSource) ReadProofBlob(
	context.Context,
	string,
	string,
	string,
	string,
) (string, []byte, bool, error) {
	body := `version=1
[[recipes]]
id="lint"
directory="."
argv=["./lint"]
members=[{id="whole-lint",selector="lint"}]
[[obligations]]
id="whole-lint"
recipe="lint"
scope={required=true,phases=["check"]}
witnesses=[{id="whole-lint",member="whole-lint",assertion="lint"}]
`
	if f.two {
		body += strings.ReplaceAll(strings.TrimPrefix(body, "version=1\n"), "lint", "format")
	}
	return strings.Repeat("c", 40), []byte(body), true, nil
}

type deliveryCase struct {
	st        *store.Store
	owner     store.ChangeRow
	peer      string
	placement *activationPlacement
	restart   func()
	collector *fulfillmentCollector
	ship      func(string, int64, string)
	inputs    func(string) []*v1.ProofRecord_Input
	stages    *productionStages
}

func newDeliveryCase(t *testing.T, retained, twoClaims bool) *deliveryCase {
	t.Helper()
	st, getenv := openLimitStore(t)
	host := &sessionHost{intervals: heldClock{at: routingNow()}}
	host.installProofStages(st, nil, getenv)
	ctx := t.Context()
	p := host.proofStages
	pin, err := proof.Resolve(
		ctx,
		fulfillmentSource{two: retained},
		proof.ResolveRequest{
			Repository: t.TempDir(),
			Host:       noticesWiringHost,
			Base:       strings.Repeat("a", 40),
			Authority:  "reviewed",
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	stages, err := proof.PinStages(
		pin,
		"stage-object",
		[]byte("version=1\n[[bindings]]\nstage='fulfillment'\nscope={required=true,phases=['check']}\n"),
	)
	if err != nil {
		t.Fatal(err)
	}
	const peer = "test-1234567/peer"
	ownerStages := stages
	if retained {
		ownerStages = nil
	}
	owner := activationWithPeerPolicy(t, p, pin, ownerStages, stages, nil, twoClaims, peer)
	f := &activationPlacement{productionStages: p, finish: true, failAssertion: !retained}
	restart := func() {
		runs := enginehost.NewProofCoordinator(st, host.captures, p.check, f, f)
		runs.Services.Executor = f
		host.proofRuns = runs
		p.driver = enginehost.ProofStageDriver{StageService: f, Runs: runs}
	}
	restart()
	collector := host.subscribeProofFlow(st, func([]string) {})
	t.Cleanup(host.stopFlowWake)
	ship := func(id string, attempt int64, revision string) {
		tag := fmt.Sprintf("v1.0.%d", attempt)
		if err := st.RecordRelease(
			ctx,
			id,
			store.ReleaseRun{
				Attempt:  attempt,
				Part:     store.ReleasePartStep,
				Head:     "before-tag",
				Passed:   true,
				Tag:      tag,
				Evidence: "tag " + tag + " on origin peels to " + revision,
				At:       routingNow(),
			},
		); err != nil {
			t.Fatal(err)
		}
		if err := st.EndEpic(ctx, id, "released", "shipped", nil, routingNow()); err != nil {
			t.Fatal(err)
		}
	}
	inputs := func(rev string) []*v1.ProofRecord_Input {
		return []*v1.ProofRecord_Input{
			{
				Name:       owner.ID,
				Identity:   "consumer",
				State:      v1.ProofRecord_OUTCOME_SUCCEEDED,
				Sha256:     pin.SHA256,
				Provenance: "measured checkout",
			},
			{
				Name:       peer,
				Identity:   rev,
				State:      v1.ProofRecord_OUTCOME_SUCCEEDED,
				Sha256:     pin.SHA256,
				Provenance: "measured checkout",
			},
		}
	}
	return &deliveryCase{
		st:        st,
		owner:     owner,
		peer:      peer,
		placement: f,
		restart:   restart,
		collector: collector,
		ship:      ship,
		inputs:    inputs,
		stages:    p,
	}
}

func TestProductionFulfillmentProof(t *testing.T) {
	t.Run("same daemon", func(t *testing.T) { exerciseFulfillment(t, false) })
	t.Run("restarted", func(t *testing.T) { exerciseFulfillment(t, true) })
}

func exerciseFulfillment(t *testing.T, reboot bool) {
	t.Helper()
	ctx := t.Context()
	var err error
	fixture := newDeliveryCase(t, false, false)
	st, owner, peer := fixture.st, fixture.owner, fixture.peer
	f, collector, p := fixture.placement, fixture.collector, fixture.stages
	restart, ship, inputs := fixture.restart, fixture.ship, fixture.inputs
	ship(owner.ID, 1, "consumer")
	if err = collector.collect(ctx); err != nil || f.launches != 0 {
		t.Fatalf("early collection %d: %v", f.launches, err)
	}
	select {
	case <-collector.wake:
	default:
	}
	ship(peer, 1, "broken")
	select {
	case <-collector.wake:
	default:
		t.Fatal("missing committed shipment wake")
	}
	collect := func(want int) {
		t.Helper()
		if err := collector.collect(ctx); err != nil || f.launches != want {
			t.Fatalf("collection launches=%d want=%d: %v", f.launches, want, err)
		}
	}
	verify := func(revision, verdict string) []string {
		t.Helper()
		d, err := st.Delivery(ctx, &v1.DeliveryGetRequest{Change: owner.ID})
		if err != nil {
			t.Fatal(err)
		}
		r := d.Requirements[0]
		seen := map[string]string{}
		for _, item := range r.Evidence {
			if item.Applicable && item.Phase == "interaction" && item.Verdict == verdict &&
				strings.Contains(item.Reason, "assertion") {
				seen[item.Change] = item.Run
			}
		}
		if d.Plan.Changes[1].ReleasedRevision != revision || seen[owner.ID] == "" || seen[peer] == "" ||
			seen[owner.ID] == seen[peer] {
			t.Fatalf("missing reviewed %s interaction: %v", verdict, r)
		}
		t.Logf("%s interaction %s owner run %s contributor run %s", revision, verdict, seen[owner.ID], seen[peer])
		return []string{seen[owner.ID], seen[peer]}
	}
	f.sources = inputs("broken")
	f.interruptReview = true
	if err = collector.collect(ctx); !errors.Is(err, proof.ErrUnavailable) || f.launches != 2 {
		t.Fatalf("interrupted review launches=%d: %v", f.launches, err)
	}
	unreviewed, err := st.Delivery(ctx, &v1.DeliveryGetRequest{Change: owner.ID})
	if err != nil {
		t.Fatal(err)
	}
	var pending int
	for _, item := range unreviewed.Requirements[0].Evidence {
		if item.Applicable && item.Phase == "interaction" && item.Verdict == "undetermined" {
			pending++
		}
	}
	if pending != 2 {
		t.Fatalf("awaiting reviews: %v", unreviewed.Requirements)
	}
	f.interruptReview = false
	if reboot {
		restart()
		collector = newFulfillmentCollector(p)
	}
	collect(2)
	t.Log("resumed pending owner and contributor reviews without crediting physical exits")
	failedRuns := verify("broken", "fails")
	collect(2)
	restart()
	collector = newFulfillmentCollector(p)
	collect(2)
	t.Log("duplicate wake and restart retained both failed runs without relaunch")
	judgeInteraction(t, st, owner.ID, failedRuns, "fails", "needs_work")
	collect(2)
	f.failAssertion = false
	f.sources = inputs("corrected")
	ship(peer, 2, "corrected")
	collect(4)
	verify("corrected", "holds")
	// A changed measured source must invalidate even the same released vector.
	f.sources[1].Provenance = "fresh checkout"
	if reboot {
		restart()
		collector = newFulfillmentCollector(p)
	}
	collect(4)
	select {
	case <-collector.wake:
		collect(6)
	default:
		t.Fatal("stale measured inputs did not request fresh collection")
	}
	freshRuns := verify("corrected", "holds")
	judgeInteraction(t, st, owner.ID, freshRuns, "holds", "fulfilled")
	t.Log("rejected changed measured inputs and executed fresh observations")
}

func TestProductionRetainedFulfillment(t *testing.T) {
	ctx := t.Context()
	var err error
	fixture := newDeliveryCase(t, true, false)
	st, owner, peer := fixture.st, fixture.owner, fixture.peer
	f, collector, p := fixture.placement, fixture.collector, fixture.stages
	restart, ship, inputs := fixture.restart, fixture.ship, fixture.inputs
	f.sources = inputs("producer")
	ship(owner.ID, 1, "consumer")
	if err = st.RecordRelease(
		ctx,
		owner.ID,
		store.ReleaseRun{
			Attempt:  1,
			Position: 1,
			Part:     store.ReleasePartAfterRelease,
			Step:     "R1",
			Head:     "consumer",
			Passed:   true,
			Evidence: "retained release assertion",
			Reason:   "consumer read producer",
			At:       routingNow(),
		},
	); err != nil {
		t.Fatal(err)
	}
	ship(peer, 1, "producer")
	if err = collector.collect(ctx); err != nil || f.launches != 2 {
		t.Fatalf("mixed launches %d: %v", f.launches, err)
	}
	read := func() *v1.DeliveryRecord {
		d, err := st.Delivery(ctx, &v1.DeliveryGetRequest{Change: owner.ID})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	d := read()
	var measured []string
	for _, item := range d.Requirements[0].Evidence {
		if item.Applicable && item.Phase == "interaction" && item.Change == peer && item.Verdict == "holds" {
			measured = append(measured, item.Run)
		}
	}
	if len(measured) != 2 || d.Plan.Changes[0].ReleasedRevision != "consumer" {
		t.Fatalf("missing mixed interaction %v", d.Requirements)
	}
	judgeInteraction(t, st, owner.ID, measured, "holds", "refused")
	restart()
	collector = newFulfillmentCollector(p)
	if err = collector.collect(ctx); err != nil || f.launches != 2 {
		t.Fatalf("recovery launches %d: %v", f.launches, err)
	}
	var retained string
	for _, item := range read().Requirements[0].Evidence {
		if item.Applicable && item.Change == owner.ID && item.Phase == store.ReleasePartAfterRelease {
			retained = item.Run
		}
	}
	if retained == "" {
		t.Fatal("missing retained result")
	}
	judgeInteraction(t, st, owner.ID, []string{retained}, "holds", "refused")
	for _, run := range measured {
		judgeInteraction(t, st, owner.ID, []string{retained, run}, "holds", "refused")
	}
	judgeInteraction(t, st, owner.ID, append([]string{retained}, measured...), "holds", "fulfilled")
}

func judgeInteraction(t *testing.T, st *store.Store, change string, runs []string, verdict, state string) {
	t.Helper()
	ctx := t.Context()
	d, err := st.Delivery(ctx, &v1.DeliveryGetRequest{Change: change})
	if err != nil {
		t.Fatal(err)
	}
	req := &v1.DeliveryDecideRequest{
		Contract: d.Contract,
		Version:  d.Version,
		Plan:     d.Plan.Revision,
		Snapshot: d.Snapshot,
		Action:   "judge",
		Reason:   "Combined release review",
		Verdicts: []*v1.DeliveryVerdict{
			{Requirement: "R1", Verdict: verdict, Runs: runs, Reason: "Checked both receiver assertions"},
		},
	}
	result, err := st.DecideDelivery(
		ctx,
		req,
		"judge",
		"proof-writer",
		routingNow(),
		nil,
		func(context.Context, string, []string) (store.AcceptedOpen, error) { return store.AcceptedOpen{}, nil },
	)
	if state == "refused" {
		if err == nil || !strings.Contains(err.Error(), "cite current supporting evidence") {
			t.Fatalf("missing contribution: %v", err)
		}
		t.Logf("refused incomplete citations: %v", err)
		return
	}
	if err != nil || result.GetState() != state {
		t.Fatalf("judge %s: %s %v", verdict, result.GetState(), err)
	}
	t.Logf("Director cited both receivers, delivery %s", state)
}

func TestProductionFulfillmentInventory(t *testing.T) {
	ctx := t.Context()
	fixture := newDeliveryCase(t, false, true)
	f := fixture.placement
	f.failAssertion, f.failRequirement = false, "R2"
	f.sources = fixture.inputs("producer")
	fixture.ship(fixture.owner.ID, 1, "consumer")
	fixture.ship(fixture.peer, 1, "producer")
	ids, err := fixture.st.PendingFulfillments(ctx, "other-change")
	if err != nil || len(ids) != 0 {
		t.Fatalf("unrelated wake found %v: %v", ids, err)
	}
	fixture.collector.signal(fixture.owner.ID)
	fixture.collector.signal(fixture.peer)
	changes := <-fixture.collector.wake
	if !changes[fixture.owner.ID] || !changes[fixture.peer] {
		t.Fatal("lost shipment", changes)
	}
	var inventories int
	fixture.stages.driver.Inventory = func() proof.StageDiscovery {
		inventories++
		return f
	}
	for _, pass := range []string{"initial", "settled"} {
		inventories = 0
		if err := fixture.collector.collect(ctx, fixture.peer); err != nil {
			t.Fatal(err)
		}
		fixture.verifyClaims(t, pass)
		t.Logf("%s: %d inventories, %d launches, %d selections", pass, inventories, f.launches, f.decisions)
		if inventories != 2 || f.launches != 4 || f.decisions != 4 {
			t.Errorf("%s: want one inventory per Change, separate judgments, no settled redrive", pass)
		}
	}

	// Only the contributor's second claim measures a different external input.
	f.changedChange = fixture.peer
	if err := fixture.collector.collect(ctx, fixture.peer); err != nil || f.launches != 4 {
		t.Fatalf("retire stale receiver: %v, launches %d", err, f.launches)
	}
	select {
	case <-fixture.collector.wake:
	default:
		t.Fatal("no wake for changed measurement")
	}
	if err := fixture.collector.collect(ctx, fixture.peer); err != nil || f.launches != 5 || f.decisions != 5 {
		t.Fatalf("want one replacement: %v, launches %d, selections %d", err, f.launches, f.decisions)
	}
	fixture.verifyClaims(t, "replaced")
}

func (fixture *deliveryCase) verifyClaims(t *testing.T, pass string) {
	t.Helper()
	ctx := t.Context()
	d, err := fixture.st.Delivery(ctx, &v1.DeliveryGetRequest{Change: fixture.owner.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Requirements) != 2 {
		t.Fatal("missing requirements")
	}
	for _, claim := range d.Requirements {
		want := map[string]string{"R1": "holds", "R2": "fails"}[claim.Id]
		got := map[string]string{}
		for _, item := range claim.Evidence {
			if item.Applicable && item.Phase == "interaction" && item.Verdict == want {
				got[item.Change] = item.Run
			}
		}
		if got[fixture.owner.ID] == "" || got[fixture.peer] == "" {
			t.Fatalf("%s: missing %s reviews for %s: %v", pass, want, claim.Id, got)
		}
	}
}
