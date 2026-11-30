package enginehost

import (
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// survivalText names a premise's survival flag: unset, true or false.
func survivalText(survives *bool) string {
	switch {
	case survives == nil:
		return "unset"
	case *survives:
		return "true"
	default:
		return "false"
	}
}

// TestEpicRowsTypedCreateStoresAndGetServesFailureVerbAndPremiseSurvival: a contract that names a failure's verb and
// whether its premises survive creates an epic whose rows hold them, and GetEpic serves them.
func TestEpicRowsTypedCreateStoresAndGetServesFailureVerbAndPremiseSurvival(t *testing.T) {
	t.Parallel()
	st := epicTestStore(t)
	client := newEpicsClient(t, startEpicServer(t, st))
	repo := stepGitTestRepo(t)
	req := fullEpicRequest(repo, epicServiceID)
	req.Contract.Failures[0].Verb = "prevent"
	req.Contract.Failures[1].Verb = "accept"
	req.Contract.Premises[0].Survives = proto.Bool(true)
	req.Contract.Premises[1].Survives = proto.Bool(false)

	stored := createEpicOK(t, st, client, req)
	got := getEpicOK(t, client)
	if !proto.Equal(got, stored) {
		t.Fatalf("GetEpic = %v, want the created epic %v", got, stored)
	}
	for _, served := range []*v1.EpicContract{stored.GetContract(), got.GetContract()} {
		if verb := served.GetFailures()[0].GetVerb(); verb != "prevent" {
			t.Errorf("failure F1 verb = %q, want prevent", verb)
		}
		if verb := served.GetFailures()[1].GetVerb(); verb != "accept" {
			t.Errorf("failure F2 verb = %q, want accept", verb)
		}
		if survives := survivalText(served.GetPremises()[0].Survives); survives != "true" {
			t.Errorf("premise P1 survives = %s, want true", survives)
		}
		if survives := survivalText(served.GetPremises()[1].Survives); survives != "false" {
			t.Errorf("premise P2 survives = %s, want false", survives)
		}
	}

	row, err := st.Epic(t.Context(), epicServiceID)
	if err != nil {
		t.Fatalf("store Epic: %v", err)
	}
	if verb := row.Failures[0].Verb; verb != "prevent" {
		t.Errorf("stored failure F1 verb = %q, want prevent", verb)
	}
	if survives := survivalText(row.Premises[1].Survives); survives != "false" {
		t.Errorf("stored premise P2 survives = %s, want false", survives)
	}
}

// TestEpicRowsTypedContractNamingNeitherStoresAndServesAsBefore: a contract that names no verb and no survival creates
// an epic whose failures have no verb and whose premises say nothing of survival, and whose responses stand as the
// contract wrote them.
func TestEpicRowsTypedContractNamingNeitherStoresAndServesAsBefore(t *testing.T) {
	t.Parallel()
	st := epicTestStore(t)
	client := newEpicsClient(t, startEpicServer(t, st))
	repo := stepGitTestRepo(t)

	stored := createEpicOK(t, st, client, fullEpicRequest(repo, epicServiceID))
	got := getEpicOK(t, client)
	if !proto.Equal(got, stored) {
		t.Fatalf("GetEpic = %v, want the created epic %v", got, stored)
	}
	for _, served := range []*v1.EpicContract{stored.GetContract(), got.GetContract()} {
		if verb := served.GetFailures()[0].GetVerb(); verb != "" {
			t.Errorf("failure F1 verb = %q, want none", verb)
		}
		if response := served.GetFailures()[0].GetResponse(); response != "Synthetic response one." {
			t.Errorf("failure F1 response = %q, want the contract's own", response)
		}
		if survives := survivalText(served.GetPremises()[0].Survives); survives != "unset" {
			t.Errorf("premise P1 survives = %s, want unset", survives)
		}
	}

	row, err := st.Epic(t.Context(), epicServiceID)
	if err != nil {
		t.Fatalf("store Epic: %v", err)
	}
	if verb := row.Failures[1].Verb; verb != "" {
		t.Errorf("stored failure F2 verb = %q, want none", verb)
	}
	if survives := survivalText(row.Premises[0].Survives); survives != "unset" {
		t.Errorf("stored premise P1 survives = %s, want unset", survives)
	}
}
