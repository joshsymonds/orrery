package store

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

// reservedStageRun reserves one stage run for the fixture's activation and returns the authority that holds it.
func reservedStageRun(t *testing.T) (traceFixture, proof.StageKey, proof.ActivationSpec) {
	t.Helper()
	ctx := t.Context()
	f, auth, spec, binding := stageFixture(t)
	proofExec(t, f.store, "INSERT INTO epic_task_contributes VALUES ($1,1,1,'R7')", spec.Change)
	key, err := f.store.PrepareStage(ctx, auth, spec, binding)
	if err != nil {
		t.Fatal(err)
	}
	auth.Access.Stage, auth.Isolation = key, spec.Repository
	receiver := &proofConsumer{
		Scope:       f.scope,
		Task:        spec.Task,
		TaskVersion: 1,
		TaskTry:     1,
		Slot:        proto.Uint32(0),
		Requirement: "R7",
		Obligation:  "manual",
		Expectation: "links",
		Phase:       "green",
		ConsumerId:  key.Key(),
	}
	recipe := f.pin.Effective.Recipes[0]
	m := &v1.ProofRecord_Manifest{Recipe: recipe.ID, Directory: recipe.Directory, Argv: recipe.Argv,
		DeclarationSha256: f.pin.SHA256, Tree: "tree", Digest: "resolved",
		Coverage: &v1.ProofRecord_Coverage{Members: []string{"docs"}}}
	manifest := f.node("manifest")
	manifest.Payload = &v1.ProofRecord_Manifest_{Manifest: m}
	ex := &v1.ProofRecord_Execution{
		ManifestId: manifest.Id,
		Consumers:  []*proofConsumer{receiver},
		Members:    []string{"docs"},
		Generation: 1,
	}
	request := f.node("request")
	request.RequestId = request.Id
	request.Payload = &v1.ProofRecord_Request_{Request: &v1.ProofRecord_Request{
		Receiver: receiver, Operation: &v1.ProofRecord_Request_Execution{Execution: ex}}}
	event := proof.RunEvent{Authority: auth, Write: f.submission("reserve", 0, manifest, request)}
	set := proof.MemberSet{RequestID: request.Id, Execution: ex, Inputs: proof.ResolvedInputs{
		InputRequest: proof.InputRequest{Receiver: receiver, Requested: m}, Actual: m}}
	res, err := (&ProofRunStore{Ledger: f.store}).ReserveOrJoin(ctx, event, set)
	if err != nil || !res.Created {
		t.Fatalf("stage reservation %+v: %v", res, err)
	}
	return f, key, spec
}

// authorityIDs names each authority by the fields that decide what a resume or retirement does with it.
func authorityIDs(list []proof.RunAuthority) []string {
	ids := make([]string, 0, len(list))
	for _, a := range list {
		ids = append(ids, fmt.Sprintf("%s|%s|%s|%s|%t|%t",
			a.Access.Stage.Key(), a.Isolation, a.Access.Principal.ID, a.FreshnessID, a.Fresh, a.Independent))
	}
	slices.Sort(ids)
	return ids
}

func ofActivation(list []proof.RunAuthority, activation proof.Activation) []proof.RunAuthority {
	var out []proof.RunAuthority
	for _, a := range list {
		if a.Access.Stage.Activation.Key() == activation.Key() {
			out = append(out, a)
		}
	}
	return out
}

