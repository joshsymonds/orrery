package stepmcp

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/grants"
)

func TestFleetR5_RulingNextCall(t *testing.T) {
	t.Parallel()
	const grant = "grant-7\"\\\x01"
	lines := enginehost.RulingLines(enginehost.ExceptionalRun{
		Run:         grants.BoardRun{Grant: grant},
		RulingsMore: 1,
	})
	_, hint, found := strings.Cut(strings.Join(lines, "\n"), "command_metrics with ")
	args, ok := strings.CutSuffix(hint, " reads them.")
	if !found || !ok {
		t.Fatalf("missing command_metrics call in %q", lines)
	}

	reply := &v1.CommandMetricsResponse{Rulings: []*v1.RunRulingRecord{
		{Choice: "let_run", Reason: "earlier output was still moving"},
	}}
	fake := &fakeMachines{metricsReply: reply}
	p := stepPeerWith(t, WithMachines(fake))
	outcome := p.tool("command_metrics", args)
	if outcome.isError {
		t.Fatalf("command_metrics %s: %s", args, outcome.text)
	}
	want := &v1.CommandMetricsRequest{Grant: grant}
	if got := fake.metricsRequests(); len(got) != 1 || !proto.Equal(got[0], want) {
		t.Fatalf("CommandMetrics requests = %v, want %v", got, want)
	}
	var got v1.CommandMetricsResponse
	unmarshalResult(t, outcome.text, &got)
	if !proto.Equal(&got, reply) {
		t.Fatalf("command_metrics returned %s, want %v", outcome.text, reply)
	}
	t.Logf("command_metrics %s returned omitted ruling: %s", args, outcome.text)
}
