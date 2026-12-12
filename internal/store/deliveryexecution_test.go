package store

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

func executionChange(id string, after ...string) *v1.DeliveryChange {
	change := &v1.DeliveryChange{
		Id: id, Repository: "/work/" + id, Title: "Implement " + id, Base: "base-" + id, Host: "builder",
		Owns: []string{"R-" + id}, Target: "main",
	}
	change.Specification = fmt.Sprintf(`{"id":%q,"title":%q,"repository":%q,"requirements":[{"id":%q,"text":"Ready"}]}`,
		change.Id, change.Title, change.Repository, change.Owns[0])
	for _, predecessor := range after {
		change.After = append(change.After, &v1.DeliveryDependency{Change: predecessor, Reason: "Needs the interface"})
	}
	return change
}

func executionRows(t *testing.T, changes ...*v1.DeliveryChange) []ChangeRow {
	t.Helper()
	rows := make([]ChangeRow, 0, len(changes))
	for _, change := range changes {
		row := ChangeRow{
			ID: change.Id, Repository: change.Repository, Title: change.Title, Base: change.Base, Host: change.Host,
			Created: epicCreated(), Changed: epicCreated(), Phase: phaseAccepted,
		}
		row.Workflow.Name = change.GetWorkflow()
		if row.Workflow.Name == "" {
			row.Workflow.Name = DefaultWorkflowName
		}
		spec, err := DeliverySpecification(change)
		if err != nil {
			t.Fatal(err)
		}
		for _, requirement := range spec.GetRequirements() {
			row.Requirements = append(row.Requirements, RequirementOf(requirement))
		}
		rows = append(rows, row)
	}
	return rows
}

func executeGraph(t *testing.T, s *Store, before, plan *v1.DeliveryPlan, rows []ChangeRow) error {
	t.Helper()
	current := &v1.DeliveryRecord{Contract: "repo/agreement", State: "active", Plan: before, AcceptedPlan: 1}
	if before == nil {
		current.Plan, current.State, current.AcceptedPlan = plan, "proposed", 0
	}
	return s.writeDB(t.Context(), func(db sqlcgen.DBTX) error {
		return startDeliveryChanges(t.Context(), db, current, plan, rows, epicCreated())
	})
}

func executionHead(t *testing.T, s *Store, id, phase string) ChangeRow {
	t.Helper()
	row, err := s.Epic(t.Context(), id)
	if err != nil || row.Phase != phase {
		t.Fatalf("change %s: phase %q, want %q, err %v", id, row.Phase, phase, err)
	}
	return row
}

func TestDeliveryExecutionFanOutRestartAndReleaseOrder(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	file := filepath.Join(t.TempDir(), "execution.db")
	seedMigrated(t, file)
	s, err := Open(ctx, file, noSync())
	if err != nil {
		t.Fatal(err)
	}
	api, lib := executionChange("api"), executionChange("lib")
	web, app := executionChange("web", "api", "lib"), executionChange("app", "api")
	api.Number, api.ColourIndex = 3, 7
	plan := &v1.DeliveryPlan{Revision: 1, Changes: []*v1.DeliveryChange{web, api, app, lib}}
	if err = executeGraph(t, s, nil, plan, executionRows(t, lib, api, app, web)); err != nil {
		t.Fatal(err)
	}
	executionHead(t, s, "api", phaseAccepted)
	executionHead(t, s, "lib", phaseAccepted)
	executionHead(t, s, "web", PhaseHeld)
	executionHead(t, s, "app", PhaseHeld)
	if got, getErr := s.EpicMagnumOf(ctx, "api"); getErr != nil || got.Number != 3 || got.ColourIndex != 7 {
		t.Fatalf("change identity: %+v, %v", got, getErr)
	}
	if err = s.EndEpic(ctx, "api", phaseReleased, "Shipped API", nil, epicCreated()); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openWriterAt(t, file)
	held, err := s.HeldEpics(ctx)
	if err != nil || len(held) != 2 || held[0].ID != "app" || held[1].ID != "web" ||
		len(held[0].Predecessors) != 1 || len(held[1].Predecessors) != 2 ||
		held[0].Predecessors[0].Contract != "api" || held[0].Predecessors[0].EpicPhase != phaseReleased ||
		held[1].Predecessors[1].Contract != "lib" || held[1].Predecessors[1].EpicPhase != phaseAccepted {
		t.Fatalf("holds after restart: %+v, %v", held, err)
	}
	if err = s.StartHeldEpic(ctx, held[1], "early", "stale readiness", epicCreated()); err == nil {
		t.Fatal("started with one of two dependencies unshipped")
	}
	if err = s.StartHeldEpic(ctx, held[0], "new-head", "dependency shipped", epicCreated()); err != nil {
		t.Fatal(err)
	}
	if got := executionHead(t, s, "app", phaseAccepted); got.Base != "new-head" || got.StoredBase != "new-head" {
		t.Fatalf("held change started with base %q, stored %q", got.Base, got.StoredBase)
	}
	if err = s.EndEpic(ctx, "lib", phaseDone, "Library ready", nil, epicCreated()); err != nil {
		t.Fatal(err)
	}
	if err = s.StartHeldEpic(ctx, held[1], "final-head", "both shipped", epicCreated()); err != nil {
		t.Fatal(err)
	}
	if err = s.StartHeldEpic(ctx, held[1], "second-head", "duplicate", epicCreated()); !errors.Is(err, ErrNotHeld) {
		t.Fatalf("repeat start: %v, want ErrNotHeld", err)
	}
}

