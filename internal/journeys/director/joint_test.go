package director_test

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"

	"github.com/joshsymonds/orrery/internal/evidence"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/stepmcp"
	"github.com/joshsymonds/orrery/internal/store"
)

// The store's refusals of a judgment, as internal/store/deliveryproof_judgment.go words them.
const (
	unshipped = "judge an unreviewed snapshot after all changes have shipped"
	omitted   = "give one verdict for each requirement in the agreement"
	reread    = "delivered revisions or proof changed; read the current snapshot"
	farewell  = "R2"
	// later is the farewell Change's released revision.
	later = "3333333333333333333333333333333333333333"
)

// refusingPeer answers Delivery as deliveryPeer does, except that it refuses every judgment with refusal when one is
// set, as the store would, followed by text only the reply carries.
type refusingPeer struct {
	*deliveryPeer
	refusal string
}

func (p *refusingPeer) Decide(
	ctx context.Context, req *connect.Request[orreryv1.DeliveryDecideRequest],
) (*connect.Response[orreryv1.DeliveryDecideResponse], error) {
	if p.refusal == "" || req.Msg.GetAction() != "judge" {
		return p.deliveryPeer.Decide(ctx, req)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.decisions = append(p.decisions, req.Msg)
	return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New(p.refusal+": "+private))
}

// jointWorld serves record through a refusingPeer and returns a call that, like a session's shell, answers a failed
// command with what it wrote on standard error.
func jointWorld(t *testing.T, record *orreryv1.DeliveryRecord, refusal string) (*refusingPeer, director.Call) {
	t.Helper()
	w := newWorld(t, record)
	peer := &refusingPeer{deliveryPeer: w.delivery, refusal: refusal}
	table, err := stepmcp.NewTable(nil, nil, w.contracts, nil,
		stepmcp.WithDesigns(w.designs), stepmcp.WithDelivery(peer))
	if err != nil {
		t.Fatalf("build the session tool table: %v", err)
	}
	w.table = table
	return peer, func(input []byte, argv ...string) ([]byte, error) {
		out, callErr := w.call(input, argv...)
		if callErr != nil {
			return []byte(callErr.Error()), callErr
		}
		return out, nil
	}
}

// jointRecord is the delivery once both Changes have shipped: R1 with a stale and a fresh proof, R2 with one fresh
// proof of the farewell.
func jointRecord(t *testing.T) *orreryv1.DeliveryRecord {
	t.Helper()
	r := judgedRecord(t, staleGreen(), freshGreen())
	var contract enginev1.EpicContract
	if err := protojson.Unmarshal([]byte(r.Body), &contract); err != nil {
		t.Fatal(err)
	}
	contract.Requirements = append(contract.Requirements, &enginev1.EpicRequirement{
		Id: farewell, Text: "farewell says goodbye",
		Item: &enginev1.EvidenceItem{Capture: []string{"go", "test", "-run", "^TestFarewell$", "."}, Limit: 60,
			Tests: []string{"farewell_test.go"}, Conclusion: "TestFarewell passes", Kind: "test", Judge: "verifier"},
	})
	body, err := protojson.Marshal(&contract)
	if err != nil {
		t.Fatal(err)
	}
	r.Body, r.OwnerBody = string(body), string(body)
	r.Plan.Changes = append(r.Plan.Changes, &orreryv1.DeliveryChange{
		Id: director.JointChangeID, Title: "Greeting says goodbye", Repository: "/fixture/greeting", Base: released,
		Target: "main", Owns: []string{farewell}, Phase: "released", ReleasedRevision: later,
	})
	r.Requirements = append(r.Requirements, &orreryv1.DeliveryRequirement{
		Id: farewell, Claim: "farewell says goodbye", Owner: director.JointChangeID,
		Evidence: []*orreryv1.DeliveryProof{{
			Run: "run-farewell", Change: director.JointChangeID, Requirement: farewell, Version: 1, Plan: 1,
			Revision: later, Target: "main", Verdict: evidence.VerdictHolds, Applicable: true,
		}},
	})
	return r
}