func TestStageRunAuthoritiesScoped(t *testing.T) {
	t.Run("parity with the sweep", func(t *testing.T) {
		ctx := t.Context()
		f, key, spec := reservedStageRun(t)
		sweep, err := f.store.StageRunAuthorities(ctx)
		if err != nil {
			t.Fatal(err)
		}
		want := authorityIDs(ofActivation(sweep, key.Activation))
		if len(want) != 1 {
			t.Fatalf("sweep found %v", want)
		}
		stage, err := f.store.StageRunAuthoritiesFor(ctx, key, spec.Repository)
		if err != nil || !slices.Equal(authorityIDs(stage), want) {
			t.Fatalf("scoped stage %v, want %v: %v", authorityIDs(stage), want, err)
		}
		activation, err := f.store.ActivationRunAuthorities(ctx, key.Activation)
		if err != nil || !slices.Equal(authorityIDs(activation), want) {
			t.Fatalf("scoped activation %v, want %v: %v", authorityIDs(activation), want, err)
		}
		elsewhere, err := f.store.StageRunAuthoritiesFor(ctx, key, "elsewhere")
		if err != nil || len(elsewhere) != 0 {
			t.Fatalf("other isolation %v: %v", authorityIDs(elsewhere), err)
		}
	})

	t.Run("unrelated malformed activation", func(t *testing.T) {
		ctx := t.Context()
		f, key, spec := reservedStageRun(t)
		want := authorityIDs(mustActivationRuns(t, f, key))
		proofExec(
			t,
			f.store,
			`INSERT INTO proof_activations(activation_key,change_id,candidate,identity_json,provisional)
 VALUES ('activation-v1-malformed',$1,'elsewhere','{',0)`,
			spec.Change,
		)
		if _, err := f.store.StageRunAuthorities(ctx); !errors.Is(err, proof.ErrIntegrity) {
			t.Fatalf("sweep must still reject the malformed activation: %v", err)
		}
		stage, err := f.store.StageRunAuthoritiesFor(ctx, key, spec.Repository)
		if err != nil || !slices.Equal(authorityIDs(stage), want) {
			t.Fatalf("targeted stage %v, want %v: %v", authorityIDs(stage), want, err)
		}
		activation, err := f.store.ActivationRunAuthorities(ctx, key.Activation)
		if err != nil || !slices.Equal(authorityIDs(activation), want) {
			t.Fatalf("targeted activation %v, want %v: %v", authorityIDs(activation), want, err)
		}
	})

	t.Run("unrelated huge reservation", func(t *testing.T) {
		ctx := t.Context()
		f, key, spec := reservedStageRun(t)
		want := authorityIDs(mustActivationRuns(t, f, key))
		reservation := `{"stage":"unrelated","freshness":"","fresh":false,"private":"","padding":"` +
			strings.Repeat("a", 8<<20) + `"}`
		proofExec(
			t,
			f.store,
			`INSERT INTO proof_runs(work_id,generation,isolation,reservation,source_id,manifest_id,state)
 VALUES ('unrelated-huge',1,'elsewhere',$1,(SELECT id FROM proof_records ORDER BY id LIMIT 1),
 (SELECT id FROM proof_records ORDER BY id LIMIT 1),'reserved')`,
			reservation,
		)
		stage, err := f.store.StageRunAuthoritiesFor(ctx, key, spec.Repository)
		if err != nil || !slices.Equal(authorityIDs(stage), want) {
			t.Fatalf("targeted stage %v, want %v: %v", authorityIDs(stage), want, err)
		}
		activation, err := f.store.ActivationRunAuthorities(ctx, key.Activation)
		if err != nil || !slices.Equal(authorityIDs(activation), want) {
			t.Fatalf("targeted activation %v, want %v: %v", authorityIDs(activation), want, err)
		}
	})

	t.Run("invalid targets are rejected", func(t *testing.T) {
		ctx := t.Context()
		f, key, spec := reservedStageRun(t)
		unknown := key
		unknown.Stage = "missing"
		for _, tc := range []struct {
			name      string
			call      func() error
			wantError error
		}{
			{"empty stage key", func() error {
				_, err := f.store.StageRunAuthoritiesFor(ctx, proof.StageKey{}, spec.Repository)
				return err
			}, proof.ErrInvalid},
			{"empty isolation", func() error {
				_, err := f.store.StageRunAuthoritiesFor(ctx, key, "")
				return err
			}, proof.ErrInvalid},
			{"stage outside the pin", func() error {
				_, err := f.store.StageRunAuthoritiesFor(ctx, unknown, spec.Repository)
				return err
			}, proof.ErrInvalid},
			{"empty activation", func() error {
				_, err := f.store.ActivationRunAuthorities(ctx, proof.Activation{})
				return err
			}, proof.ErrInvalid},
			{"unregistered activation", func() error {
				other := spec
				other.Try++
				forged, freezeErr := proof.FreezeActivation(other)
				if freezeErr != nil {
					t.Fatal(freezeErr)
				}
				_, err := f.store.ActivationRunAuthorities(ctx, forged)
				return err
			}, proof.ErrNotFound},
		} {
			if err := tc.call(); !errors.Is(err, tc.wantError) {
				t.Errorf("%s: %v, want %v", tc.name, err, tc.wantError)
			}
		}
	})

	t.Run("corrupt target is rejected", func(t *testing.T) {
		ctx := t.Context()
		f, key, spec := reservedStageRun(t)
		proofExec(
			t,
			f.store,
			"UPDATE proof_activations SET identity_json='{' WHERE activation_key=$1",
			key.Activation.Key(),
		)
		if _, err := f.store.StageRunAuthoritiesFor(ctx, key, spec.Repository); !errors.Is(err, proof.ErrIntegrity) {
			t.Fatalf("corrupt target stage: %v", err)
		}
		if _, err := f.store.ActivationRunAuthorities(ctx, key.Activation); !errors.Is(err, proof.ErrIntegrity) {
			t.Fatalf("corrupt target activation: %v", err)
		}
	})

	t.Run("retired activation has no authorities", func(t *testing.T) {
		ctx := t.Context()
		f, key, spec := reservedStageRun(t)
		proofExec(
			t,
			f.store,
			"UPDATE proof_activations SET retired_reason='replaced' WHERE activation_key=$1",
			key.Activation.Key(),
		)
		stage, err := f.store.StageRunAuthoritiesFor(ctx, key, spec.Repository)
		if err != nil || len(stage) != 0 {
			t.Fatalf("retired stage %v: %v", authorityIDs(stage), err)
		}
		activation, err := f.store.ActivationRunAuthorities(ctx, key.Activation)
		if err != nil || len(activation) != 0 {
			t.Fatalf("retired activation %v: %v", authorityIDs(activation), err)
		}
	})
}

