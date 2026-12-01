package stepmcp

import (
	"encoding/json"
	"slices"
	"testing"
)

// TestContractAcceptToolAcceptNamesWhatIsOpen checks that contract_accept's input schema lists accepting as an optional
// array of strings, and that the tool forwards the ids the owner accepts open to AcceptContract as accepting.
func TestContractAcceptToolAcceptNamesWhatIsOpen(t *testing.T) {
	t.Parallel()
	fake := &fakeContracts{}
	p := contractPeer(t, fake)

	reply := p.call("tools/list", map[string]any{})
	if reply.Error != nil {
		t.Fatalf("tools/list: JSON-RPC error %d: %s", reply.Error.Code, reply.Error.Message)
	}
	var listed struct {
		Tools []listedTool `json:"tools"`
	}
	if err := json.Unmarshal(reply.Result, &listed); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	var accept listedTool
	for _, tool := range listed.Tools {
		if tool.Name == "contract_accept" {
			accept = tool
		}
	}
	if accept.Name == "" {
		t.Fatal("tools/list does not list contract_accept")
	}
	properties, _ := accept.InputSchema["properties"].(map[string]any)
	accepting, _ := properties["accepting"].(map[string]any)
	items, _ := accepting["items"].(map[string]any)
	if accepting["type"] != "array" || items["type"] != "string" {
		t.Errorf("contract_accept accepting schema = %v, want an array of strings", accepting)
	}
	if required, _ := accept.InputSchema["required"].([]any); slices.Contains(required, "accepting") {
		t.Errorf("contract_accept requires accepting, want it optional")
	}

	outcome := p.tool("contract_accept", contractTestArgs(t, map[string]any{
		"id":        contractTestID,
		"words":     "Synthetic accept.",
		"accepting": []string{"2", "5", "Q1", "discovery"},
	}))
	if outcome.isError {
		t.Fatalf("contract_accept refused: %s", outcome.text)
	}
	accepts := fake.calls().accepts
	if len(accepts) != 1 {
		t.Fatalf("accept requests = %d, want 1", len(accepts))
	}
	if req := accepts[0]; req.GetId() != contractTestID || req.GetWords() != "Synthetic accept." {
		t.Errorf("accept id, words = %q, %q; want %q, %q", req.GetId(), req.GetWords(), contractTestID,
			"Synthetic accept.")
	}
	if got, want := accepts[0].GetAccepting(), []string{"2", "5", "Q1", "discovery"}; !slices.Equal(got, want) {
		t.Errorf("accept accepting = %v, want %v", got, want)
	}
}
