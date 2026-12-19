package witness

import (
	"errors"
	"testing"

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