// TestStageRunAuthoritiesSweepKeepsDelivery holds the sweep to what recovery still owes: a run whose work is
// physically complete while a receiver is attached and undelivered is still an authority, whatever its state.
func TestStageRunAuthoritiesSweepKeepsDelivery(t *testing.T) {
	ctx := t.Context()
	f, key, _ := reservedStageRun(t)
	want := authorityIDs(mustActivationRuns(t, f, key))
	proofExec(t, f.store, "UPDATE proof_runs SET state='retired' WHERE state='reserved'")
	sweep, err := f.store.StageRunAuthorities(ctx)
	if err != nil || !slices.Equal(authorityIDs(ofActivation(sweep, key.Activation)), want) {
		t.Fatalf("retired run with an attached receiver: %v, want %v: %v",
			authorityIDs(ofActivation(sweep, key.Activation)), want, err)
	}
}

// TestStageRunAuthoritiesSweepRejectsCorruptTarget keeps the sweep's integrity checks on the stage it reads: a corrupt
// activation identity or a corrupt pin of a Change that holds a stage run fails the whole sweep.
func TestStageRunAuthoritiesSweepRejectsCorruptTarget(t *testing.T) {
	for _, tc := range []struct {
		name, statement string
	}{
		{"activation identity", "UPDATE proof_activations SET identity_json='{' WHERE activation_key=$1"},
		{"pin", "UPDATE proof_pins SET pin_json='{' WHERE change_id=$1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			f, key, _ := reservedStageRun(t)
			if tc.name == "pin" {
				proofExec(t, f.store, "DROP TRIGGER proof_pins_update ON proof_pins")
				proofExec(t, f.store, tc.statement, f.scope.Change)
			} else {
				proofExec(t, f.store, tc.statement, key.Activation.Key())
			}
			if _, err := f.store.StageRunAuthorities(ctx); !errors.Is(err, proof.ErrIntegrity) {
				t.Fatalf("sweep over a corrupt %s: %v", tc.name, err)
			}
		})
	}
}

