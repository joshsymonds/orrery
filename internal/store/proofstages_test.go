package store

import (
	"errors"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/evidence"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

func stageFixture(t *testing.T) (traceFixture, proof.RunAuthority, proof.ActivationSpec, proof.StageBinding) {
	t.Helper()
	return namedStageFixture(t, "integration")
}

func namedStageFixture(
	t *testing.T,
	stage string,
) (traceFixture, proof.RunAuthority, proof.ActivationSpec, proof.StageBinding) {
	t.Helper()
	return phaseStageFixture(t, stage, evidence.PhaseGreen, storedProofSource{})
}

// The collected-run fixtures include a supplied file so the builder must
// collect every slot, including the commands exercised by the ledger tests.
func collectedProofs() []evidence.Item {
	return []evidence.Item{
		runItem(),
		{
			Kind:       evidence.KindSupplied,
			Supplied:   []string{"out/report.txt"},
			Conclusion: "The report is present",
			Judge:      "Read the report",
			Limit:      60,
		},
	}
}

func phaseStageFixture(
	t *testing.T,
	stage, phase string,
	source proof.DeclarationReader,
	additional ...string,
) (traceFixture, proof.RunAuthority, proof.ActivationSpec, proof.StageBinding) {
	t.Helper()
	st := graphStore(t)
	plan := decideGraph(t, st, graphProposal()).Plan
	rows := executionRows(t, plan.Changes...)
	row := &rows[0]
	decl, err := proof.Resolve(
		t.Context(),
		source,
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
	data := []byte("version=1\n[[bindings]]\nstage='" + stage + "'\nscope={required=true,phases=['" + phase + "']}\n")
	for _, name := range additional {
		data = append(data, "[[bindings]]\nstage='"+name+"'\nscope={required=true,phases=['"+phase+"']}\n"...)
	}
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
	extra := []evidence.Item{runItem()}
	if stage == baselineStage || stage == witnessStage {
		extra = collectedProofs()
	}
	proofExec(
		t,
		st,
		`INSERT INTO epic_tasks(epic,seq,turn,title,deliverable,evidence,additional_evidence,attempt,revision)
 VALUES ($1,1,1,'T1','Joined',$2,$3,1,$4)`,
		row.ID,
		item,
		traceJSON(t, extra),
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
 VALUES ($1,'merge','id','integrate','merge','running',2,3,4,$2)`, s.Change, s.Candidate)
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
		changed := s
		changed.InputDigest = "parallel task evidence completed"
		if _, err := f.store.PrepareStage(ctx, auth, changed, b); !errors.Is(err, ErrStageRegistrationConflict) ||
			!errors.Is(err, proof.ErrStale) {
			t.Fatalf("changed inputs must report a frozen registration: %v", err)
		}
		replayed, err := f.store.PrepareStage(ctx, auth, s, b)
		if err != nil || replayed != key {
			t.Fatalf("original registration lost: %v", err)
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
		proofExec(t, f.store, "UPDATE epic_node_runs SET attempt=3 WHERE epic=$1", s.Change)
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
	var woken []string
	defer f.store.ListenEpicsChanged(func(ids []string) { woken = append(woken, ids...) })()
	p := proof.StageProgress{Key: key, Obligation: "manual", Revision: 1, Disposition: proof.Outstanding}
	if err = f.store.CompleteStage(ctx, auth, p); err != nil {
		t.Fatal(err)
	}
	if err = f.store.CompleteStage(ctx, auth, p); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(woken, []string{s.Change}) {
		t.Fatalf("proof progress must wake its Change once, got %v", woken)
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
	proofExec(t, f.store, "INSERT INTO epic_task_contributes VALUES ($1,1,1,'R7')", s.Change)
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
	proofExec(t, f.store, "UPDATE epic_tasks SET refs='changed' WHERE epic=$1", s.Change)
	if err = appendRecord(); err == nil {
		t.Fatal("stale input receipt")
	}
}

func stageDelivery(t *testing.T) {
	t.Helper()
	ctx := t.Context()
	f, auth, s, b := stageFixture(t)
	proofExec(t, f.store, "UPDATE epics SET phase=$1,candidate='',stored_base=id", phaseDone)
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
	proofExec(t, f.store, "UPDATE epics SET stored_base='replacement' WHERE id=$1", s.Delivery[1].Change)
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
	file := fixturePath(f.store)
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

func TestStageReservationAuthority(t *testing.T) {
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
		Slot: proto.Uint32(
			0,
		),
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
	runs := &ProofRunStore{Ledger: f.store}
	res, err := runs.ReserveOrJoin(ctx, event, set)
	if err != nil || !res.Created {
		t.Fatalf("stage reservation %+v: %v", res, err)
	}
	check := func(a proof.RunAuthority, count int) {
		t.Helper()
		work, recoverErr := runs.Recoverable(ctx, a)
		if recoverErr != nil || len(work) != count {
			t.Fatalf("recovered %v, want %d: %v", work, count, recoverErr)
		}
	}
	check(auth, 1)
	ordinary := auth
	ordinary.Access.Stage = proof.StageKey{}
	check(ordinary, 0)
	proofExec(t, f.store, "UPDATE epic_tasks SET generation=generation+1 WHERE epic=$1", spec.Change)
	check(auth, 0)
	if _, err = runs.ReserveOrJoin(ctx, event, set); err == nil {
		t.Fatal("replayed stale stage reservation")
	}
}

func TestTaskOnlyClaimAuthority(t *testing.T) {
	f, auth, s, binding := stageFixture(t)
	ctx := t.Context()
	key, err := f.store.PrepareStage(ctx, auth, s, binding)
	if err != nil {
		t.Fatal(err)
	}
	c := &proofConsumer{
		Scope:       f.scope,
		Task:        s.Task,
		TaskVersion: 1,
		TaskTry:     1,
		Slot:        s.Slot,
		Phase:       "green",
		ConsumerId:  "links",
		Obligation:  "manual",
		Expectation: "links",
	}
	check := func() error {
		return f.store.stageTransaction(ctx, auth, key, nil, func(g *proofGraph) error {
			// Exercise receiver validation separately from policy registration.
			if g.taskOnly(c) {
				t.Fatal("composition granted task-only authority")
			}
			g.owner.key.Stage = "task-candidate"
			g.owner.spec.TaskStage = g.owner.key.Stage
			g.owner.spec.Requirement = c.Requirement
			g.owner.spec.EvidenceRun = "run"
			g.owner.spec.EvidenceDigest = proofHash([]byte(traceJSON(t, g.owner.item)))
			return g.consumer(ctx, c)
		})
	}
	if err = check(); err != nil {
		t.Fatal(err)
	}
	c.Requirement = "R7"
	if check() == nil {
		t.Fatal("unlinked task claimed delivery")
	}
	proofExec(t, f.store, "INSERT INTO epic_task_contributes VALUES ($1,1,1,'R7')", s.Change)
	if err = check(); err != nil {
		t.Fatal(err)
	}
	c.Requirement = ""
	if check() == nil {
		t.Fatal("contributor omitted its link")
	}
	proofExec(t, f.store, "DELETE FROM epic_task_contributes WHERE epic=$1", s.Change)
	item := runItem()
	item.Conclusion = "substitution"
	proofExec(t, f.store, "UPDATE epic_tasks SET evidence=$1 WHERE epic=$2", traceJSON(t, item), s.Change)
	if check() == nil {
		t.Fatal("changed conclusion retained authority")
	}
}

func TestSolutionWitnessIdentity(t *testing.T) {
	solution := proof.ActivationSpec{
		TaskStage:      "task-candidate",
		ExecutionBase:  "base",
		Candidate:      "solution",
		EvidenceRun:    "green",
		EvidenceDigest: "item",
		Requirement:    "R7",
		Witness:        "decision",
		Slot:           new(uint32),
	}
	before := solution
	before.TaskStage, before.Candidate, before.Solution, before.Witness = witnessStage, "base", "solution", ""
	if !matchingWitness(before, solution) {
		t.Fatal("matching pre-fix evidence rejected")
	}
	for name, change := range map[string]func(*proof.ActivationSpec){
		"run":      func(s *proof.ActivationSpec) { s.EvidenceRun = "foreign" },
		"evidence": func(s *proof.ActivationSpec) { s.EvidenceDigest = "different" },
		"claim":    func(s *proof.ActivationSpec) { s.Requirement = "R8" },
		"base":     func(s *proof.ActivationSpec) { s.Candidate = "later" },
		"solution": func(s *proof.ActivationSpec) { s.Solution = "other" },
		"slot":     func(s *proof.ActivationSpec) { s.Slot = nil },
	} {
		stale := before
		change(&stale)
		if matchingWitness(stale, solution) {
			t.Errorf("accepted substituted %s", name)
		}
	}
}

func TestFulfillmentStageAuthority(t *testing.T) {
	ctx := t.Context()
	f, auth, s, b := namedStageFixture(t, "fulfillment")
	st := f.store
	proofExec(t, st, "UPDATE epics SET phase=$1,candidate='',stored_base=id", phaseDone)
	read := func() *v1.DeliveryRecord { return getGraph(t, st, &v1.DeliveryGetRequest{Contract: graphContractID}) }
	d := read()
	s.Task, s.Slot, s.TaskVersion, s.Try = "", nil, 0, 0
	s.Requirement, s.ExecutionBase = "R7", s.Change
	s, err := st.FulfillmentSpec(ctx, d, s)
	if err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*proof.ActivationSpec){
		"vector":             func(v *proof.ActivationSpec) { slices.Reverse(v.Delivery) },
		"substituted member": func(v *proof.ActivationSpec) { v.Delivery[1].Repository = v.Repository },
		"changed input":      func(v *proof.ActivationSpec) { v.Delivery[1].Inputs = "substitute" },
		"resolution":         func(v *proof.ActivationSpec) { v.ResolutionDigest = "foreign" },
	} {
		bad := s
		bad.Delivery = slices.Clone(s.Delivery)
		mutate(&bad)
		if _, err = st.PrepareStage(ctx, auth, bad, b); err == nil {
			t.Fatalf("accepted %s", name)
		}
		t.Log("rejected stale authority", name)
	}
	k, err := st.PrepareStage(ctx, auth, s, b)
	if err != nil {
		t.Fatal(err)
	}
	f.scope.Candidate, f.scope.DeliverySnapshot = s.Candidate, s.Snapshot
	records := fulfillmentSelection(t, f)
	receipt, err := st.AppendStageProofs(ctx, auth, k, f.submission("measure", 0, records...))
	if err != nil {
		t.Fatal(err)
	}
	if read().Snapshot == d.Snapshot {
		t.Fatal("selection did not advance evidence")
	}
	next := proto.CloneOf(records[0])
	next.Id = "continued"
	if _, err = st.AppendStageProofs(ctx, auth, k, f.submission("continue", receipt.Sequence, next)); err != nil {
		t.Fatal(err)
	}
	if _, err = st.InspectDelivery(ctx, auth, k.Activation); err != nil {
		t.Fatal(err)
	}
	req := &v1.DeliveryDecideRequest{
		Contract: d.Contract,
		Version:  d.Version,
		Plan:     d.Plan.Revision,
		Action:   "judge",
		Snapshot: d.Snapshot,
		Reason:   "old judgment",
	}
	if _, err = st.DecideDelivery(
		ctx,
		req,
		"judge",
		"writer",
		runEndedAt(),
		nil,
		emptyDeliveryStage,
	); !errors.Is(
		err,
		ErrContractVersion,
	) {
		t.Fatalf("old judgment: %v", err)
	}
	t.Log("live measurement survived evidence growth, old judgment rejected")
	proofExec(t, st, "UPDATE epic_tasks SET refs='changed' WHERE epic=$1", s.Change)
	if _, err = st.InspectDelivery(ctx, auth, k.Activation); err == nil {
		t.Fatal("live stage retained changed input")
	}
	proofExec(t, st, "UPDATE epic_tasks SET refs='' WHERE epic=$1", s.Change)
	if _, err = st.InspectDelivery(ctx, auth, k.Activation); err != nil {
		t.Fatal(err)
	}
	addDesignSession(t, st, "next")
	if err = st.ContinueDesign(ctx, graphDesignID, "next", runEndedAt()); err != nil {
		t.Fatal(err)
	}
	if _, err = st.InspectDelivery(ctx, auth, k.Activation); err == nil {
		t.Fatal("former Director retained stage")
	}
	t.Log("stale actor and changed live inputs rejected")
}

// TestCheckingRedRunAfterPriorLink: a task whose accepted red run v1 is still linked while a checking version 2 is
// rerun. The new exact red run of v2 is registered before judgment, and the link stays on v1 until the decision.
func TestCheckingRedRunAfterPriorLink(t *testing.T) {
	ctx := t.Context()
	f, auth, s, b := phaseStageFixture(t, baselineStage, evidence.PhaseRed, baselineDeclaration{})
	st := f.store
	proofExec(t, st,
		"UPDATE epic_tasks SET stage='red',attempt=2,rerun=0,generation=0,base=$1,revision='' WHERE epic=$2",
		s.ExecutionBase, s.Change)
	proofExec(t, st, "INSERT INTO epic_task_contributes VALUES ($1,1,1,'R9')", s.Change)
	checking := runItem()
	checking.Conclusion = "The store keeps runs after the change"
	proofExec(t, st,
		`INSERT INTO epic_task_versions(epic,task,version,source,reason,evidence,state,created)
 VALUES ($1,1,2,'orchestrator','the evidence moved',$2,'checking',$3)`,
		s.Change, traceJSON(t, checking), epicCreated().Unix())

	finish := func(t *testing.T, run EvidenceRun) {
		t.Helper()
		if err := st.AddEvidenceRun(ctx, run); err != nil {
			t.Fatal(err)
		}
		if err := st.RecordEvidenceCapture(ctx, run.ID, runCapture()); err != nil {
			t.Fatal(err)
		}
		if err := st.RecordEvidenceVerdict(ctx, run.ID, runVerdict()); err != nil {
			t.Fatal(err)
		}
	}
	scope := s.Change
	planned := ChangeTask{Seq: 1, Evidence: runItem()}
	prior := EvidenceRun{
		ID: planned.ProofRunID(planned.UnitScope(scope), evidence.PhaseRed, 1, 0), Epic: s.Change, Item: s.Task,
		Revision: s.ExecutionBase, Phase: evidence.PhaseRed, Spec: runItem(), Created: epicCreated(),
		Source: evidence.SourceCaptured,
	}
	finish(t, prior)
	proofExec(t, st, "UPDATE epic_tasks SET red_run=$1 WHERE epic=$2", prior.ID, s.Change)

	live := ChangeTask{
		Seq: 1, Evidence: runItem(), Build: TaskBuild{Stage: evidence.PhaseRed},
		Versions: []TaskVersion{{Version: 2, State: VersionChecking, Evidence: &checking}},
	}
	fresh := EvidenceRun{
		ID: live.ProofRunID(live.UnitScope(scope), evidence.PhaseRed, 2, 0), Epic: s.Change, Item: s.Task,
		Revision: s.ExecutionBase, Phase: evidence.PhaseRed, Spec: checking, Created: epicCreated(),
		Source: evidence.SourceCaptured,
	}
	finish(t, fresh)

	s.Try, s.TaskVersion, s.EvidenceRun = 2, 2, fresh.ID
	s.EvidenceDigest = proofHash([]byte(traceJSON(t, checking)))
	s.TaskStage, s.Requirement = baselineStage, "R9"
	for name, mutate := range map[string]func(*proof.ActivationSpec){
		"prior run under the checking version": func(v *proof.ActivationSpec) { v.EvidenceRun = prior.ID },
		"fresh run of the planner's version":   func(v *proof.ActivationSpec) { v.TaskVersion = 1 },
		"fresh run at the prior try":           func(v *proof.ActivationSpec) { v.Try = 1 },
		"unknown run":                          func(v *proof.ActivationSpec) { v.EvidenceRun = "unknown" },
	} {
		t.Run(name, func(t *testing.T) {
			bad := s
			mutate(&bad)
			if _, err := st.PrepareStage(ctx, auth, bad, b); err == nil {
				t.Fatal("registered stale checking red run", bad.EvidenceRun, bad.TaskVersion, bad.Try)
			}
		})
	}
	if _, err := st.PrepareStage(ctx, auth, s, b); err != nil {
		t.Fatal("checking red run before judgment:", err)
	}
	var linked string
	if err := st.read.QueryRowContext(ctx, "SELECT red_run FROM epic_tasks WHERE epic=$1 AND seq=1", s.Change).
		Scan(&linked); err != nil {
		t.Fatal(err)
	}
	if linked != prior.ID {
		t.Fatalf("red link moved to %s before judgment, want the prior accepted %s", linked, prior.ID)
	}
}

func fulfillmentSelection(t *testing.T, f traceFixture) []*proof.Record {
	t.Helper()
	c := &proofConsumer{
		Scope:       f.scope,
		ConsumerId:  "delivery",
		Requirement: "R7",
		Slot:        new(uint32),
		Phase:       "green",
		Obligation:  "manual",
		Expectation: "links",
	}
	decl, exp, ob, req, decision := f.node("decl"), f.node("exp"), f.node("ob"), f.node("select"), f.node("decision")
	decl.Payload = &v1.ProofRecord_Declaration_{
		Declaration: &v1.ProofRecord_Declaration{
			SchemaVersion: 1,
			GitObject:     f.pin.GitObject,
			Sha256:        f.pin.SHA256,
			OriginalToml:  f.pin.Original,
			EffectiveJson: traceJSON(t, f.pin.Effective),
			Authority:     f.pin.Authority,
		},
	}
	exp.Payload = &v1.ProofRecord_Expectation_{
		Expectation: &v1.ProofRecord_Expectation{
			Consumer:  c,
			Witness:   "links",
			Member:    "docs",
			Assertion: "All links work",
		},
	}
	ob.Payload = &v1.ProofRecord_Obligation_{
		Obligation: &v1.ProofRecord_Obligation{
			Consumer:       c,
			Claim:          "Joined result",
			Required:       true,
			Recipe:         "lint",
			DeclarationId:  decl.Id,
			ExpectationIds: []string{exp.Id},
		},
	}
	req.RequestId, decision.RequestId = req.Id, req.Id
	req.Payload = &v1.ProofRecord_Request_{
		Request: &v1.ProofRecord_Request{
			Receiver: c,
			Operation: &v1.ProofRecord_Request_Selection{
				Selection: &v1.ProofRecord_Selection{ObligationIds: []string{ob.Id}},
			},
		},
	}
	decision.Payload = &v1.ProofRecord_Decision_{
		Decision: &v1.ProofRecord_Decision{
			RequestRecordId: req.Id,
			Operation: &v1.ProofRecord_Decision_Selection{
				Selection: &v1.ProofRecord_SelectionDecision{
					Dispositions: []*v1.ProofRecord_Disposition{
						{
							ObligationId: ob.Id,
							Action:       "run",
							Reason:       "measure released inputs",
							State:        v1.ProofRecord_OUTCOME_PENDING,
						},
					},
				},
			},
		},
	}
	return []*proof.Record{decl, exp, ob, req, decision}
}

// Inspect the latest revision of each obligation in policy order, regardless of storage order.
func TestInspectDeliveryBatch(t *testing.T) {
	ctx := t.Context()
	f, auth, spec, binding := phaseStageFixture(
		t, "integration", evidence.PhaseGreen, storedProofSource{}, "empty", "writer",
	)
	key, err := f.store.PrepareStage(ctx, auth, spec, binding)
	if err != nil {
		t.Fatal(err)
	}
	second := key
	second.Stage = "writer"
	for _, p := range []proof.StageProgress{
		{Key: second, Obligation: "manual", Revision: 1, Disposition: proof.Outstanding},
		{Key: key, Obligation: "manual", Revision: 1, Disposition: proof.Outstanding},
		{Key: key, Obligation: "manual", Revision: 2, Disposition: proof.Outstanding, Explanation: "updated"},
	} {
		if err = f.store.CompleteStage(ctx, auth, p); err != nil {
			t.Fatal(err)
		}
	}
	counter := new(readCounter)
	f.store.observer = counter
	got, err := f.store.InspectDelivery(ctx, auth, key.Activation)
	if err != nil || len(got) != 2 || got[0].Key != key || got[0].Revision != 2 || got[1].Key != second {
		t.Fatalf("progress %v, error %v", got, err)
	}
	var history []string
	for _, name := range counter.queries {
		if name == "StageHistory" || name == "CurrentStageProgress" {
			history = append(history, name)
		}
	}
	if !slices.Equal(history, []string{"CurrentStageProgress"}) {
		t.Errorf("stage reads %v, want one batched read", history)
	}
	proofExec(t, f.store, "UPDATE proof_stage_progress SET stage='wrong' WHERE stage_key=$1", second.Key())
	if _, err = f.store.InspectDelivery(ctx, auth, key.Activation); !errors.Is(err, proof.ErrIntegrity) {
		t.Fatalf("wrong stage: %v", err)
	}
}

func TestComparisonAttempts(t *testing.T) {
	t.Parallel()
	f, _, spec, _ := stageFixture(t)
	check := func(node string, attempt int64, want ...string) {
		t.Helper()
		spec.Node, spec.Attempt = node, attempt
		got, err := f.store.ComparisonAttempts(t.Context(), spec)
		if want == nil {
			if !errors.Is(err, proof.ErrStale) {
				t.Fatalf("%s/%d: unregistered retry returned %v, %v", node, attempt, got, err)
			}
			return
		}
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("%s/%d: got %v, %v, want %v", node, attempt, got, err, want)
		}
	}
	check("", 0, "original")
	check("unknown", 1)
	proofExec(t, f.store, `INSERT INTO epic_node_runs(epic,path,id,node,kind,state,attempt) VALUES
 ($1,'merge','a','merge','integrate','ended',1),
 ($1,'other','b','other','build','ended',3),
 ($1,'publish','c','publish','release','running',2)`, spec.Change)
	check("publish", 1)
	check("publish", 0)
	check("publish", 2, "original", "merge/1", "publish/1", "publish/2")
	check("", 0, "merge/1", "publish/1", "publish/2", "original")
}
