package witness

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/stepmcp"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// Joint refuses anything but a bound applicability request before it reads.
func TestJointRefusesUnboundRequests(t *testing.T) {
	t.Parallel()
	applicability := &v1.ProofRecord{
		Scope: &v1.ProofRecord_Scope{Change: "c"},
		Payload: &v1.ProofRecord_Request_{Request: &v1.ProofRecord_Request{
			Operation: &v1.ProofRecord_Request_Applicability{Applicability: &v1.ProofRecord_Applicability{}},
		}},
	}
	review := &v1.ProofRecord{
		Scope: &v1.ProofRecord_Scope{Change: "c"},
		Payload: &v1.ProofRecord_Request_{Request: &v1.ProofRecord_Request{
			Operation: &v1.ProofRecord_Request_Review{Review: &v1.ProofRecord_Review{}},
		}},
	}
	read := func([]byte, ...string) ([]byte, error) {
		t.Fatal("Joint read before binding its request")
		return nil, nil
	}
	for name, args := range map[string]struct {
		snapshot, expectation string
		req                   *v1.ProofRecord
	}{
		"no snapshot":    {"", "exp", applicability},
		"no expectation": {"snap", "", applicability},
		"review request": {"snap", "exp", review},
		"no Change":      {"snap", "exp", &v1.ProofRecord{Payload: applicability.Payload}},
	} {
		if _, err := Joint(
			t.Context(),
			read,
			args.snapshot,
			args.req,
			args.expectation,
		); !errors.Is(
			err,
			ErrUnsupported,
		) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Each release and Director decision needs the exact test selected by that
// member. A passing greeting alone cannot prove the farewell.
func TestJointMemberResultsRequireTheSelectedWitness(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ change, requirement, member, selected, output, want string }{
		{director.CorrectiveChangeID, "R1", "accepted-claim", "TestGreeting", "TestGreeting", "TestGreeting"},
		{director.CorrectiveChangeID, "R1", "accepted-claim", "TestFarewell", "TestFarewell", ""},
		{director.CorrectiveChangeID, "R2", "accepted-claim", "TestFarewell", "TestFarewell", "TestFarewell"},
		{director.ChangeID, "R1", "accepted-claim", "TestGreeting", "TestGreeting", "TestGreeting"},
		{director.JointChangeID, "R2", "accepted-claim", "TestFarewell", "TestFarewell", "TestFarewell"},
		{director.JointChangeID, "R2", "greeting-test", "TestGreeting", "TestGreeting", "TestGreeting"},
		{director.JointChangeID, "R2", "accepted-claim", "TestGreeting", "TestGreeting", ""},
		{director.JointChangeID, "R2", "accepted-claim", "TestFarewell", "TestGreeting", ""},
		{director.ChangeID, "R1", "accepted-claim", "TestOther", "TestOther", ""},
		{director.ChangeID, "R1", "greeting-test", "Test.*", "TestGreeting", ""},
	} {
		data := map[string][]byte{
			"1-stdout":  []byte("--- PASS: " + tc.output + " (0.00s)\n"),
			"2-command": []byte(`{"argv":["go","test","-run","^` + tc.selected + `$","."]}`),
		}
		m := &v1.ProofRecord_Member{Name: tc.member}
		for _, name := range []string{"1-stdout", "2-command"} {
			m.Outputs = append(
				m.Outputs,
				&v1.ProofRecord_Output{Name: name, Sha256: fmt.Sprintf("%x", sha256.Sum256(data[name]))},
			)
		}
		v := verifier{change: tc.change, snapshot: "pin", call: func(input []byte, _ ...string) ([]byte, error) {
			var q stepmcp.ProofQuery
			if err := json.Unmarshal(input, &q); err != nil {
				return nil, err
			}
			return protojson.Marshal(&v1.ProofsGetResponse{Snapshot: "pin", Artifact: data[q.Name]})
		}}
		j := &judgment{requirement: tc.requirement}
		got, err := v.results(t.Context(), "observation", m, j)
		if err != nil {
			t.Fatal(err)
		}
		var passed string
		if len(j.gaps) == 0 && len(got) == 1 && slices.Equal(got[0].actions, []string{"pass"}) {
			passed = got[0].name
		}
		if passed != tc.want {
			t.Errorf("%+v: credited %q, gaps %v", tc, passed, j.gaps)
		}
	}
}