// attachStageRun adds a run of the fixture's Change in isolation, holding reservation, with an attached receiver.
func attachStageRun(t *testing.T, f traceFixture, isolation, work, reservation string) {
	t.Helper()
	var source, manifest string
	if err := f.store.read.QueryRowContext(t.Context(),
		"SELECT source_id,manifest_id FROM proof_runs LIMIT 1").Scan(&source, &manifest); err != nil {
		t.Fatal(err)
	}
	proofExec(t, f.store,
		`INSERT INTO proof_runs(work_id,generation,isolation,reservation,source_id,manifest_id,state)
 VALUES ($1,1,$2,$3,$4,$5,'reserved')`, work, isolation, reservation, source, manifest)
	proofExec(t, f.store, "INSERT INTO proof_run_members VALUES ($1,1,'docs')", work)
	proofExec(
		t,
		f.store,
		"INSERT INTO proof_run_consumers VALUES ($1,1,'docs',$2,$3,0)",
		work,
		[]byte("consumer"),
		source,
	)
}

// TestStageRunAuthoritiesSweepRejectsMalformedRun holds the sweep to the field checks it has always made on every run
// that names a stage, bound to an active activation or not: an explicit empty stage is still a stage, and a malformed
// field fails the sweep.
func TestStageRunAuthoritiesSweepRejectsMalformedRun(t *testing.T) {
	t.Run("explicit empty stage still checks its Change's activations", func(t *testing.T) {
		ctx := t.Context()
		f, key, _ := reservedStageRun(t)
		// Detach the fixture's own run, so the explicit empty stage is the Change's only attached run.
		proofExec(t, f.store, "UPDATE proof_run_consumers SET detached=1")
		attachStageRun(t, f, "elsewhere", "empty-stage", `{"stage":"","freshness":"","fresh":false,"private":""}`)
		proofExec(t, f.store,
			"UPDATE proof_activations SET identity_json='{' WHERE activation_key=$1", key.Activation.Key())
		if _, err := f.store.StageRunAuthorities(ctx); !errors.Is(err, proof.ErrIntegrity) {
			t.Fatalf("sweep over a corrupt activation with an explicit empty stage: %v", err)
		}
	})
	t.Run("explicit empty stage with a sound activation is not an error", func(t *testing.T) {
		ctx := t.Context()
		f, _, _ := reservedStageRun(t)
		proofExec(t, f.store, "UPDATE proof_run_consumers SET detached=1")
		attachStageRun(t, f, "elsewhere", "empty-stage", `{"stage":"","freshness":"","fresh":false,"private":""}`)
		if sweep, err := f.store.StageRunAuthorities(ctx); err != nil || len(sweep) != 0 {
			t.Fatalf("sweep with an explicit empty stage: %v, %v", authorityIDs(sweep), err)
		}
	})
	t.Run("malformed field of an unbound stage fails the sweep", func(t *testing.T) {
		ctx := t.Context()
		f, _, spec := reservedStageRun(t)
		attachStageRun(t, f, spec.Repository, "unbound-fresh",
			`{"stage":"stage-v1-unbound","freshness":"","fresh":"yes","private":""}`)
		if _, err := f.store.StageRunAuthorities(ctx); err == nil {
			t.Fatal("sweep accepted a run whose fresh field is not a boolean")
		}
	})
}

func mustActivationRuns(t *testing.T, f traceFixture, key proof.StageKey) []proof.RunAuthority {
	t.Helper()
	list, err := f.store.ActivationRunAuthorities(t.Context(), key.Activation)
	if err != nil || len(list) != 1 {
		t.Fatalf("activation authorities %v: %v", list, err)
	}
	return list
}

