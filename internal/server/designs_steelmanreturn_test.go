package server_test

import (
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// steelmanReturnDesign is the invented design the steelman return tests store their steps on, and steelmanReturnStep
// the invented step id of the steelman step each test stores.
const (
	steelmanReturnDesign = "design-steelmanreturn"
	steelmanReturnStep   = "step-steelmanreturn"
)

// steelmanReturnDiscovery is a counted discovery return with every field a discovery pass holds: one finding whose
// affected rows name R2 and F1, and what the pass did not inspect.
const steelmanReturnDiscovery = `{"status":"done","pass":"discovery","verdict":"REVISE",` +
	`"strongest_case":"the intake holds","strongest_alternative":"a batch queue",` +
	`"findings":[{"id":"S1","contract":"contract-intake","impact":"the batch misses a window",` +
	`"evidence":"batch.go:12","change":"name the window",` +
	`"affects":[{"contract":"contract-intake","row":"R2"},{"contract":"contract-intake","row":"F1"}]}],` +
	`"not_inspected":"the mobile client",` +
	`"evidence_and_coverage":"read the intake package"}`

// steelmanReturnClosure is a counted closure return with every field a closure pass holds: a ledger word, a concern
// with its evidence, change and affected row, what the pass asks of the conversation and what it did not inspect.
const steelmanReturnClosure = `{"status":"done","pass":"closure","verdict":"CHANGE_INDUCED_CONCERN",` +
	`"ledger":[{"id":"S1","word":"satisfied","note":"R2 names the window"}],` +
	`"concerns":[{"id":"C1","contract":"contract-intake","text":"the window moved to R2",` +
	`"evidence":"R2 names five minutes","change":"name the window in P1",` +
	`"affects":[{"contract":"contract-intake","row":"P1"}]}],` +
	`"not_inspected":"the retry path","asks_for":"revise P1 to name the window",` +
	`"evidence_and_coverage":"read the revision"}`

// steelmanReturnBlocked is a BLOCKED discovery return, which names what it was blocked on.
const steelmanReturnBlocked = `{"status":"blocked","pass":"discovery","verdict":"BLOCKED",` +
	`"not_inspected":"the store schema","blocked_on":"the Intent section is missing",` +
	`"evidence_and_coverage":"read the draft only"}`

// steelmanReturnOlderDiscovery and steelmanReturnOlderClosure are returns stored before the pass named its new fields:
// a discovery finding with no affected rows, and a closure concern with no evidence, change or affected rows.
const (
	steelmanReturnOlderDiscovery = `{"status":"done","pass":"discovery","verdict":"REVISE",` +
		`"strongest_case":"the draft holds","strongest_alternative":"a queue",` +
		`"findings":[{"id":"S1","contract":"R1","impact":"impact of S1","evidence":"evidence of S1",` +
		`"change":"change S1"}],` +
		`"evidence_and_coverage":"read the repository"}`
	steelmanReturnOlderClosure = `{"status":"done","pass":"closure","verdict":"STILL_OPEN",` +
		`"ledger":[{"id":"S1","word":"not_satisfied","note":"R1 is unchanged"}],` +
		`"concerns":[{"id":"C1","contract":"R1","text":"the window moved"}],` +
		`"evidence_and_coverage":"read the revision"}`
)

// getSteelmanReturnStep stores result as the kept return of a steelman step of kind on steelmanReturnDesign, in a new
// store, and returns the one step Designs.Get serves for the design through a real stage service.
func getSteelmanReturnStep(t *testing.T, kind, result string) *orreryv1.DesignStep {
	t.Helper()
	st, path := openContractStore(t)
	if err := st.CreateDesign(t.Context(), store.Design{
		ID: steelmanReturnDesign, Title: "Steelman return design", Conversation: designSession,
		Created: time.Unix(designAnswerTime, 0),
	}); err != nil {
		t.Fatalf("CreateDesign: %v", err)
	}
	seedDesignStep(t, st, store.DesignStep{
		Step: steelmanReturnStep, Design: steelmanReturnDesign, Kind: kind, Subject: "steelman packet",
	}, result)
	client := designsClient(t, designsAnswerHandler(t, store.NewReader(path), serveStageEngine(t, st)))

	get, err := client.Get(t.Context(), connect.NewRequest(&orreryv1.DesignsGetRequest{Id: steelmanReturnDesign}))
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	steps := get.Msg.GetStage().GetSteps()
	if len(steps) != 1 {
		t.Fatalf("Get steps = %d, want 1", len(steps))
	}
	return steps[0]
}

// TestSteelmanReturnServedThroughDesignsGet checks that Designs.Get serves a steelman pass's whole return typed on its
// step, for a discovery return, a closure return and a BLOCKED return, and that a return stored before the new fields
// serves them empty.
func TestSteelmanReturnServedThroughDesignsGet(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, kind, result string
		want               *orreryv1.DesignSteelmanReturn
	}{
		{
			name: "discovery return", kind: store.StepDiscovery, result: steelmanReturnDiscovery,
			want: &orreryv1.DesignSteelmanReturn{
				Status: "done", Pass: "discovery", Verdict: "REVISE",
				StrongestCase: "the intake holds", StrongestAlternative: "a batch queue",
				EvidenceAndCoverage: "read the intake package", NotInspected: "the mobile client",
				Findings: []*orreryv1.DesignSteelmanFinding{{
					Id: "S1", Contract: "contract-intake", Impact: "the batch misses a window",
					Evidence: "batch.go:12", Change: "name the window",
					Affects: []*orreryv1.DesignRowRef{
						{Contract: "contract-intake", Row: "R2"},
						{Contract: "contract-intake", Row: "F1"},
					},
				}},
			},
		},
		{
			name: "closure return", kind: store.StepClosure, result: steelmanReturnClosure,
			want: &orreryv1.DesignSteelmanReturn{
				Status: "done", Pass: "closure", Verdict: "CHANGE_INDUCED_CONCERN",
				EvidenceAndCoverage: "read the revision", NotInspected: "the retry path",
				AsksFor: "revise P1 to name the window",
				Ledger: []*orreryv1.DesignSteelmanWord{{
					Id: "S1", Word: "satisfied", Note: "R2 names the window",
				}},
				Concerns: []*orreryv1.DesignSteelmanConcern{{
					Id: "C1", Contract: "contract-intake", Text: "the window moved to R2",
					Evidence: "R2 names five minutes", Change: "name the window in P1",
					Affects: []*orreryv1.DesignRowRef{{Contract: "contract-intake", Row: "P1"}},
				}},
			},
		},
		{
			name: "blocked return", kind: store.StepDiscovery, result: steelmanReturnBlocked,
			want: &orreryv1.DesignSteelmanReturn{
				Status: "blocked", Pass: "discovery", Verdict: "BLOCKED",
				EvidenceAndCoverage: "read the draft only", NotInspected: "the store schema",
				BlockedOn: "the Intent section is missing",
			},
		},
		{
			name: "older discovery return", kind: store.StepDiscovery, result: steelmanReturnOlderDiscovery,
			want: &orreryv1.DesignSteelmanReturn{
				Status: "done", Pass: "discovery", Verdict: "REVISE",
				StrongestCase: "the draft holds", StrongestAlternative: "a queue",
				EvidenceAndCoverage: "read the repository",
				Findings: []*orreryv1.DesignSteelmanFinding{{
					Id: "S1", Contract: "R1", Impact: "impact of S1", Evidence: "evidence of S1", Change: "change S1",
				}},
			},
		},
		{
			name: "older closure return", kind: store.StepClosure, result: steelmanReturnOlderClosure,
			want: &orreryv1.DesignSteelmanReturn{
				Status: "done", Pass: "closure", Verdict: "STILL_OPEN",
				EvidenceAndCoverage: "read the revision",
				Ledger: []*orreryv1.DesignSteelmanWord{{
					Id: "S1", Word: "not_satisfied", Note: "R1 is unchanged",
				}},
				Concerns: []*orreryv1.DesignSteelmanConcern{{Id: "C1", Contract: "R1", Text: "the window moved"}},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			step := getSteelmanReturnStep(t, tc.kind, tc.result)
			if got := step.GetSteelman(); !proto.Equal(got, tc.want) {
				t.Fatalf("Steelman = %v, want %v", got, tc.want)
			}
		})
	}
}
