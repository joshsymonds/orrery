package gateway_test

import (
	"net/http"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/gateway"
	"github.com/joshsymonds/orrery/internal/ledger"
)

const (
	astraModel = "gpt-6.3-astra"
	astraBody  = `{"model":"chatgpt/astra","max_tokens":16,"messages":[],` +
		`"thinking":{"type":"adaptive"},"output_config":{"effort":"xhigh"}}`
	astraStart = `data: {"type":"message_start","message":{"model":"gpt-6.3-astra",` +
		`"usage":{"input_tokens":0,"output_tokens":0}}}` + "\n\n"
)

// codexRequest sends a Messages request through a subscription inject seat and a fake Codex translator.
func codexRequest(t *testing.T, body, answer string, header map[string]string) (ledger.Start, ledger.Finish) {
	t.Helper()
	fake := newFakeAnthropic(t, ledgerAnswer(t, http.StatusOK, header, answer))
	snapshot := dirAcctSnapshot(fake.url(), dirAcctDefaultID)
	snapshot.Routes.Seats[2].Model = astraModel
	snapshot.Routes.Seats[2].Billing = "subscription"
	snapshot.Routes.Contexts[0].Models["chatgpt/astra"] = "example-bravo"
	recorder := &recordingLedger{}
	gw := newDirLedgerGateway(t, &dirAcctStore{snapshot: snapshot}, fake.url(), recorder)
	response := postWithHeaders(t, gw, body, map[string]string{patchbayKeyHeader: exampleCallerKey})
	if response.Code != http.StatusOK || response.Body.String() != answer {
		t.Fatalf("gateway returned %d, %q; want the translator's answer intact", response.Code, response.Body.String())
	}
	start, recorded := requireOneStartAndFinish(t, recorder)
	return start, recorded.finish
}

func TestGatewayCodexMetering(t *testing.T) {
	t.Parallel()
	answer := astraStart + `data: {"type":"message_delta","usage":{"input_tokens":1001,"output_tokens":1000,` +
		`"cache_read_input_tokens":270000,"cache_creation_input_tokens":1000,` +
		`"output_tokens_details":{"thinking_tokens":400}}}` + "\n\n" + `data: {"type":"message_stop"}` + "\n\n"
	start, finish := codexRequest(t, astraBody, answer, map[string]string{
		"Content-Type":                          "text/event-stream",
		"X-Codex-Primary-Window-Minutes":        "300",
		"X-Codex-Primary-Used-Percent":          "12.5",
		"X-Codex-Primary-Reset-At":              "1800003600",
		"X-Codex-Secondary-Window-Minutes":      "10080",
		"X-Codex-Secondary-Used-Percent":        "0",
		"X-Codex-Secondary-Reset-After-Seconds": "600000",
	})
	if start.RequestedModel != "chatgpt/astra" || start.ReasoningEffort != "xhigh" || start.Seat != "example-bravo" {
		t.Errorf("Start = %+v; want selector, effort and subscription seat", start)
	}
	if finish.ResolvedModel != astraModel || finish.InputTokens != 1001 || finish.OutputTokens != 1000 ||
		finish.CacheReadTokens != 270000 || finish.CacheWriteTokens != 1000 {
		t.Errorf("Finish = %+v; want translated usage counted once", finish)
	}
	checkCost(t, "billed", finish.BilledCostNanoUSD, 0)
	checkCost(t, "list input", finish.ListInputCostNanoUSD, 16_016_000)
	checkCost(t, "list output", finish.ListOutputCostNanoUSD, 60_000_000)
	checkCost(t, "list read", finish.ListCacheReadCostNanoUSD, 216_000_000)
	checkCost(t, "list write", finish.ListCacheWriteCostNanoUSD, 20_000_000)
	checkCost(t, "list total", finish.ListCostNanoUSD, 312_016_000)
	want := []string{
		"codex-primary-300m utilization=0.125 reset=1800003600 status=",
		"codex-secondary-10080m utilization=0 reset=1800600042 status=",
	}
	got := make([]string, 0, len(finish.Claims))
	for _, c := range finish.Claims {
		got = append(got, claimText(c.Name, c.Utilization, c.Reset, c.Status))
	}
	if !slices.Equal(got, want) {
		t.Errorf("Codex claims = %q; want %q", got, want)
	}
}

