package interpret

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

const deliveryConsumerRepo = "/work/consumer"

func deliveryHoldWorld(t *testing.T) *store.Store {
	t.Helper()
	s := openRunStore(t)
	plan := &v1.DeliveryPlan{}
	ids := []string{heldStartPredecessor, heldStartEpic}
	rows := make([]store.ChangeRow, 0, len(ids))
	for index, id := range ids {
		requirement := fmt.Sprintf("R%d", index+1)
		repo := runRepo
		if id == heldStartEpic {
			repo = deliveryConsumerRepo
		}
		plan.Changes = append(plan.Changes, &v1.DeliveryChange{
			Id:         id,
			Title:      id,
			Repository: repo,
			Base:       runBase,
			Target:     "main",
			Workflow:   planBuildPin().Name,
			Owns:       []string{requirement},
			Reason:     "Ships independently",
			Specification: fmt.Sprintf(
				`{"id":%q,"title":%q,"repository":%q,"requirements":[{"id":%q,"text":"Ready"}]}`,
				id,
				id,
				repo,
				requirement,
			),
		})
		rows = append(rows, store.ChangeRow{
			ID:           id,
			Repository:   repo,
			Title:        id,
			Base:         runBase,
			Phase:        runPhase,
			Steerer:      heldStartWriter,
			Created:      runClock(),
			Changed:      runClock(),
			Workflow:     planBuildPin(),
			Requirements: []store.ChangeRequirement{{ID: requirement, Text: "Ready"}},
		})
	}
	plan.Changes[1].After = []*v1.DeliveryDependency{{Change: heldStartPredecessor, Reason: "Imports the interface"}}
	beginDelivery(t, s, `[{"id":"R1","text":"Interface"},{"id":"R2","text":"Consumer"}]`, plan, rows)
	return s
}

// beginDelivery proposes an agreement of requirements, plans it, and accepts the plan with rows as its prepared Changes.
func beginDelivery(
	t *testing.T, s *store.Store, requirements string, plan *v1.DeliveryPlan, rows []store.ChangeRow,
) {
	t.Helper()
	ctx := t.Context()
	if err := s.ApplyEngine(
		ctx,
		[]store.EngineOp{store.EngineAdd{ID: heldStartWriter, Dir: runRepo, State: "idle"}},
		runClock(),
	); err != nil {
		t.Fatal(err)
	}
	const contract = "orrery-3c4d5e6/combined"
	if err := s.ProposeContract(ctx, contract, store.ContractVersion{
		Title: "End to end", Repository: runRepo, Body: `{"id":"` + contract + `","requirements":` + requirements + `}`,
		Writer: heldStartWriter, At: runClock().Unix(),
	}); err != nil {
		t.Fatal(err)
	}
	request := &v1.DeliveryDecideRequest{
		Contract: contract,
		Version:  1,
		Action:   "plan",
		Reason:   "Interface first",
		Proposed: plan,
	}
	if _, err := s.DecideDelivery(
		ctx,
		request,
		"director",
		heldStartWriter,
		runClock(),
		nil,
		nil,
	); err != nil {
		t.Fatal(err)
	}
	begin := &v1.DeliveryDecideRequest{
		Contract: contract,
		Version:  1,
		Plan:     1,
		Action:   "begin",
		Reason:   "Build as drawn",
	}
	if _, err := s.DecideDelivery(
		ctx,
		begin,
		"owner",
		"",
		runClock(),
		rows,
		func(context.Context, string, []string) (store.AcceptedOpen, error) { return store.AcceptedOpen{}, nil },
	); err != nil {
		t.Fatal(err)
	}
}

func TestDeliveryCrossRepositoryHoldFetchesConsumerHead(t *testing.T) {
	t.Parallel()
	s := deliveryHoldWorld(t)
	heldStartRelease(t, s, heldStartPredecessor)
	runner := New(Config{
		Store: s, Now: runClock,
		OriginHead: func(_ context.Context, _ hostexec.Host, repo string) (string, error) {
			if repo != deliveryConsumerRepo {
				return "", fmt.Errorf("fetched %s instead of consumer", repo)
			}
			return heldStartCommit, nil
		},
	})
	held, err := s.HeldEpics(t.Context())
	if err != nil || len(held) != 1 || !startsHeld(held[0]) {
		t.Fatalf("consumer not ready: %v, %v", held, err)
	}
	if err = runner.startHeldEpic(t.Context(), held[0]); err != nil {
		t.Fatal(err)
	}
	if row := heldStartEpicRow(t, s); row.Base != heldStartCommit || row.Repository != deliveryConsumerRepo {
		t.Fatalf("started at %s in %s", row.Base, row.Repository)
	}
}

