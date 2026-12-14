package proof

import (
	"errors"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

func TestProofProtocolV1(t *testing.T) {
	for _, test := range []struct{ name, operation, request, decision, result string }{
		{"selection", "selection",
			`{"obligationIds":["o1","o2"],"manifestIds":["m"],"risks":["external state"]}`,
			`{"dispositions":[{"obligationId":"o1","action":"execute","reason":"fresh"}]}`,
			`{"batches":[{"manifestId":"m","members":["A","B"]}],"dispositions":[
				{"obligationId":"o2","state":"OUTCOME_NOT_APPLICABLE","reason":"no deployment"}]}`},
		{"applicability", "applicability",
			`{"source":{"scope":{"change":"other"}},"observationId":"obs",
			"sourceManifestId":"old","receiverManifestId":"new","required":{"basis":"main"}}`,
			`{"observationId":"obs","receiver":{"task":"T1"},"applicable":"OUTCOME_UNKNOWN",
			"differences":[{"name":"sdk","identity":"unresolved"}]}`,
			`{"receiver":{"task":"T1"},"remainingObligationIds":["o1"],"coverage":{"gaps":["sdk"]}}`},
		{"execution", "execution",
			`{"manifestId":"m","members":["A","B"],"generation":"3","consumers":[{"task":"T1"}]}`,
			`{"action":"join","attempt":{"attemptId":"p","generation":"3","wardenRequest":"w"}}`,
			`{"attempt":{"attemptId":"p","generation":"3","run":"r","check":"c"},"observationIds":["obs"]}`},
		{"recovery", "recovery",
			`{"attemptId":"p","generation":"3","interruption":"lost host","observationIds":["partial"]}`,
			`{"action":"replace","priorAttemptId":"p","expectedGeneration":"3","instructions":"resume B"}`,
			`{"priorAttemptId":"p","current":{"attemptId":"q","generation":"4"},"detached":[{"task":"T2"}]}`},
		{"verdicts", "review",
			`{"observationIds":["obs"],"expectationIds":["e"],"applicabilityId":"applied"}`,
			`{"execution":{"outcome":"OUTCOME_FAILED","actor":"runner"},
			"assertion":{"outcome":"OUTCOME_SUCCEEDED","actor":"judge","reason":"expected red"}}`,
			`{"receiver":{"task":"T1","phase":"red"},"execution":{"outcome":"OUTCOME_FAILED"},
			"assertion":{"outcome":"OUTCOME_SUCCEEDED","observationIds":["obs"],"members":["A"]}}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			const header = `{"version":1,"actor":"reviewer","requestId":"correlation","scope":{"change":"one"},`
			request := roundTrip(t, header+`"id":"ask","request":{"receiver":{"task":"T1"},"`+
				test.operation+`":`+test.request+`}}`)
			decision := roundTrip(t, header+`"id":"choice","reason":"reviewed","uncertainties":["coverage"],`+
				`"decision":{"requestRecordId":"ask","`+test.operation+`":`+test.decision+`}}`)
			result := roundTrip(t, header+`"id":"answer","result":{"decisionId":"choice","`+
				test.operation+`":`+test.result+`}}`)
			if decision.GetDecision().GetRequestRecordId() != request.GetId() ||
				result.GetResult().
					GetDecisionId() !=
					decision.GetId() || result.GetRequestId() != request.GetRequestId() {
				t.Fatal("operation lost its request or decision")
			}
		})
	}
	t.Run("mixed_members", testMixedMembers)
	t.Run("scoped_keys", testScopedKeys)
	t.Run("unsupported_version", func(t *testing.T) {
		for _, version := range []uint32{0, 2} {
			record := &Record{Version: version, Id: "future", Payload: &v1.ProofRecord_Observation_{
				Observation: &v1.ProofRecord_Observation{},
			}}
			if _, err := Encode(record); !errors.Is(err, ErrUnsupportedVersion) {
				t.Fatalf("encoded version %d: %v", version, err)
			}
			wire, err := proto.Marshal(record)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = Decode(wire); !errors.Is(err, ErrUnsupportedVersion) {
				t.Fatalf("decoded version %d: %v", version, err)
			}
		}
		if _, err := Decode([]byte{0xff}); !errors.Is(err, ErrInvalid) {
			t.Fatalf("corrupt record: %v", err)
		}
		for _, data := range []string{`{}`, `{"request":{}}`, `{"decision":{}}`, `{"result":{}}`} {
			record := new(Record)
			if err := protojson.Unmarshal([]byte(data), record); err != nil {
				t.Fatal(err)
			}
			record.Version, record.Id = 1, "incomplete"
			if _, err := Encode(record); !errors.Is(err, ErrInvalid) {
				t.Fatalf("accepted empty payload %s: %v", data, err)
			}
		}
	})
}

func roundTrip(t *testing.T, fixture string) *Record {
	t.Helper()
	want := new(Record)
	if err := protojson.Unmarshal([]byte(fixture), want); err != nil {
		t.Fatal(err)
	}
	wire, err := Encode(want)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Decode(wire)
	if err != nil || !proto.Equal(got, want) {
		t.Fatalf("round trip %s: %v, %v", fixture, got, err)
	}
	return got
}

func testMixedMembers(t *testing.T) {
	manifest := roundTrip(t, `{"version":1,"id":"inputs","manifest":{
		"selectionBases":[{"name":"base","identity":"first"}],"toolchain":[{"name":"compiler","identity":"v2"}],
		"config":[{"name":"project","sha256":"digest"}],"external":[{"name":"sdk","state":"OUTCOME_UNKNOWN"}],
		"requestedOverlays":[{"path":"a"}],"actualOverlays":[{"path":"b"}]}}`)
	obs := roundTrip(t, `{"version":1,"id":"obs","state":"OUTCOME_MIXED","observation":{
		"manifestId":"inputs","attemptId":"p","exitCode":0,"integrity":"OUTCOME_SUCCEEDED",
		"cost":{"elapsedMicros":"0"},"members":[{"name":"A","state":"OUTCOME_SUCCEEDED"},
		{"name":"B","state":"OUTCOME_MISSING","reason":"no report"}]}}`)
	cost := obs.GetObservation().GetCost()
	if cost.ElapsedMicros == nil || cost.CpuMicros != nil || cost.UsdMicros != nil ||
		obs.GetObservation().GetManifestId() != manifest.GetId() {
		t.Fatal("lost input identity or confused unknown cost with measured zero")
	}
	const prefix = `{"version":1,"result":{"decisionId":"review-`
	first := roundTrip(t, prefix+`A","review":{"receiver":{"task":"T1","slot":0},
		"execution":{"outcome":"OUTCOME_SUCCEEDED"},"assertion":{"outcome":"OUTCOME_SUCCEEDED",
		"observationIds":["obs"],"members":["A"]}}},"id":"first"}`).GetResult().GetReview()
	second := roundTrip(t, prefix+`B","review":{"receiver":{"task":"T1","slot":1},
		"execution":{"outcome":"OUTCOME_SUCCEEDED"},"assertion":{"outcome":"OUTCOME_MISSING",
		"observationIds":["obs"],"members":["B"]}}},"id":"second","supersedesIds":["prior"]}`).GetResult().GetReview()
	if first.Assertion.ObservationIds[0] != obs.Id || second.Assertion.ObservationIds[0] != obs.Id ||
		first.Execution.Outcome != second.Execution.Outcome || first.Assertion.Outcome == second.Assertion.Outcome {
		t.Fatal("shared output lost independent verdicts")
	}
}

func testScopedKeys(t *testing.T) {
	base := &v1.ProofRecord_Consumer{
		Scope: &v1.ProofRecord_Scope{
			Original:   &v1.ProofRecord_Agreement{Contract: "contract", Version: 1, Plan: 1},
			Effective:  &v1.ProofRecord_Agreement{Contract: "contract", Version: 3, Plan: 4},
			Authorized: &v1.ProofRecord_Agreement{Contract: "contract", Version: 2, Plan: 3},
			Change:     "one", Repository: "repo", Target: "main", Candidate: "revision",
		},
		Requirement: "R1", Task: "T1", TaskVersion: 1, TaskTry: 2, Slot: proto.Uint32(0),
		Phase: "green", Obligation: "batch", Expectation: "A",
	}
	seen := make(map[string]bool)
	for _, vary := range []func(*v1.ProofRecord_Consumer){
		func(*v1.ProofRecord_Consumer) {},
		func(c *v1.ProofRecord_Consumer) { c.Scope.Change = "two" },
		func(c *v1.ProofRecord_Consumer) { c.Scope.Repository = "other" },
		func(c *v1.ProofRecord_Consumer) { c.Scope.Target = "stable" },
		func(c *v1.ProofRecord_Consumer) { c.Scope.Candidate = "new" },
		func(c *v1.ProofRecord_Consumer) { c.Scope.Original.Contract = "different" },
		func(c *v1.ProofRecord_Consumer) { c.Scope.Effective.Version++ },
		func(c *v1.ProofRecord_Consumer) { c.Scope.Effective.Plan++ },
		func(c *v1.ProofRecord_Consumer) { c.Scope.Authorized.Plan++ },
		func(c *v1.ProofRecord_Consumer) { c.TaskVersion++ },
		func(c *v1.ProofRecord_Consumer) { c.TaskTry++ },
		func(c *v1.ProofRecord_Consumer) { c.Slot = nil },
		func(c *v1.ProofRecord_Consumer) { c.Slot = proto.Uint32(1) },
		func(c *v1.ProofRecord_Consumer) { c.Phase = "red" },
		func(c *v1.ProofRecord_Consumer) { c.Obligation = "other" },
		func(c *v1.ProofRecord_Consumer) { c.Expectation = "B" },
	} {
		consumer := proto.CloneOf(base)
		vary(consumer)
		key, err := ConsumerKey(consumer)
		if err != nil || seen[key] {
			t.Fatalf("key collision or error for %v: %v", consumer, err)
		}
		seen[key] = true
	}
	if _, err := ConsumerKey(&v1.ProofRecord_Consumer{Task: "T1"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unscoped key: %v", err)
	}
}
