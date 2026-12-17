package store

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/evidence"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

// gatePins declares two task gates in one stage. Each gate is witnessed by its own member of one recipe.
type gatePins struct{}

func (gatePins) ReadProofBlob(context.Context, string, string, string, string) (string, []byte, bool, error) {
	const data = `version = 1
[[recipes]]
id = "lint"
argv = ["./lint"]
members = [{id="docs",selector="manual"},{id="notes",selector="review"}]
[[obligations]]
id = "manual"
recipe = "lint"
scope = {required=true,phases=["green"]}
witnesses = [{id="links",member="docs",assertion="All links work"}]
[[obligations]]
id = "review"
recipe = "lint"
scope = {required=true,phases=["green"]}
witnesses = [{id="reviewed",member="notes",assertion="Notes are reviewed"}]
`
	return strings.Repeat("c", 40), []byte(data), true, nil
}

// gateStage is one stage with two task-gate receivers that share a manifest.
type gateStage struct {
	f      traceFixture
	runs   *ProofRunStore
	auth   proof.RunAuthority
	manual *proofConsumer
	review *proofConsumer
	m      *v1.ProofRecord_Manifest
}

func newGateStage(t *testing.T) *gateStage {
	t.Helper()
	return newStage(t, false)
}

// newPlainGateStage is the same stage with no task: its spec binds no task and its receivers carry none, so they are
// two plain receivers of one stage invocation, each still claiming R7 and witnessing its own member.
func newPlainGateStage(t *testing.T) *gateStage {
	t.Helper()
	return newStage(t, true)
}

func newStage(t *testing.T, plain bool) *gateStage {
	t.Helper()
	ctx := t.Context()
	f, auth, spec, binding := phaseStageFixture(t, "integration", evidence.PhaseGreen, gatePins{})
	proofExec(t, f.store, "INSERT INTO epic_task_contributes VALUES ($1,1,1,'R7')", spec.Change)
	if plain {
		// A plain stage runs on a live node, as an integration does, not on a task's try.
		spec.Task, spec.Slot, spec.TaskVersion, spec.Try = "", nil, 0, 0
		spec.Node, spec.Attempt, spec.Round, spec.Generation, spec.Provisional = "merge", 2, 3, 4, true
		spec.Candidate = "composition"
		f.scope.Candidate = spec.Candidate
		proofExec(t, f.store, `INSERT INTO epic_node_runs(epic,path,id,node,kind,state,attempt,round,mark,revision)
 VALUES ($1,'merge','id','integrate','merge','running',2,3,4,$2)`, spec.Change, spec.Candidate)
	}
	key, err := f.store.PrepareStage(ctx, auth, spec, binding)
	if err != nil {
		t.Fatal(err)
	}
	auth.Access.Stage, auth.Isolation = key, spec.Repository
	gate := func(slot uint32, obligation, expectation string) *proofConsumer {
		c := &proofConsumer{
			Scope:       f.scope,
			Task:        spec.Task,
			TaskVersion: 1,
			TaskTry:     1,
			Slot:        proto.Uint32(slot),
			Requirement: "R7",
			Obligation:  obligation,
			Expectation: expectation,
			Phase:       "green",
			ConsumerId:  key.Key() + "/" + obligation,
		}
		if plain {
			c.Task, c.TaskVersion, c.TaskTry = "", 0, 0
		}
		return c
	}
	recipe := f.pin.Effective.Recipes[0]
	m := &v1.ProofRecord_Manifest{
		Recipe:            recipe.ID,
		Directory:         recipe.Directory,
		Argv:              recipe.Argv,
		DeclarationSha256: f.pin.SHA256,
		Tree:              "tree",
		Digest:            "resolved",
		Coverage:          &v1.ProofRecord_Coverage{Members: []string{"docs", "notes"}},
	}
	return &gateStage{
		f:      f,
		runs:   &ProofRunStore{Ledger: f.store},
		auth:   auth,
		manual: gate(0, "manual", "links"),
		review: gate(0, "review", "reviewed"),
		m:      m,
	}
}

// groupID names a grouped execution of this stage invocation as the engine does: the stage key, then "/group/".
func (g *gateStage) groupID() string {
	return g.auth.Access.Stage.Key() + "/group/group"
}

func (g *gateStage) next(t *testing.T) int64 {
	t.Helper()
	var seq int64
	if err := g.runs.Ledger.read.QueryRowContext(
		t.Context(),
		"SELECT COALESCE(max(seq),0) FROM proof_writes WHERE change_id=$1",
		g.f.scope.Change,
	).Scan(&seq); err != nil {
		t.Fatal(err)
	}
	return seq
}

