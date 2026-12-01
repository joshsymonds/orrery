package gateway_test

import (
	"net/http"
	"testing"

	"github.com/joshsymonds/orrery/internal/gateway"
	"github.com/joshsymonds/orrery/internal/store"
)

// The sigv4 billing tests serve a sigv4 seat against a fake Bedrock. sigV4BilledPricedModel is named by the rate card, so
// its price is known, and sigV4BilledUnpricedModel is named by no card. The model map sends each of them to a Bedrock id.
const (
	sigV4BilledMapEnv        = bedrockMapEnv
	sigV4BilledModelMap      = `{"claude-sonnet-5-5":"example.sonnet-v1:0","example-unpriced-model":"example.unpriced-v1:0"}`
	sigV4BilledPricedModel   = "claude-sonnet-5-5"
	sigV4BilledUnpricedModel = "example-unpriced-model"

	// sigV4BilledPricedCost is the price of sigV4BilledAnswer at sigV4BilledPricedModel's list price, in nano US dollars:
	// 1000 input, 500 output, 2000 cache reads and 140 cache writes, 100 at the 5-minute price and 40 at the 1-hour one.
	// It is the same figure the ledger's list cost test checks for the same usage.
	sigV4BilledPricedCost = 7_610_000

	// sigV4BilledAnswer is a Bedrock answer from sigV4BilledPricedModel that reports its usage and no cost.
	sigV4BilledAnswer = `{"id":"example-message","model":"claude-sonnet-5-5","usage":{` +
		`"input_tokens":1000,"output_tokens":500,"cache_read_input_tokens":2000,"cache_creation_input_tokens":140,` +
		`"cache_creation":{"ephemeral_5m_input_tokens":100,"ephemeral_1h_input_tokens":40}}}`

	// sigV4BilledUnpricedAnswer is a Bedrock answer from sigV4BilledUnpricedModel that reports its usage and no cost.
	sigV4BilledUnpricedAnswer = `{"id":"example-message","model":"example-unpriced-model","usage":{` +
		`"input_tokens":1000,"output_tokens":500}}`
)

// newSigV4BilledGateway returns a loaded Gateway that serves bedrockSeat against endpoint, signing with the invented
// credentials and mapping the models of sigV4BilledModelMap. It records each request to recorder.
func newSigV4BilledGateway(t *testing.T, endpoint string, recorder gateway.Recorder) *gateway.Gateway {
	t.Helper()

	mapPath := writeModelsFile(t, sigV4BilledModelMap)
	gw, err := gateway.New(gateway.Config{
		Routes: fakeRoutes{snapshot: store.RoutesSnapshot{Routes: bedrockRegistry(bedrockSeat())}},
		Getenv: func(name string) string {
			if name == sigV4BilledMapEnv {
				return mapPath
			}

			return ""
		},
		Ledger:            recorder,
		Clock:             newLedgerClock(),
		AnthropicUpstream: endpoint,
		Logger:            discardLogger(),
		CallerKeyFile:     writeKeyFile(t, exampleCallerKey),
		AWSCredentials:    bedrockCredentials,
		BedrockEndpoint:   func(region string) string { return endpoint + "/" + region },
	})
	if err != nil {
		t.Fatalf("New() = %v", err)
	}
	if err := gw.Load(t.Context()); err != nil {
		t.Fatalf("Load() = %v", err)
	}

	return gw
}

// sendSigV4Billed sends one Messages request for model through gw as the caller, and fails the test unless it is
// answered 200.
func sendSigV4Billed(t *testing.T, gw *gateway.Gateway, model string) {
	t.Helper()

	rec := postAsCaller(t, gw, "/v1/messages", ledgerBody(t, model, ""), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; want 200 for a sigv4 seat that answers (body %s)", rec.Code, rec.Body)
	}
}

func TestSigV4BilledCostIsRateCardPriceOfClaudeModel(t *testing.T) {
	t.Parallel()

	recorder := &recordingLedger{}
	fake := newFakeAnthropic(t, ledgerAnswer(t, http.StatusOK, nil, sigV4BilledAnswer))
	gw := newSigV4BilledGateway(t, fake.url(), recorder)

	sendSigV4Billed(t, gw, sigV4BilledPricedModel)

	_, finished := requireOneStartAndFinish(t, recorder)
	checkCost(t, "Finish.BilledCostNanoUSD", finished.finish.BilledCostNanoUSD, sigV4BilledPricedCost)
	checkCost(t, "Finish.ListCostNanoUSD", finished.finish.ListCostNanoUSD, sigV4BilledPricedCost)
}

func TestSigV4BilledCostUnknownForModelTheCardDoesNotName(t *testing.T) {
	t.Parallel()

	recorder := &recordingLedger{}
	fake := newFakeAnthropic(t, ledgerAnswer(t, http.StatusOK, nil, sigV4BilledUnpricedAnswer))
	gw := newSigV4BilledGateway(t, fake.url(), recorder)

	sendSigV4Billed(t, gw, sigV4BilledUnpricedModel)

	_, finished := requireOneStartAndFinish(t, recorder)
	if finished.finish.InputTokens != 1000 || finished.finish.OutputTokens != 500 {
		t.Errorf("tokens input=%d output=%d; want 1000 and 500 from the answer",
			finished.finish.InputTokens, finished.finish.OutputTokens)
	}
	if finished.finish.BilledCostNanoUSD != nil {
		t.Errorf("Finish.BilledCostNanoUSD = %d; want unknown for a model the card does not name",
			*finished.finish.BilledCostNanoUSD)
	}
	if finished.finish.ListCostNanoUSD != nil {
		t.Errorf("Finish.ListCostNanoUSD = %d; want unknown for a model the card does not name",
			*finished.finish.ListCostNanoUSD)
	}
}
