//go:build proofreplay

package integration_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/interpret"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/stepmcp"
	"github.com/joshsymonds/orrery/internal/store"
)

type judgmentClient struct{ traceTransport }

func (c judgmentClient) Get(
	ctx context.Context,
	q *connect.Request[v1.ProofsGetRequest],
) (*connect.Response[v1.ProofsGetResponse], error) {
	return c.client.Get(ctx, traceSession(q.Msg, c.caller))
}

func (c judgmentClient) ReadProofs(
	ctx context.Context,
	_ proof.Access,
	q *v1.ProofsGetRequest,
) (*v1.ProofsGetResponse, error) {
	page, err := c.Get(ctx, connect.NewRequest(q))
	if err != nil {
		return nil, err
	}
	return page.Msg, nil
}

func (c judgmentClient) pages(t *testing.T, section string, size uint32) []*v1.ProofsGetResponse_Entry {
	t.Helper()
	query := stepmcp.ProofQuery{Change: traceProducer, Context: section, PageSize: size}
	var entries []*v1.ProofsGetResponse_Entry
	for i := 1; ; i++ {
		raw, err := query.Read(t.Context(), c)
		traceCheck(t, err)
		page := new(v1.ProofsGetResponse)
		traceCheck(t, protojson.Unmarshal([]byte(raw), page))
		if page.Context.Availability != traceOK || query.Snapshot != "" && page.Snapshot != query.Snapshot {
			t.Fatal(page)
		}
		entries = append(entries, page.Context.Entries...)
		t.Logf(
			"proof_get %s page %d entries %d more=%t",
			section,
			i,
			len(page.Context.Entries),
			page.Continuation != "",
		)
		if page.Continuation == "" {
			return entries
		}
		query.Snapshot, query.Continuation = page.Snapshot, page.Continuation
	}
}

func (r *traceReplay) judgmentRecords(t *testing.T, s *store.Store, c *v1.ProofRecord_Consumer) proof.Receipt {
	p := r.producer
	traceCheck(t, s.PauseEpic(t.Context(), p.scope.Change, store.Maker{By: store.MakerOwner}, r.at))
	r.task(t, p)
	nodes := r.definitions(t, p, "suite", c)
	m := nodes[1].GetManifest()
	m.SelectionBases = []*v1.ProofRecord_Input{{Name: "original", Identity: p.scope.Base, State: traceOK}}
	m.Dependencies = []*v1.ProofRecord_Input{
		{Name: "runner", Identity: "v1", State: traceOK},
		{Name: "late", Identity: "v2", Provenance: "toolchain lock changed", State: traceOK},
	}
	m.Coverage = &v1.ProofRecord_Coverage{
		Basis:   "candidate",
		Members: []string{"sibling", "context"},
		Gaps:    []string{"manual heading"},
	}
	m.Digest = ""
	m.Digest = traceHash([]byte(traceJSON(t, m)))
	nodes = append(nodes, r.capture(t, s, p, c, "suite-manifest", "aa01")...)
	prior := r.append(t, s, "suite", 0, nodes...)
	focused := proto.CloneOf(nodes[1])
	focused.Id = "focused-manifest"
	focused.Reason = "Focused coverage also checks the manual heading"
	detail := focused.GetManifest()
	detail.Coverage.Members = append(detail.Coverage.Members, "manual heading")
	detail.Coverage.Gaps = nil
	detail.Digest = ""
	detail.Digest = traceHash([]byte(traceJSON(t, detail)))
	prior = r.append(t, s, "focused", prior.Sequence, focused)
	for i, exit := range []int{1, 0} {
		id := fmt.Sprintf("batch-%d", i)
		check := store.NodeCheck{
			ID:       id,
			Epic:     p.scope.Change,
			Revision: p.scope.Candidate,
			Argv:     m.Argv,
			Gate:     "shutdown",
		}
		traceCheck(t, s.AddNodeCheck(t.Context(), check, r.at))
		cost := int64(9000000 + i)
		traceCheck(
			t,
			s.EndNodeCheck(t.Context(), id, store.NodeCheckEnd{Exit: exit, Cost: &store.GateCost{CPUUsec: cost}}, r.at),
		)
		attempt := r.node(p.scope, id+"-attempt", "Run shutdown checks")
		attempt.Payload = &v1.ProofRecord_Attempt_{
			Attempt: &v1.ProofRecord_Attempt{
				AttemptId:  attempt.Id,
				Generation: int64(i + 1),
				ManifestId: nodes[1].Id,
				Check:      id,
				Host:       p.pin.Host,
				Consumers:  []*v1.ProofRecord_Consumer{c},
			},
		}
		if i > 0 {
			attempt.SupersedesIds = []string{"batch-0-attempt"}
			attempt.Reason = "Retry after missing shutdown report"
		}
		obs := r.node(p.scope, id+"-obs", "Check measurement")
		observation := &v1.ProofRecord_Observation{
			AttemptId:  attempt.Id,
			ManifestId: nodes[1].Id,
			ExitCode:   proto.Int32(int32(exit)),
			Integrity:  traceOK,
			Cost:       &v1.ProofRecord_Cost{CpuMicros: &cost, MeasuredBy: "node check " + id},
		}
		if exit != 0 {
			obs.State = v1.ProofRecord_OUTCOME_FAILED
			observation.Members = []*v1.ProofRecord_Member{
				{Name: "context", State: obs.State, Reason: "missing shutdown report"},
			}
		}
		obs.Payload = &v1.ProofRecord_Observation_{Observation: observation}
		prior = r.append(t, s, id, prior.Sequence, attempt, obs)
	}
	return prior
}

type controlledSelection struct {
	t      *testing.T
	answer *proof.SelectionReturn
}