func TestDeliveryExecutionRecutRetainsHistoryAndWakesChangedHolds(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openEpicStore(t)
	api, app, stale := executionChange("api"), executionChange("app", "stale"), executionChange("stale", "api")
	plan := &v1.DeliveryPlan{Revision: 1, Changes: []*v1.DeliveryChange{api, app, stale}}
	if err := executeGraph(t, s, nil, plan, executionRows(t, api, app, stale)); err != nil {
		t.Fatal(err)
	}
	if err := s.PauseEpic(ctx, "app", Maker{By: MakerOwner}, epicCreated()); err != nil {
		t.Fatal(err)
	}
	if err := s.EndEpic(ctx, "api", phaseReleased, "Already shipped", nil, epicCreated()); err != nil {
		t.Fatal(err)
	}
	shipped := executionHead(t, s, "api", phaseReleased)
	next, app := executionChange("next", "api"), executionChange("app", "next")
	next.Specification = strings.ReplaceAll(next.Specification, next.Owns[0], stale.Owns[0])
	next.Owns = stale.Owns
	recut := &v1.DeliveryPlan{Revision: 2, Changes: []*v1.DeliveryChange{api, app, next}}
	if err := executeGraph(t, s, plan, recut, executionRows(t, next)); err != nil {
		t.Fatal(err)
	}
	if got := executionHead(
		t,
		s,
		"api",
		phaseReleased,
	); got.Revision != shipped.Revision ||
		!got.Landing.Equal(shipped.Landing) {
		t.Fatal("recut rewrote the released change")
	}
	if got := executionHead(t, s, "stale", PhaseClosedSuperseded); got.SupersededBy != "next" {
		t.Fatalf("replacement: %q, want next", got.SupersededBy)
	}
	executionHead(t, s, "next", phaseAccepted)
	if got := executionHead(t, s, "app", PhaseHeld); !got.Paused || got.PauseSource != "owner" {
		t.Fatal("recut lost the owner pause")
	}
	now := epicCreated().Add(time.Minute)
	if err := s.EndEpic(ctx, "next", phaseReleased, "Shipped", nil, now); err != nil {
		t.Fatal(err)
	}
	if err := s.StartHeldEpic(
		ctx,
		HeldEpic{ID: "app", Plan: recut.Revision},
		"early",
		"owner paused",
		now,
	); err == nil {
		t.Fatal("started paused change")
	}
	if err := s.ResumeEpic(ctx, "app", Maker{By: MakerOwner}, now); err != nil {
		t.Fatal(err)
	}
	held, err := s.HeldEpics(ctx)
	if err != nil || len(held) != 1 || len(held[0].Predecessors) != 1 || held[0].Predecessors[0].Contract != "next" {
		t.Fatalf("recut holds: %+v, %v", held, err)
	}
	var moved []string
	stop := s.ListenEpicsChanged(func(ids []string) { moved = append(moved, ids...) })
	defer stop()
	latest := &v1.DeliveryPlan{Revision: 3, Changes: []*v1.DeliveryChange{api, next, executionChange("app")}}
	if err = executeGraph(t, s, recut, latest, nil); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(moved, "app") {
		t.Fatalf("edge-only edit did not wake the held change: %v", moved)
	}
	if err = s.StartHeldEpic(
		ctx,
		held[0],
		"stale-base",
		"fetch raced the recut",
		now,
	); !errors.Is(
		err,
		ErrHoldChanged,
	) {
		t.Fatalf("stale fetch started against a different plan: %v", err)
	}
	held, err = s.HeldEpics(ctx)
	if err != nil || len(held) != 1 || len(held[0].Predecessors) != 0 {
		t.Fatalf("remaining holds: %+v, %v", held, err)
	}
}

func TestDeliveryExecutionRequiresRequestedWorkflow(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	change := executionChange("api")
	plan := &v1.DeliveryPlan{Revision: 1, Changes: []*v1.DeliveryChange{change}}
	for _, name := range []string{"", "integration"} {
		change.Workflow = name
		rows := executionRows(t, change)
		rows[0].Workflow.Name = "different"
		if err := executeGraph(t, s, nil, plan, rows); err == nil {
			t.Fatalf("prepared different workflow accepted for %q", name)
		}
	}
	if err := executeGraph(t, s, nil, plan, executionRows(t, change)); err != nil {
		t.Fatal(err)
	}
	if got := executionHead(t, s, "api", phaseAccepted); got.Workflow.Name != "integration" {
		t.Fatalf("workflow: %q", got.Workflow.Name)
	}
}

func TestDeliveryExecutionRollsBackMissingDuplicateForeignAndMismatchedRows(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	api, app := executionChange("api"), executionChange("app", "api")
	plan := &v1.DeliveryPlan{Revision: 1, Changes: []*v1.DeliveryChange{api, app}}
	bad := executionRows(t, api, app)
	bad[1].Requirements[0].ID = "not-the-authorized-requirement"
	claim, item := executionRows(t, api, app), executionRows(t, api, app)
	claim[0].Requirements[0].Text = "A different promise"
	item[1].Requirements[0].Item = runItem()
	for _, rows := range [][]ChangeRow{executionRows(t, api), executionRows(t, api, app, app), executionRows(t, api, app, executionChange("foreign")), bad, claim, item} {
		if err := executeGraph(t, s, nil, plan, rows); err == nil {
			t.Fatal("accepted invalid execution set")
		}
		if got, err := s.Epics(t.Context()); err != nil || len(got) != 0 {
			t.Fatalf("failed plan left executions: %+v, %v", got, err)
		}
	}
}
