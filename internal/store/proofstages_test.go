package store

import (
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/evidence"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

func stageFixture(t *testing.T) (traceFixture, proof.RunAuthority, proof.ActivationSpec, proof.StageBinding) {
	t.Helper()
	st := graphStore(t)
	plan := decideGraph(t, st, graphProposal()).Plan
	rows := executionRows(t, plan.Changes...)
	row := &rows[0]
	decl, err := proof.Resolve(
		t.Context(),
		storedProofSource{},
		proof.ResolveRequest{Repository: row.Repository, Host: row.Host, Base: row.Base, Authority: "reviewed"},
	)
	if err != nil {
		t.Fatal(err)
	}
	rev := &proofRevisionKey{Contract: graphContractID, Version: 1, Plan: 1}
	f := traceFixture{
		store: st,
		pin:   *decl,
		scope: &proofScope{
			Original:   rev,
			Effective:  rev,
			Authorized: rev,
			Design:     graphDesignID,
			Change:     row.ID,
			Base:       row.Base,
			Candidate:  row.Base,
			Repository: row.Repository,
			Target:     plan.Changes[0].Target,
		},
	}
	data := []byte("version=1\n[[bindings]]\nstage='integration'\nscope={required=true,phases=['green']}\n")
	pin, err := proof.PinStages(&f.pin, "stage-object", data)
	if err != nil {
		t.Fatal(err)
	}
	policy, err := pin.Policy(&f.pin)
	if err != nil {
		t.Fatal(err)
	}
	row.ProofPin, row.ProofStages = decl, pin
	begin := &v1.DeliveryDecideRequest{
		Contract: graphContractID,
		Version:  1,
		Plan:     1,
		Action:   "begin",
		Reason:   "reviewed",
	}
	if _, err = st.DecideDelivery(
		t.Context(),
		begin,
		"owner",
		"",
		epicCreated(),
		rows,
		emptyDeliveryStage,
	); err != nil {
		t.Fatal(err)
	}
	item, err := encodeItem(runItem())
	if err != nil {
		t.Fatal(err)
	}
	proofExec(
		t,
		st,
		`INSERT INTO epic_tasks(epic,seq,turn,title,deliverable,evidence,additional_evidence,attempt,revision)
 VALUES (?,1,1,'T1','Joined',?,?,1,?)`,
		row.ID,
		item,
		traceJSON(t, []evidence.Item{runItem()}),
		row.Base,
	)
	auth := proof.RunAuthority{Access: (&traceAccess{}).access()}
	auth.Access.Principal.ID = "writer"
	r := proof.AgreementRevision{Contract: graphContractID, Version: 1, Plan: 1}
	s := proof.ActivationSpec{
		Actor:             "writer",
		Authority:         f.pin.Authority,
		Host:              f.pin.Host,
		Repository:        f.scope.Repository,
		Design:            f.scope.Design,
		Change:            f.scope.Change,
		Original:          r,
		Effective:         r,
		Authorized:        r,
		AgreementBase:     f.scope.Base,
		ExecutionBase:     f.scope.Base,
		TargetRef:         f.scope.Target,
		Candidate:         f.scope.Candidate,
		DeclarationDigest: f.pin.SHA256,
		PolicyDigest:      pin.SHA256,
		ResolutionDigest:  "resolved",
		InputDigest:       "inputs",
		Task:              "T1",
		Slot:              proto.Uint32(0),
		TaskVersion:       1,
		Try:               1,
	}
	return f, auth, s, policy.Bindings[0]
}

func TestProofStageAuthority(t *testing.T) {
	t.Run("provisional composition", func(t *testing.T) {
		f, auth, s, b := stageFixture(t)
		ctx := t.Context()
		s.Task, s.Slot, s.TaskVersion, s.Try = "", nil, 0, 0
		s.Node, s.Attempt, s.Round, s.Generation, s.Provisional = "merge", 2, 3, 4, true
		s.Candidate = "composition"
		f.scope.Candidate = s.Candidate
		proofExec(t, f.store, `INSERT INTO epic_node_runs(epic,path,id,node,kind,state,attempt,round,mark,revision)
 VALUES (?,'merge','id','integrate','merge','running',2,3,4,?)`, s.Change, s.Candidate)
		for _, mutate := range []func(*proof.ActivationSpec){
			func(v *proof.ActivationSpec) { v.Candidate = "foreign" },
			func(v *proof.ActivationSpec) { v.Attempt++ },
			func(v *proof.ActivationSpec) { v.Round++ },
			func(v *proof.ActivationSpec) { v.Generation++ },
			func(v *proof.ActivationSpec) { v.Authority = "spoof" },
			func(v *proof.ActivationSpec) { v.Snapshot = "foreign" },
		} {
			bad := s
			mutate(&bad)
			if _, err := f.store.PrepareStage(ctx, auth, bad, b); err == nil {
				t.Fatal("spoofed stage", bad)
			}
		}
		key, err := f.store.PrepareStage(ctx, auth, s, b)
		if err != nil {
			t.Fatal(err)
		}
		record := f.node("declaration")
		record.Payload = &v1.ProofRecord_Declaration_{
			Declaration: &v1.ProofRecord_Declaration{
				SchemaVersion: 1,
				GitObject:     f.pin.GitObject,
				Sha256:        f.pin.SHA256,
				OriginalToml:  f.pin.Original,
				EffectiveJson: traceJSON(t, f.pin.Effective),
				Authority:     f.pin.Authority,
			},
		}
		in := f.submission("composition", 0, record)
		f.refuse(t, in)
		receipt, err := f.store.AppendStageProofs(ctx, auth, key, in)
		if err != nil {
			t.Fatal(err)
		}
		if again, retryErr := f.store.AppendStageProofs(ctx, auth, key, in); retryErr != nil || again != receipt {
			t.Fatal(again, retryErr)
		}
		proofExec(t, f.store, "UPDATE epic_node_runs SET attempt=3 WHERE epic=?", s.Change)
		if _, err = f.store.AppendStageProofs(ctx, auth, key, in); err == nil {
			t.Fatal("stale retry")
		}
		if err = f.store.CompleteStage(
			ctx,
			auth,
			proof.StageProgress{Key: key, Obligation: "manual", Revision: 1, Disposition: proof.Outstanding},
		); err == nil {
			t.Fatal("stale progress")
		}
	})
	t.Run("independent slots and concurrent inputs", stageSlots)
	t.Run("released vector", stageDelivery)
	t.Run("contribution and live evidence inputs", stageContribution)
	t.Run("restart and replan", stageRestart)
}

func stageSlots(t *testing.T) {
	t.Helper()
	ctx := t.Context()
	f, auth, s, b := stageFixture(t)
	for _, mutate := range []func(*proof.ActivationSpec){
		func(v *proof.ActivationSpec) { v.TaskVersion++ },
		func(v *proof.ActivationSpec) { v.Try++ },
		func(v *proof.ActivationSpec) { v.Slot = proto.Uint32(2) },
	} {
		bad := s
		mutate(&bad)
		if _, err := f.store.PrepareStage(ctx, auth, bad, b); err == nil {
			t.Fatal("spoofed task", bad)
		}
	}
	results := make(chan error, 2)
	for _, input := range []string{"inputs", "changed"} {
		go func() {
			v := s
			v.InputDigest = input
			_, err := f.store.PrepareStage(ctx, auth, v, b)
			results <- err
		}()
	}
	a, c := <-results, <-results
	if (a == nil) == (c == nil) {
		t.Fatal(a, c)
	}
	s.Slot = proto.Uint32(1)
	key, err := f.store.PrepareStage(ctx, auth, s, b)
	if err != nil {
		t.Fatal(err)
	}
	p := proof.StageProgress{Key: key, Obligation: "manual", Revision: 1, Disposition: proof.Outstanding}
	if err = f.store.CompleteStage(ctx, auth, p); err != nil {
		t.Fatal(err)
	}
	if err = f.store.CompleteStage(ctx, auth, p); err != nil {
		t.Fatal(err)
	}
	rows, err := f.store.InspectDelivery(ctx, auth, key.Activation)
	if err != nil || len(rows) != 1 || rows[0].Key != key {
		t.Fatal(rows, err)
	}
	bad := s
	bad.InputDigest = "changed"
	forged, err := proof.FreezeActivation(bad)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.store.InspectDelivery(ctx, auth, forged); err == nil {
		t.Fatal("unregistered input snapshot")
	}
	if err = f.store.InvalidateStage(ctx, auth, key.Activation, "replaced"); err != nil {
		t.Fatal(err)
	}
	if _, err = f.store.PrepareStage(ctx, auth, s, b); err == nil {
		t.Fatal("resurrected retired stage")
	}
}

func stageContribution(t *testing.T) {
	t.Helper()
	ctx := t.Context()
	f, auth, s, b := stageFixture(t)
	proofExec(t, f.store, "INSERT INTO epic_task_contributes VALUES (?,1,1,'R7')", s.Change)
	key, err := f.store.PrepareStage(ctx, auth, s, b)
	if err != nil {
		t.Fatal(err)
	}
	record := f.node("expected")
	c := &proofConsumer{
		Scope:       f.scope,
		Task:        s.Task,
		TaskVersion: 1,
		TaskTry:     1,
		Slot:        proto.Uint32(1),
		Requirement: "R7",
		Obligation:  "manual",
		Expectation: "links",
		Phase:       "green",
		ConsumerId:  "links",
	}
	record.Payload = &v1.ProofRecord_Expectation_{Expectation: &v1.ProofRecord_Expectation{
		Consumer: c, Witness: "links", Member: "docs", Assertion: "All links work"}}
	appendRecord := func() error {
		_, writeErr := f.store.AppendStageProofs(ctx, auth, key, f.submission("expected", 0, record))
		return writeErr
	}
	if err = appendRecord(); err == nil {
		t.Fatal("additional slot in primary")
	}
	c.Slot = proto.Uint32(0)
	c.Requirement = "R3"
	if err = appendRecord(); err == nil {
		t.Fatal("foreign claim")
	}
	c.Requirement = "R7"
	if err = appendRecord(); err != nil {
		t.Fatal(err)
	}
	proofExec(t, f.store, "UPDATE epic_tasks SET refs='changed' WHERE epic=?", s.Change)
	if err = appendRecord(); err == nil {
		t.Fatal("stale input receipt")
	}
}

func stageDelivery(t *testing.T) {
	t.Helper()
	ctx := t.Context()
	f, auth, s, b := stageFixture(t)
	proofExec(t, f.store, "UPDATE epics SET phase=?,candidate='',stored_base=id", phaseDone)
	d, err := f.store.Delivery(ctx, &v1.DeliveryGetRequest{Change: s.Change})
	if err != nil {
		t.Fatal(err)
	}
	s.Task, s.Slot, s.TaskVersion, s.Try = "", nil, 0, 0
	s.Node, s.Generation, s.Snapshot = "delivery", d.Plan.Revision, d.Snapshot
	s.ExecutionBase, s.Candidate = s.Change, s.Change
	for _, c := range d.Plan.Changes {
		s.Delivery = append(
			s.Delivery,
			proof.DeliveryMember{
				Change:     c.Id,
				Repository: c.Repository,
				TargetRef:  c.Target,
				Base:       c.Base,
				Candidate:  c.ReleasedRevision,
				Inputs:     "input",
				Resolution: "resolution",
				Authorized: s.Authorized,
			},
		)
	}
	s.Delivery[1].Candidate = "other"
	if _, err = f.store.PrepareStage(ctx, auth, s, b); err == nil {
		t.Fatal("foreign delivered input")
	}
	s.Delivery[1].Candidate = d.Plan.Changes[1].ReleasedRevision
	key, err := f.store.PrepareStage(ctx, auth, s, b)
	if err != nil {
		t.Fatal(err)
	}
	proofExec(t, f.store, "UPDATE epics SET stored_base='replacement' WHERE id=?", s.Delivery[1].Change)
	if _, err = f.store.InspectDelivery(ctx, auth, key.Activation); err == nil {
		t.Fatal("stale delivered vector")
	}
}

func stageRestart(t *testing.T) {
	t.Helper()
	f, auth, s, b := stageFixture(t)
	ctx := t.Context()
	key, err := f.store.PrepareStage(ctx, auth, s, b)
	if err != nil {
		t.Fatal(err)
	}
	var file string
	if err = f.store.read.QueryRowContext(ctx, "SELECT file FROM pragma_database_list WHERE name='main'").
		Scan(&file); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(ctx, file, noSync())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := reopened.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	if again, retryErr := reopened.PrepareStage(ctx, auth, s, b); retryErr != nil || again != key {
		t.Fatal(again, retryErr)
	}
	recut := graphProposal()
	recut.Plan = 1
	recut.Proposed.Changes[1].After = nil
	decideGraph(t, reopened, recut)
	row, err := reopened.Epic(ctx, s.Change)
	if err != nil || row.ProofStages == nil || row.ProofStages.SHA256 != s.PolicyDigest {
		t.Fatal(row.ProofStages, err)
	}
	if _, err = reopened.InspectDelivery(ctx, auth, key.Activation); err == nil {
		t.Fatal("old plan still live")
	}
}
