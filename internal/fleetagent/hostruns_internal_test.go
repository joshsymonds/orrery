package fleetagent

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// TestAckedResultKeepsNoPayload checks that the record a host-work item keeps once the controller has stored its Result holds
// the Result's identity and outcome, and none of its payload. A read or a command can answer with megabytes of detail or
// output, and a copy of the item is answered only to say that it was settled, which the controller ignores. So the record
// must not hold the Result that was reported.
func TestAckedResultKeepsNoPayload(t *testing.T) {
	t.Parallel()
	runs := newHostRuns()
	reported := &fleetv1.Result{
		Id:         "h1",
		Ok:         false,
		Build:      "build-1",
		ResultCode: fleetv1.ResultCode_RESULT_CODE_REFUSED,
		Detail:     strings.Repeat("x", 1<<20),
		Answer:     &fleetv1.Result_Write{Write: &fleetv1.WriteAnswer{Duplicate: false}},
	}
	runs.end("h1", reported)
	got := runs.givenResult("h1")
	if got == nil {
		t.Fatal("givenResult(h1) = nil after the controller stored its Result, want the settled record")
	}
	want := &fleetv1.Result{
		Id:         "h1",
		Ok:         false,
		Build:      "build-1",
		ResultCode: fleetv1.ResultCode_RESULT_CODE_REFUSED,
	}
	if !proto.Equal(got, want) {
		t.Errorf("settled record keeps %d bytes of detail and an answer of %v, want the identity and outcome only",
			len(got.GetDetail()), got.GetAnswer() != nil)
	}
}