// set writes a reservation of members for consumers, requested through receiver, under auth. Like each receiver's
// own discovery, the write carries its own manifest record, and the set names it.
func (g *gateStage) set(
	t *testing.T,
	id string,
	auth proof.RunAuthority,
	receiver *proofConsumer,
	consumers []*proofConsumer,
	members []string,
) (proof.RunEvent, proof.MemberSet) {
	t.Helper()
	manifest := g.f.node(id + "/manifest")
	manifest.Payload = &v1.ProofRecord_Manifest_{Manifest: g.m}
	ex := &v1.ProofRecord_Execution{
		ManifestId: manifest.Id,
		Consumers:  consumers,
		Members:    members,
		Generation: 1,
	}
	req := g.f.node(id)
	req.RequestId = req.Id
	req.Payload = &v1.ProofRecord_Request_{Request: &v1.ProofRecord_Request{
		Receiver:  receiver,
		Operation: &v1.ProofRecord_Request_Execution{Execution: ex},
	}}
	event := proof.RunEvent{Authority: auth, Write: g.f.submission(id, g.next(t), manifest, req)}
	set := proof.MemberSet{
		RequestID: req.Id,
		Execution: ex,
		Inputs: proof.ResolvedInputs{
			InputRequest: proof.InputRequest{Receiver: receiver, Requested: g.m},
			Actual:       g.m,
		},
	}
	return event, set
}

func (g *gateStage) reserve(
	t *testing.T,
	id string,
	auth proof.RunAuthority,
	receiver *proofConsumer,
	consumers []*proofConsumer,
	members []string,
) (proof.RunEvent, proof.Reservation, error) {
	t.Helper()
	event, set := g.set(t, id, auth, receiver, consumers, members)
	res, err := g.runs.ReserveOrJoin(t.Context(), event, set)
	return event, res, err
}

func (g *gateStage) grouped(t *testing.T) (proof.RunEvent, proof.Reservation, error) {
	t.Helper()
	return g.reserve(t, "group", g.auth, g.manual, []*proofConsumer{g.manual, g.review}, []string{"docs", "notes"})
}

func (g *gateStage) single(t *testing.T, consumer *proofConsumer, member string) (proof.Reservation, error) {
	t.Helper()
	_, res, err := g.reserve(t, "single", g.auth, consumer, []*proofConsumer{consumer}, []string{member})
	return res, err
}

// reopen restarts the ledger on the same database file, the way a daemon restart does.
func (g *gateStage) reopen(t *testing.T) {
	t.Helper()
	path := filepath.Join(filepath.Dir(filepath.Dir(g.f.store.proofReads.blobs)), "orrery.db")
	if err := g.f.store.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := Open(t.Context(), path, noSync())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := db.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	g.f.store, g.runs = db, &ProofRunStore{Ledger: db}
}

// bindings maps each live consumer row of work to the member it is bound to, keyed by obligation.
func (g *gateStage) bindings(t *testing.T, work string) map[string][]string {
	t.Helper()
	rows, err := g.runs.Ledger.read.QueryContext(
		t.Context(),
		"SELECT consumer_key, member FROM proof_run_consumers WHERE work_id=$1 AND detached=0 ORDER BY consumer_key, member",
		work,
	)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := make(map[string][]string)
	for rows.Next() {
		var key []byte
		var member string
		if err = rows.Scan(&key, &member); err != nil {
			t.Fatal(err)
		}
		var c proofConsumer
		if err = proto.Unmarshal(key, &c); err != nil {
			t.Fatal(err)
		}
		out[c.Obligation] = append(out[c.Obligation], member)
	}
	if err = rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func wantBindings(t *testing.T, got map[string][]string, want map[string][]string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("bindings %v, want %v", got, want)
	}
	for obligation, members := range want {
		have := slices.Clone(got[obligation])
		slices.Sort(have)
		if !slices.Equal(have, members) {
			t.Fatalf("bindings %v, want %v", got, want)
		}
	}
}

// Each task gate in one shared execution binds only to its own witness member.
func TestGroupedTaskGateBindsOwnWitness(t *testing.T) {
	g := newGateStage(t)
	event, set := g.set(t, "group", g.auth, g.manual, []*proofConsumer{g.manual, g.review}, []string{"docs", "notes"})
	res, err := g.runs.ReserveOrJoin(t.Context(), event, set)
	if err != nil || !res.Created {
		t.Fatalf("grouped reservation %+v: %v", res, err)
	}
	wantBindings(t, g.bindings(t, res.Work.WorkID), map[string][]string{
		"manual": {"docs"},
		"review": {"notes"},
	})

	// Ordinary replay of the same event is idempotent: no error and the same work.
	replay, err := g.runs.ReserveOrJoin(t.Context(), event, set)
	if err != nil || replay.Work.Fence != res.Work.Fence {
		t.Fatalf("replay %+v: %v, want fence %v", replay.Work.Fence, err, res.Work.Fence)
	}
	g.reopen(t)
	recovered, err := g.runs.ReserveOrJoin(t.Context(), event, set)
	if err != nil || recovered.Work.Fence != res.Work.Fence {
		t.Fatalf("reopened ledger returned %v: %v, want fence %v", recovered.Work.Fence, err, res.Work.Fence)
	}
	wantBindings(t, g.bindings(t, res.Work.WorkID), map[string][]string{
		"manual": {"docs"},
		"review": {"notes"},
	})
}