func TestGatewayCodexMissingUsageIsNotFree(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		answer string
		mime   string
	}{
		{astraStart, "text/event-stream"},
		{`{"model":"gpt-6.3-astra","usage":{"input_tokens":0,"output_tokens":0}}`, "application/json"},
		{`{"model":"gpt-6.3-astra"}`, "application/json"},
		{`{"model":"gpt-6.3-astra","usage":{"input_tokens":42}}`, "application/json"},
		{`{}`, "application/json"},
	} {
		_, f := codexRequest(t, astraBody, tc.answer, map[string]string{"Content-Type": tc.mime})
		if f.ListCostNanoUSD != nil || f.ListInputCostNanoUSD != nil || f.ListOutputCostNanoUSD != nil ||
			f.ListCacheReadCostNanoUSD != nil || f.ListCacheWriteCostNanoUSD != nil || len(f.Claims) != 0 {
			t.Errorf("%q: want unknown list costs and no claims, got %+v", tc.answer, f)
		}
		checkCost(t, "subscription", f.BilledCostNanoUSD, 0)
	}
}

func TestGatewayCodexEffortIsExplicit(t *testing.T) {
	t.Parallel()
	const answer = `{"model":"gpt-6.3-astra","usage":{"input_tokens":25,"output_tokens":1,"cache_read_input_tokens":10}}`
	for _, field := range []string{
		`"thinking":{"type":"enabled","budget_tokens":32000}`,
		`"output_config":{"effort":"invented-secret"}`,
		`"output_config":{"effort":123}`,
		`"metadata":{"effort":"high"}`,
	} {
		body := `{"model":"chatgpt/astra","max_tokens":16,"messages":[],` + field + `}`
		start, finish := codexRequest(t, body, answer, nil)
		if start.ReasoningEffort != "" {
			t.Errorf("recorded effort %q for a request with no explicit effort", start.ReasoningEffort)
		}
		checkCost(t, "list total", finish.ListCostNanoUSD, 244_000)
	}
}

func TestGatewayCodexClaimSources(t *testing.T) {
	t.Parallel()
	header := http.Header{}
	header.Set("Anthropic-Ratelimit-Unified-7d-Utilization", "0.4")
	header.Set("X-Codex-Primary-Window-Minutes", "10080")
	header.Set("X-Codex-Primary-Used-Percent", "100")
	header.Set("X-Codex-Primary-Reset-At", "1800000042")
	header.Set("X-Codex-Primary-Reset-After-Seconds", "500")
	header.Set("X-Codex-Secondary-Used-Percent", "NaN")
	header.Set("X-Codex-Secondary-Reset-After-Seconds", "45")
	header.Set("X-Codex-Primary-Over-Secondary-Limit-Percent", "92")
	claims := gateway.UnifiedClaims(header, 1_800_000_000)
	got := make([]string, 0, len(claims))
	for _, c := range claims {
		got = append(got, claimText(c.Name, c.Utilization, c.Reset, c.Status))
	}
	want := []string{
		"7d utilization=0.4 reset=none status=",
		"codex-primary-10080m utilization=1 reset=1800000042 status=",
		"codex-secondary utilization=none reset=1800000045 status=",
	}
	if !slices.Equal(got, want) {
		t.Errorf("mixed claims = %q; want %q", got, want)
	}
}

func TestGatewayCodexInvalidClaims(t *testing.T) {
	t.Parallel()
	header := http.Header{}
	header.Set("X-Codex-Primary-Window-Minutes", "300")
	header.Add("X-Codex-Primary-Used-Percent", "0")
	header.Add("X-Codex-Primary-Used-Percent", "2")
	header.Set("X-Codex-Primary-Reset-At", "0")
	header.Set("X-Codex-Secondary-Reset-After-Seconds", "9223372036854775807")
	for _, value := range []string{"-1", "101", "NaN", "Inf", "invalid"} {
		header.Set("X-Codex-Secondary-Used-Percent", value)
		if got := gateway.UnifiedClaims(header, 1_800_000_000); len(got) != 0 {
			t.Errorf("invalid Codex headers yielded claims: %+v", got)
		}
	}
}