func TestDeliveryHeldChangeStartsAtFreshHeadOnlyAfterShipmentAndResume(t *testing.T) {
	t.Parallel()
	s := deliveryHoldWorld(t)
	origin := &heldOrigin{commit: heldStartCommit}
	run := startHeldRun(t, s, origin, make(chan time.Time))
	defer run.stop()
	if got := heldStartEpicRow(t, s); got.Phase != store.PhaseHeld || origin.fetches.Load() != 0 {
		t.Fatal("consumer ran before its dependency shipped")
	}
	if err := s.PauseEpic(t.Context(), heldStartEpic, store.Maker{By: store.MakerOwner}, runClock()); err != nil {
		t.Fatal(err)
	}
	heldStartRelease(t, s, heldStartPredecessor)
	run.pass()
	if got := heldStartEpicRow(t, s); got.Phase != store.PhaseHeld || !got.Paused || origin.fetches.Load() != 0 {
		t.Fatal("shipment bypassed owner pause")
	}
	if err := s.ResumeEpic(t.Context(), heldStartEpic, store.Maker{By: store.MakerOwner}, runClock()); err != nil {
		t.Fatal(err)
	}
	run.pass()
	run.pass()
	if got := heldStartEpicRow(
		t,
		s,
	); got.Base != heldStartCommit || origin.fetches.Load() != 1 ||
		!heldStartPlanRunning(t, s, got.ID) {
		t.Fatalf("resumed consumer base %s, phase %s, fetches %d", got.Base, got.Phase, origin.fetches.Load())
	}
}

func TestDeliveryHeldFetchFailureWakesDirectorAcrossRunnerRestart(t *testing.T) {
	t.Parallel()
	s := deliveryHoldWorld(t)
	heldStartRelease(t, s, heldStartPredecessor)
	ctx := t.Context()
	failure := errors.New("cannot fetch the consumer repository")
	for range 2 {
		runner := New(Config{Store: s, Now: runClock})
		held, err := s.HeldEpics(ctx)
		if err != nil || len(held) != 1 {
			t.Fatalf("waiting consumer: %v, %v", held, err)
		}
		runner.heldStartFailed(ctx, held[0], failure)
		runner.heldStartFailed(ctx, held[0], failure)
	}
	tells, err := s.DesignEvents(ctx)
	if err != nil || len(tells) != 1 || tells[0].Recipient.ID != heldStartWriter ||
		tells[0].Line.Maker != store.LogMakerOrreryd ||
		len(tells[0].Line.IDs) != 2 ||
		tells[0].Line.IDs[1] != heldStartEpic ||
		!strings.Contains(tells[0].Line.Words, failure.Error()) ||
		!strings.Contains(tells[0].Line.Words, "plan_get") {
		t.Fatalf("fetch failure routing: %v, %v", tells, err)
	}
	if got := heldStartTells(t, s); len(got) != 0 {
		t.Fatalf("fetch failure also reached owner: %v", got)
	}
}

func TestDeliveryStoppedDependencyWakesDirectorOnceWithoutStartOverride(t *testing.T) {
	t.Parallel()
	s := deliveryHoldWorld(t)
	if _, err := s.CloseEpic(
		t.Context(),
		heldStartPredecessor,
		"abandoned",
		"",
		store.CloserOwner,
		store.Maker{By: store.MakerOwner},
		runClock(),
	); err != nil {
		t.Fatal(err)
	}
	origin := &heldOrigin{commit: heldStartCommit}
	for range 2 {
		run := startHeldRun(t, s, origin, make(chan time.Time))
		run.pass()
		run.stop()
	}
	if got := heldStartEpicRow(
		t,
		s,
	); got.Phase != store.PhaseHeld || len(got.Questions) != 0 ||
		origin.fetches.Load() != 0 {
		t.Fatalf("stopped predecessor led to phase %s, questions %v", got.Phase, got.Questions)
	}
	tells, err := s.DesignEvents(t.Context())
	if err != nil || len(tells) != 1 || tells[0].Recipient.ID != heldStartWriter ||
		tells[0].Line.Maker != store.LogMakerOrreryd ||
		len(tells[0].Line.IDs) != 2 ||
		tells[0].Line.IDs[1] != heldStartEpic ||
		!strings.Contains(tells[0].Line.Words, heldStartPredecessor) ||
		!strings.Contains(tells[0].Line.Words, "plan_get") {
		t.Fatalf("stopped dependency should wake the Director exactly once: %+v, %v", tells, err)
	}
}
