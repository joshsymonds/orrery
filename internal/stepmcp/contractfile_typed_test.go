package stepmcp

import (
	"encoding/json"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// typedContractObject returns contract as a JSON object in protobuf JSON field names, as a contract file holds it.
func typedContractObject(t *testing.T, contract *v1.EpicContract) map[string]any {
	t.Helper()
	text, err := protojson.Marshal(contract)
	if err != nil {
		t.Fatalf("encode contract: %v", err)
	}
	var object map[string]any
	if err := json.Unmarshal(text, &object); err != nil {
		t.Fatalf("decode contract: %v", err)
	}
	return object
}

// TestContractRowsTypedContractFileReadsVerbAndSurvives checks that a contract file's failure verb and each premise's
// survival are read as the file states them: a verb as its word, and a survival true or false, not unset.
func TestContractRowsTypedContractFileReadsVerbAndSurvives(t *testing.T) {
	t.Parallel()
	contract := fullContract()
	contract.Failures[0].Verb = "reduce"
	contract.Premises[0].Survives = proto.Bool(false)
	contract.Premises = append(contract.Premises, &v1.EpicPremise{
		Id:       "P2",
		Text:     "Members keep their password.",
		IfWrong:  "Passkeys are the only login.",
		Survives: proto.Bool(true),
	})
	path := writeContractFixture(t, typedContractObject(t, contract), nil)

	got, _, err := readContractFile(path)
	if err != nil {
		t.Fatalf("readContractFile: %v", err)
	}
	if verb := got.GetFailures()[0].GetVerb(); verb != "reduce" {
		t.Fatalf("failure verb = %q, want %q", verb, "reduce")
	}
	if survives := got.GetPremises()[0].Survives; survives == nil || *survives {
		t.Fatalf("premise P1 survives = %v, want false", survives)
	}
	if survives := got.GetPremises()[1].Survives; survives == nil || !*survives {
		t.Fatalf("premise P2 survives = %v, want true", survives)
	}
}

// TestContractRowsTypedContractFileWithoutVerbOrSurvivesReadsAsBefore checks that a contract file that names no failure
// verb and no survival reads with the verb empty and the survival unset, as it read before either field existed.
func TestContractRowsTypedContractFileWithoutVerbOrSurvivesReadsAsBefore(t *testing.T) {
	t.Parallel()
	path := writeContractFixture(t, contractFixtureObject(t), nil)

	got, _, err := readContractFile(path)
	if err != nil {
		t.Fatalf("readContractFile: %v", err)
	}
	if verb := got.GetFailures()[0].GetVerb(); verb != "" {
		t.Fatalf("failure verb = %q, want none", verb)
	}
	if survives := got.GetPremises()[0].Survives; survives != nil {
		t.Fatalf("premise survives = %v, want unset", *survives)
	}
}