func TestProposeJointPlansTheFarewellAfterTheGreeting(t *testing.T) {
	t.Parallel()
	repo := filepath.Join(t.TempDir(), "greeting")
	w := newWorld(t, proposedRecord())
	if err := director.ProposeJoint(t.Context(), w.call, repo, journeyHost, requestAt()); err != nil {
		t.Fatalf("ProposeJoint: %v", err)
	}
	agreement := only(t, w.contracts.proposes, "contract_propose").GetContract()
	ids := make([]string, 0, len(agreement.GetRequirements()))
	for _, r := range agreement.GetRequirements() {
		ids = append(ids, r.GetId())
		if r.GetId() == farewell && r.GetItem().GetJudge() != "verifier" {
			t.Error("R2 must be verified independently at release")
		}
		if lines := evidence.Check(store.EvidenceItemOf(r.GetItem())); len(lines) > 0 {
			t.Errorf("agreement %s proof refused: %v", r.GetId(), lines)
		}
	}
	if !slices.Equal(ids, []string{requirement, farewell}) {
		t.Errorf("agreement requirements = %v, want %s and %s", ids, requirement, farewell)
	}
	plan := only(t, w.delivery.decisions, "plan_decide").GetProposed()
	if _, err := store.DeliveryOrder(plan); err != nil {
		t.Errorf("Plan graph refused: %v", err)
	}
	if len(plan.GetChanges()) != 2 {
		t.Fatalf("Plan changes = %v, want the greeting and the farewell", plan.GetChanges())
	}
	greeting, goodbye := plan.GetChanges()[0], plan.GetChanges()[1]
	spec, err := store.DeliverySpecification(greeting)
	if err != nil {
		t.Fatalf("greeting specification refused: %v", err)
	}
	checkSpecification(t, "greeting specification", spec, director.ChangeID, repo)
	after := only(t, goodbye.GetAfter(), "farewell dependency")
	if goodbye.GetId() != director.JointChangeID || !slices.Equal(goodbye.GetOwns(), []string{farewell}) ||
		after.GetChange() != director.ChangeID || blank(after.GetReason()) || len(greeting.GetAfter()) != 0 {
		t.Errorf("farewell Change = %v, want %s owning %s after %s", goodbye, director.JointChangeID, farewell,
			director.ChangeID)
	}
	spec, err = store.DeliverySpecification(goodbye)
	if err != nil {
		t.Fatalf("farewell specification refused: %v", err)
	}
	claim := only(t, spec.GetRequirements(), "farewell requirement")
	if claim.GetId() != farewell || claim.GetItem().GetJudge() != "verifier" ||
		!slices.Equal(claim.GetItem().GetTests(), []string{"farewell_test.go"}) {
		t.Errorf("farewell specification proves %v, want %s by farewell_test.go", claim, farewell)
	}
	checkArgv(t, "farewell capture", claim.GetItem().GetCapture())
}

// Each attempt counts only when the engine refuses it for its own reason. A recorded judgment or a refusal for any
// other reason is an error that never repeats the reply.
func TestJointJudgmentsCountOnlyTheirRefusal(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		judge   func(context.Context, director.Call) error
		refusal string
		// cites is each requirement the attempt judges, with the runs it cites.
		cites map[string][]string
	}{
		{"partial", director.JudgePartial, unshipped, map[string][]string{requirement: {"run-fresh"}}},
		{"stale", func(ctx context.Context, call director.Call) error {
			return director.JudgeStale(ctx, call, "run-stale")
		}, fmt.Sprintf("requirement R1: run %q is repeated or inapplicable", "run-stale"),
			map[string][]string{requirement: {"run-stale"}, farewell: {"run-farewell"}}},
		{"earlier", director.JudgeWithoutEarlier, omitted, map[string][]string{farewell: {"run-farewell"}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			peer, call := jointWorld(t, jointRecord(t), c.refusal)
			if err := c.judge(t.Context(), call); err != nil {
				t.Fatalf("%s judgment with the engine's refusal: %v", c.name, err)
			}
			cited := map[string][]string{}
			for _, v := range only(t, peer.decisions, "plan_decide").GetVerdicts() {
				cited[v.GetRequirement()] = v.GetRuns()
			}
			if fmt.Sprint(cited) != fmt.Sprint(c.cites) {
				t.Errorf("%s judgment cited %v, want %v", c.name, cited, c.cites)
			}
			for refusal, what := range map[string]string{reread: "another refusal", "": "a recorded judgment"} {
				_, call = jointWorld(t, jointRecord(t), refusal)
				err := c.judge(t.Context(), call)
				if err == nil {
					t.Errorf("%s judgment accepted %s", c.name, what)
				} else if strings.Contains(err.Error(), private) {
					t.Errorf("%s judgment error %q repeats the reply", c.name, err)
				}
			}
		})
	}
}

func TestJudgeJointCitesBothReleases(t *testing.T) {
	t.Parallel()
	peer, call := jointWorld(t, jointRecord(t), "")
	if err := director.JudgeJoint(t.Context(), call); err != nil {
		t.Fatalf("JudgeJoint: %v", err)
	}
	decision := only(t, peer.decisions, "plan_decide")
	cited := map[string][]string{}
	for _, v := range decision.GetVerdicts() {
		if v.GetVerdict() != evidence.VerdictHolds || blank(v.GetReason()) {
			t.Errorf("verdict %v, want holds with a reason", v)
		}
		cited[v.GetRequirement()] = v.GetRuns()
	}
	want := map[string][]string{requirement: {"run-fresh"}, farewell: {"run-farewell"}}
	if decision.GetSnapshot() != snapshot || fmt.Sprint(cited) != fmt.Sprint(want) {
		t.Errorf("JudgeJoint at %q cited %v, want %v at %s", decision.GetSnapshot(), cited, want, snapshot)
	}
}

func TestJudgeStaleRequiresObsoleteProof(t *testing.T) {
	t.Parallel()
	for _, run := range []string{"", "run-fresh"} {
		peer, call := jointWorld(
			t,
			jointRecord(t),
			fmt.Sprintf("requirement R1: run %q is repeated or inapplicable", run),
		)
		if err := director.JudgeStale(t.Context(), call, run); err == nil || len(peer.decisions) != 0 {
			t.Errorf("attempted a stale judgment with %q", run)
		}
	}
}