// A grouped receiver and a singleton receiver for the same consumer cannot both hold live work in one stage.
func TestGroupedTaskGateRejectsOverlap(t *testing.T) {
	t.Run("singleton_after_group", func(t *testing.T) {
		g := newGateStage(t)
		if _, res, err := g.grouped(t); err != nil || !res.Created {
			t.Fatalf("grouped reservation %+v: %v", res, err)
		}
		if _, err := g.single(t, g.manual, "docs"); !errors.Is(err, proof.ErrConflict) {
			t.Fatalf("singleton overlapping grouped receiver: %v, want conflict", err)
		}
	})
	t.Run("group_after_singleton", func(t *testing.T) {
		g := newGateStage(t)
		if res, err := g.single(t, g.manual, "docs"); err != nil || !res.Created {
			t.Fatalf("singleton reservation %+v: %v", res, err)
		}
		if _, _, err := g.grouped(t); !errors.Is(err, proof.ErrConflict) {
			t.Fatalf("grouped overlapping singleton receiver: %v, want conflict", err)
		}
	})
	t.Run("restart_keeps_guard", func(t *testing.T) {
		g := newGateStage(t)
		event, set := g.set(
			t,
			"group",
			g.auth,
			g.manual,
			[]*proofConsumer{g.manual, g.review},
			[]string{"docs", "notes"},
		)
		res, err := g.runs.ReserveOrJoin(t.Context(), event, set)
		if err != nil || !res.Created {
			t.Fatalf("grouped reservation %+v: %v", res, err)
		}
		g.reopen(t)
		if replay, replayErr := g.runs.ReserveOrJoin(t.Context(), event, set); replayErr != nil ||
			replay.Work.Fence != res.Work.Fence {
			t.Fatalf("replay after restart %+v: %v", replay.Work.Fence, replayErr)
		}
		if _, err = g.single(t, g.review, "notes"); !errors.Is(err, proof.ErrConflict) {
			t.Fatalf("singleton overlapping grouped receiver after restart: %v, want conflict", err)
		}
	})
	t.Run("fresh_group_refused", func(t *testing.T) {
		g := newGateStage(t)
		fresh := g.auth
		fresh.Fresh, fresh.FreshnessID = true, "invocation"
		_, _, err := g.reserve(
			t,
			"group",
			fresh,
			g.manual,
			[]*proofConsumer{g.manual, g.review},
			[]string{"docs", "notes"},
		)
		if !errors.Is(err, proof.ErrForbidden) {
			t.Fatalf("fresh grouped reservation: %v, want forbidden", err)
		}
	})
}

// Detached receivers and other stages never block a reservation.
func TestGroupedTaskGateOverlapIgnoresDetachedAndOtherStages(t *testing.T) {
	t.Run("detached_receiver", func(t *testing.T) {
		g := newGateStage(t)
		_, res, err := g.grouped(t)
		if err != nil || !res.Created {
			t.Fatalf("grouped reservation %+v: %v", res, err)
		}
		// DetachConsumer persists exactly this row state; its cancellation edge needs a full witness fixture.
		key, err := proof.RunConsumerKey(g.manual)
		if err != nil {
			t.Fatal(err)
		}
		proofExec(
			t,
			g.f.store,
			"UPDATE proof_run_consumers SET detached=1 WHERE work_id=$1 AND consumer_key=$2",
			res.Work.WorkID,
			[]byte(key),
		)
		if _, err = g.single(t, g.manual, "docs"); err != nil {
			t.Fatalf("singleton after detached receiver: %v", err)
		}
	})
	t.Run("other_stage", func(t *testing.T) {
		g := newGateStage(t)
		if _, res, err := g.grouped(t); err != nil || !res.Created {
			t.Fatalf("grouped reservation %+v: %v", res, err)
		}
		ordinary := g.auth
		ordinary.Access.Stage = proof.StageKey{}
		_, _, err := g.reserve(t, "ordinary", ordinary, g.manual, []*proofConsumer{g.manual}, []string{"docs"})
		if err != nil {
			t.Fatalf("ordinary singleton beside stage group: %v", err)
		}
	})
}

// After restart a grouped run recovers with each receiver owning only its own witness member.
func TestGroupedTaskGateRestoresIndependentReceivers(t *testing.T) {
	g := newGateStage(t)
	event, set := g.set(t, "group", g.auth, g.manual, []*proofConsumer{g.manual, g.review}, []string{"docs", "notes"})
	res, err := g.runs.ReserveOrJoin(t.Context(), event, set)
	if err != nil || !res.Created {
		t.Fatalf("grouped reservation %+v: %v", res, err)
	}
	g.reopen(t)
	work, err := g.runs.Recoverable(t.Context(), g.auth)
	if err != nil || len(work) != 1 {
		t.Fatalf("recover after restart: %v %v", work, err)
	}
	if len(work[0].Owners) != 2 || len(work[0].Source.Execution.GetMembers()) != 2 {
		t.Fatalf("recovered %+v, want two receivers of two members", work[0])
	}
	for _, owner := range work[0].Owners {
		want := map[string]string{"manual": "docs", "review": "notes"}[owner.Receiver.GetObligation()]
		if len(owner.Members) != 1 || owner.Members[0] != want {
			t.Fatalf("owner %s members %v, want [%s]", owner.Receiver.GetObligation(), owner.Members, want)
		}
	}
}