// TestStageRunAuthoritiesPlan pins how the lookups reach the reservations. The scoped lookups seek the recovery index.
// The startup sweep discovers its owners with one scan of that index, which parses no reservation: its expressions
// are the index's own. The scan reads each run's source to find its Change, so it is not covering, and no other scan
// of a reservation table is allowed. Each owning change's activations are then read by their change.
func TestStageRunAuthoritiesPlan(t *testing.T) {
	t.Parallel()
	s := openWriterAt(t, t.TempDir()+"/plan.db")
	for _, tc := range []struct {
		name, query string
		want        []string
		// scan is the only scan the query may make, empty for the covering scan the scoped lookups allow.
		scan string
	}{
		{"activation", activationOwnerQuery, []string{"SEARCH proof_activations USING INDEX proof_activations_pkey", "activation_key = $1"}, ""},
		{"stage in isolation", stageRunsSQL, []string{
			"SEARCH proof_runs USING INDEX proof_runs_recovery", "isolation = $1", "{stage}", "ANY ($2)"}, ""},
		{"activation in every isolation", stageRunsAllSQL, []string{
			"SEARCH proof_runs USING INDEX proof_runs_recovery", "{stage}", "ANY ($2)"}, ""},
		{"sweep groups", stageGroupsQuery, []string{
			"SEARCH proof_runs USING INDEX proof_runs_pkey", "work_id = c.work_id", "generation = c.generation"}, "SCAN proof_run_consumers USING INDEX proof_run_consumers_pkey"},
		{"sweep rows of a group", stageGroupRowsQuery, []string{
			"SEARCH proof_runs USING INDEX proof_runs_recovery", "isolation = $1", "{stage}", "= $2"}, ""},
		{"sweep active activation", activeActivationQuery, []string{
			"SEARCH proof_activations USING INDEX proof_activation_change", "change_id = $1"}, ""},
		{"sweep owners of a change", activeStageOwnersQuery, []string{
			"SEARCH proof_activations USING INDEX proof_activation_change", "change_id = $1",
			"SEARCH proof_pins USING INDEX proof_pins_pkey", "change_id = $1"}, ""},
	} {
		details := planDetails(t, s.db.DB, tc.name, tc.query)
		plan := strings.Join(details, "\n")
		for _, want := range tc.want {
			if !strings.Contains(plan, want) {
				t.Errorf("%s must contain %q:\n%s", tc.name, want, plan)
			}
		}
		for _, d := range details {
			if strings.HasPrefix(d, "SCAN ") && (tc.scan == "" || !strings.HasPrefix(d, tc.scan)) {
				t.Errorf("%s scans rather than seeks: %s\n%s", tc.name, d, plan)
			}
		}
	}
}

func TestStartupProofRecoveryHonorsPause(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f, key, spec := reservedStageRun(t)
	for _, source := range []string{"owner", "limit", ""} {
		proofExec(t, f.store, "UPDATE epics SET paused=1, pause_source=$2 WHERE id=$1", spec.Change, source)
		held, err := f.store.StageRunAuthorities(ctx)
		if err != nil || len(ofActivation(held, key.Activation)) != 0 {
			t.Fatalf("startup selected paused work (%q): %d authorities, %v", source, len(held), err)
		}
		attached, err := f.store.StageRunAuthoritiesFor(ctx, key, spec.Repository)
		if err != nil || len(attached) != 1 {
			t.Fatalf("pause lost attached work: %d authorities, %v", len(attached), err)
		}
	}
	proofExec(t, f.store, "UPDATE epics SET paused=0, pause_source='' WHERE id=$1", spec.Change)
	held, err := f.store.StageRunAuthorities(ctx)
	if err != nil || len(ofActivation(held, key.Activation)) != 1 {
		t.Fatalf("resume missed original reservation: %d authorities, %v", len(held), err)
	}
}
