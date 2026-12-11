package main

import (
	"context"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// steelmanTestText is the text the newest-version fake replies with: a packet rendering that the CLI must print plain.
const steelmanTestText = "# Synthetic title\nApproved: Synthetic approval.\n\n" +
	"## Checks the machines run\nSynthetic check.\n"

// newestTextContracts is a recordingContracts whose GetContract replies with text, as the service does with newest.
type newestTextContracts struct {
	*recordingContracts
	text string
}

// GetContract records the request and replies with the fake's text and no contract.
func (f newestTextContracts) GetContract(
	_ context.Context,
	req *connect.Request[v1.GetContractRequest],
) (*connect.Response[v1.GetContractResponse], error) {
	return contractRespond(f.recordingContracts, req.Msg, &v1.GetContractResponse{Text: f.text})
}

// TestSteelmanStandaloneContractGetNewestPrintsText checks that `get ID --newest` sends contract_get with newest set
// and prints the reply's text on stdout as it is, without the JSON the tool returns around it.
func TestSteelmanStandaloneContractGetNewestPrintsText(t *testing.T) {
	t.Parallel()
	fake := newestTextContracts{recordingContracts: &recordingContracts{}, text: steelmanTestText}
	stdout, err := runContractCommand(t, fake, "get", contractTestID, "--newest")
	if err != nil {
		t.Fatalf("contractCommand(get ID --newest) = %v, want nil", err)
	}
	if stdout != steelmanTestText {
		t.Errorf("stdout = %q, want the reply's text %q", stdout, steelmanTestText)
	}
	got := fake.recorded()
	if len(got) != 1 {
		t.Fatalf("requests = %d, want 1", len(got))
	}
	req, ok := got[0].(*v1.GetContractRequest)
	if !ok {
		t.Fatalf("request is %T, want *v1.GetContractRequest", got[0])
	}
	if req.GetId() != contractTestID || !req.GetNewest() {
		t.Errorf("request id %q, newest %t; want %q, true", req.GetId(), req.GetNewest(), contractTestID)
	}
}