func (m controlledSelection) Select(ctx context.Context, in proof.SelectionInput) (*proof.SelectionReturn, error) {
	role := in.Context
	if len(in.Obligations) != 1 || len(in.Manifests) != 2 || role == nil || role.Role != "verification" ||
		role.Query.GetChange() != traceProducer || role.Query.GetContext().GetSection() != "index" ||
		role.Query.GetSnapshot() == "" || role.Index.GetSnapshot() != role.Query.Snapshot ||
		role.Index.GetContext().GetAvailability() != traceOK || len(role.Index.Context.Entries) == 0 {
		return nil, proof.ErrInvalid
	}
	checkChangeGuide(m.t, role.Priorities, "duration and prior success alone never establish equivalence")
	m.t.Logf(
		"selection %s change=%s index=%d snapshot=%.12s",
		role.Role,
		role.Query.GetChange(),
		len(role.Index.Context.Entries),
		role.Query.Snapshot,
	)
	pageIndex, err := role.Page(ctx, "index", "", "")
	if err != nil {
		return nil, err
	}
	if !proto.Equal(pageIndex, role.Index) {
		return nil, proof.ErrInvalid
	}
	page, err := in.Context.Page(ctx, "history", "", "")
	if err != nil {
		return nil, err
	}
	if len(page.Context.Entries) != 3 || page.Context.Entries[1].GetHistory().Failure == "" {
		return nil, proof.ErrInvalid
	}
	return m.answer, nil
}

func (r *traceReplay) selectRecorded(
	t *testing.T,
	s *store.Store,
	client judgmentClient,
	c *v1.ProofRecord_Consumer,
	prior proof.Receipt,
	id string,
	model proof.Selector,
) proof.Receipt {
	req := r.node(c.Scope, id, "Prove shutdown with independent control")
	req.Payload = &v1.ProofRecord_Request_{
		Request: &v1.ProofRecord_Request{
			Receiver: c,
			Operation: &v1.ProofRecord_Request_Selection{
				Selection: &v1.ProofRecord_Selection{
					ObligationIds: []string{"stop-claim"},
					ManifestIds:   []string{"suite-manifest", "focused-manifest"},
				},
			},
		},
	}
	write := proof.Append{Version: 1, Scope: c.Scope, Actor: r.actor, WriteID: id, Previous: prior.Sequence}
	access := proof.Access{Principal: proof.Principal{Kind: "session", ID: r.actor}}
	receipt, err := interpret.SelectProofs(t.Context(), client, access, s, write, req, kinds.SelectionFloor{}, model)
	traceCheck(t, err)
	for _, key := range []string{id, id + "-decision", id + "-result"} {
		var data []byte
		traceCheck(
			t,
			r.db.QueryRowContext(t.Context(), "SELECT record_pb FROM proof_records WHERE id=$1", key).Scan(&data),
		)
		record, decodeErr := proof.Decode(data)
		traceCheck(t, decodeErr)
		if record.Actor != r.actor || record.RequestId != id || record.State != v1.ProofRecord_OUTCOME_PENDING {
			t.Fatal(record)
		}
		if key == id && !proto.Equal(record.GetRequest(), req.GetRequest()) {
			t.Fatal(record)
		}
		if key != id {
			ds := record.GetDecision().GetSelection().GetDispositions()
			if key == id+"-result" {
				selected := record.GetResult().GetSelection()
				ds = selected.GetDispositions()
				if id == "missing" {
					if len(selected.Batches) != 0 || len(ds[0].Uncertainties) == 0 {
						t.Fatal("unavailable choice lost its gap", selected)
					}
				} else {
					want := "suite-manifest"
					if id == "overlap" {
						want = "focused-manifest"
					}
					if len(selected.Batches) != 1 || selected.Batches[0].ManifestId != want ||
						!proto.Equal(selected.Batches[0].Consumers[0], c) {
						t.Fatal(selected)
					}
					t.Log("selected", selected.Batches[0].ManifestId, "for", c.ConsumerId)
				}
			}
			if len(ds) != 1 || ds[0].Action != "run" || ds[0].Reason == "" || ds[0].ObligationId != "stop-claim" {
				t.Fatal(record)
			}
			t.Log(key, ds[0])
		}
	}
	return receipt
}

func checkChangeGuide(t *testing.T, prompt string, extra ...string) {
	t.Helper()
	facts := []string{
		"Intelligence over deterministic decision making",
		"parallel with interfaces",
		"Keeping prompts and context sizes small",
		"materiality judgment",
		"plan_get",
		"red, green",
		"least costly sufficient evidence",
		"failures, retries, changed inputs",
		"independent controls and fresh runs",
		"proof_get with change=" + traceProducer,
		"recordId",
		"primary slot 0",
	}
	checkGuidance(t, prompt, append(facts, extra...)...)
}

func checkGuidance(t *testing.T, prompt string, facts ...string) {
	t.Helper()
	observations := strings.Join(facts, ", ")
	facts = append(
		facts,
		"2026-12-11",
		"2026-12-12",
		"2026-12-13",
		"integration gates moving faster",
		"combined regression safety",
		"proof_get",
		"context=index",
	)
	missing := func(input string) string {
		for _, fact := range facts {
			if !strings.Contains(input, fact) {
				return fact
			}
		}
		return ""
	}
	if gap := missing(prompt); gap != "" {
		t.Fatalf("missing %q", gap)
	}
	for _, remove := range []string{"combined regression safety", "proof_get", facts[0]} {
		if missing(strings.ReplaceAll(prompt, remove, "")) == "" {
			t.Fatalf("accepted missing %q", remove)
		}
	}
	t.Logf("%s verified %s, combined regression safety, proof_get context=index", t.Name(), observations)
}
