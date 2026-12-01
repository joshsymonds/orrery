package main

import (
	"encoding/json"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/stepmcp"
)

// TestContractCLIAcceptNamesWhatIsOpen checks that each id after the words of `orrery contract accept` reaches
// contract_accept as accepting, and sends the request the MCP tool sends for the same input.
func TestContractCLIAcceptNamesWhatIsOpen(t *testing.T) {
	t.Parallel()
	open := []string{"2", "5", "Q1", "discovery"}
	cases := []struct {
		name      string
		args      []string
		accepting []string
		input     map[string]any
	}{
		{
			name:      "ids after the words",
			args:      append([]string{"accept", contractTestID, contractTestWords}, open...),
			accepting: open,
			input: map[string]any{
				"id": contractTestID, "words": contractTestWords, "accepting": open,
			},
		},
		{
			name:      "ids after empty words",
			args:      []string{"accept", contractTestID, "", "Q1"},
			accepting: []string{"Q1"},
			input:     map[string]any{"id": contractTestID, "accepting": []string{"Q1"}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			raw, err := json.Marshal(tc.input)
			if err != nil {
				t.Fatalf("encode tool input: %v", err)
			}

			cliFake := &recordingContracts{}
			if _, err := runContractCommand(t, cliFake, tc.args...); err != nil {
				t.Fatalf("contractCommand(%v) = %v, want nil", tc.args, err)
			}

			mcpFake := &recordingContracts{}
			result, err := stepmcp.CallContractTool(t.Context(), mcpFake, "contract_accept", json.RawMessage(raw))
			if err != nil {
				t.Fatalf("CallContractTool(contract_accept) = %v, want nil", err)
			}
			if result.IsError {
				t.Fatalf("CallContractTool(contract_accept) returned an error result: %v", result.Content)
			}

			got, want := cliFake.recorded(), mcpFake.recorded()
			if len(got) != 1 || len(want) != 1 {
				t.Fatalf("requests: cli %d, mcp %d; want 1 each", len(got), len(want))
			}
			if !proto.Equal(got[0], want[0]) {
				t.Errorf("contractCommand(%v) sent %v, want %v", tc.args, got[0], want[0])
			}
			accept, ok := got[0].(*v1.AcceptContractRequest)
			if !ok {
				t.Fatalf("contractCommand(%v) sent %T, want an accept request", tc.args, got[0])
			}
			if !slices.Equal(accept.GetAccepting(), tc.accepting) {
				t.Errorf("accept accepting = %v, want %v", accept.GetAccepting(), tc.accepting)
			}
		})
	}
}
