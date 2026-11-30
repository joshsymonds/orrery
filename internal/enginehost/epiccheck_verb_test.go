package enginehost

import (
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// verbRefusal is the message checkEpic refuses a failure whose verb is none of the four verbs with.
const verbRefusal = "failures[0].verb: not prevent, reduce, recover or accept"

// TestContractRowsTypedFailureVerbChecks checks the verb a failure answers with. The checks CreateEpic and
// contract_propose run refuse a verb that is none of the four, naming the failure's verb, and carry an empty verb and
// each of the four through.
func TestContractRowsTypedFailureVerbChecks(t *testing.T) {
	t.Parallel()
	repo := stepGitTestRepo(t)
	runEpicRefusals(t, repo, []epicRefusal{
		{
			name:   "failure verb not one of the four",
			mutate: func(req *epicCreate) { req.Contract.Failures[0].Verb = "defend" },
			want:   verbRefusal,
		},
		{
			name:   "failure verb in the wrong case",
			mutate: func(req *epicCreate) { req.Contract.Failures[0].Verb = "Prevent" },
			want:   verbRefusal,
		},
		{
			name: "second failure verb not one of the four",
			mutate: func(req *epicCreate) {
				req.Contract.Failures = append(req.Contract.Failures, &v1.EpicFailure{
					Id: "F2", Text: "Synthetic.", Rating: "limited", Response: "Synthetic.", Verb: "defend",
				})
			},
			want: "failures[1].verb: not prevent, reduce, recover or accept",
		},
	})

	for _, verb := range []string{"", "prevent", "reduce", "recover", "accept"} {
		req := epicTestRequest(repo)
		req.Contract.Failures[0].Verb = verb
		if err := checkEpic(t.Context(), hostexec.NewLocal(), req.Contract, req.Decisions, epicTestGetenv); err != nil {
			t.Errorf("checkEpic refused failure verb %q: %v", verb, err)
		}
		if err := checkContractBody(t.Context(), hostexec.NewLocal(), req.Contract, epicTestGetenv); err != nil {
			t.Errorf("checkContractBody refused failure verb %q: %v", verb, err)
		}
	}
}

// TestContractRowsTypedProposeRefusesUnknownVerb checks that contract_propose's body check, which revise shares,
// refuses a failure whose verb is none of the four and names it.
func TestContractRowsTypedProposeRefusesUnknownVerb(t *testing.T) {
	t.Parallel()
	repo := stepGitTestRepo(t)
	req := epicTestRequest(repo)
	req.Contract.Failures[0].Verb = "defend"

	err := checkContractBody(t.Context(), hostexec.NewLocal(), req.Contract, epicTestGetenv)
	if err == nil {
		t.Fatalf("checkContractBody accepted failure verb %q, want refusal %q", "defend", verbRefusal)
	}
	if got := err.Error(); got != verbRefusal {
		t.Fatalf("checkContractBody = %q, want %q", got, verbRefusal)
	}
}
