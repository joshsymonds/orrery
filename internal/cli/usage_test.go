package cli_test

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/cli"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
)

// usageNow is the fixed clock the usage tests read: 2026-12-08 12:00:00 UTC.
var usageNow = time.Date(2026, time.December, 8, 12, 0, 0, 0, time.UTC) //nolint:gochecknoglobals // test clock

// fakeUsage answers ModelTotals with totals and keeps each request it was sent.
type fakeUsage struct {
	orreryv1connect.UnimplementedUsageHandler

	totals []*orreryv1.UsageModelTotal

	mu   sync.Mutex
	sent []*orreryv1.UsageModelTotalsRequest
}

// ModelTotals keeps req and answers the fake's totals.
func (f *fakeUsage) ModelTotals(
	_ context.Context,
	req *connect.Request[orreryv1.UsageModelTotalsRequest],
) (*connect.Response[orreryv1.UsageModelTotalsResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, req.Msg)
	return connect.NewResponse(&orreryv1.UsageModelTotalsResponse{Totals: f.totals}), nil
}

// requests returns the requests the fake was sent.
func (f *fakeUsage) requests() []*orreryv1.UsageModelTotalsRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*orreryv1.UsageModelTotalsRequest(nil), f.sent...)
}

// usageTotals is the answer the fake gives: model A in two engine totals and in a pane session, model B in a pane
// session, and requests no answer named a model for, from no orrery session, with no list price.
func usageTotals() []*orreryv1.UsageModelTotal {
	return []*orreryv1.UsageModelTotal{
		{Model: "", Requests: 4, UnpricedRequests: 4},
		{
			Model: "synthetic-model-a", SessionKind: "engine", Requests: 10, InputTokens: 1_000_000,
			OutputTokens: 250_000, CacheReadTokens: 30_000_000, CacheWriteTokens: 2_000_000,
			ListCostNanoUsd: 12_345_000_000, ListInputNanoUsd: 1_000_000_000, ListOutputNanoUsd: 2_000_000_000,
			ListCacheReadNanoUsd: 3_000_000_000, ListCacheWriteNanoUsd: 6_345_000_000,
		},
		{
			Model: "synthetic-model-a", SessionKind: "pane", Requests: 3, InputTokens: 500_000,
			OutputTokens: 50_000, CacheReadTokens: 10_000_000, CacheWriteTokens: 1_000_000,
			ListCostNanoUsd: 4_000_000_000, ListInputNanoUsd: 500_000_000, ListOutputNanoUsd: 1_000_000_000,
			ListCacheReadNanoUsd: 1_000_000_000, ListCacheWriteNanoUsd: 1_500_000_000,
		},
		{
			Model: "synthetic-model-a", SessionKind: "engine", Requests: 2, ListCostNanoUsd: 1_000_000_000,
			ListCacheWriteNanoUsd: 1_000_000_000,
		},
		{
			Model: "synthetic-model-b", SessionKind: "pane", Requests: 3, InputTokens: 100_000,
			OutputTokens: 10_000, CacheReadTokens: 900_000, CacheWriteTokens: 50_000, BilledCostNanoUsd: 20_000_000_000,
			ListCostNanoUsd: 20_000_000_000, ListInputNanoUsd: 5_000_000_000, ListOutputNanoUsd: 5_000_000_000,
			ListCacheReadNanoUsd: 5_000_000_000, ListCacheWriteNanoUsd: 5_000_000_000,
		},
	}
}

// serveFakeUsage serves fake's Usage API and returns its URL.
func serveFakeUsage(t *testing.T, fake *fakeUsage) string {
	t.Helper()
	path, handler := orreryv1connect.NewUsageHandler(fake)
	mux := http.NewServeMux()
	mux.Handle(path, handler)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv.URL
}

// runUsage runs `orrery usage` with args against the clock usageNow and returns what it wrote.
func runUsage(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := cli.Usage(t.Context(), args, &out, func() time.Time { return usageNow })
	return out.String(), err
}

// usageRows returns the lines of out as their whitespace-separated fields, so a test reads a table's cells without
// its padding.
func usageRows(out string) [][]string {
	var rows [][]string
	for line := range strings.Lines(out) {
		rows = append(rows, strings.Fields(line))
	}
	return rows
}

// requireUsageRow fails the test unless out holds a line whose fields are want.
func requireUsageRow(t *testing.T, out string, want ...string) {
	t.Helper()
	for _, row := range usageRows(out) {
		if strings.Join(row, " ") == strings.Join(want, " ") {
			return
		}
	}
	t.Errorf("no line %q in:\n%s", strings.Join(want, " "), out)
}

func TestUsageTables(t *testing.T) {
	fake := &fakeUsage{totals: usageTotals()}
	url := serveFakeUsage(t, fake)

	out, err := runUsage(t, "--url", url, "--days", "2")
	if err != nil {
		t.Fatalf("Usage: %v", err)
	}
	t.Logf("output:\n%s", out)

	sent := fake.requests()
	// The span is the two days before the second after now.
	wantSent := &orreryv1.UsageModelTotalsRequest{
		From: usageNow.Unix() + 1 - 2*24*60*60, To: usageNow.Unix() + 1,
	}
	if len(sent) != 1 || !proto.Equal(sent[0], wantSent) {
		t.Errorf("requests sent = %v, want one, %v", sent, wantSent)
	}

	// Model B's list cost, $20, is the highest, then model A's three totals summed, then the requests with no model.
	requireUsageRow(t, out, "synthetic-model-b", "3", "0.1M", "0.0M", "0.9M", "0.1M",
		"$20.00", "$5.00", "$5.00", "$5.00", "$5.00", "$20.00", "0")
	requireUsageRow(t, out, "synthetic-model-a", "15", "1.5M", "0.3M", "40.0M", "3.0M",
		"$17.35", "$1.50", "$3.00", "$4.00", "$8.85", "$0.00", "0")
	requireUsageRow(t, out, "-", "4", "0.0M", "0.0M", "0.0M", "0.0M",
		"$0.00", "$0.00", "$0.00", "$0.00", "$0.00", "$0.00", "4")
	requireUsageRow(t, out, "total", "22", "$37.35", "$20.00", "4")
	requireUsageRow(t, out, "synthetic-model-a", "engine", "12", "$13.35", "$0.00", "0")
	requireUsageRow(t, out, "synthetic-model-a", "pane", "3", "$4.00", "$0.00", "0")
	requireUsageRow(t, out, "-", "-", "4", "$0.00", "$0.00", "4")

	b := strings.Index(out, "synthetic-model-b")
	a := strings.Index(out, "synthetic-model-a")
	if b < 0 || a < 0 || b > a {
		t.Errorf("the models table lists model A before model B, whose list cost is higher:\n%s", out)
	}
}

func TestUsageJSON(t *testing.T) {
	fake := &fakeUsage{totals: usageTotals()}
	out, err := runUsage(t, "--url", serveFakeUsage(t, fake), "--json")
	if err != nil {
		t.Fatalf("Usage --json: %v", err)
	}
	var got orreryv1.UsageModelTotalsResponse
	if err := protojson.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("the output is not one ModelTotals answer: %v\n%s", err, out)
	}
	if want := (&orreryv1.UsageModelTotalsResponse{Totals: usageTotals()}); !proto.Equal(&got, want) {
		t.Errorf("Usage --json = %v, want %v", &got, want)
	}
	// Without --days the span is the seven days before the second after now.
	if sent := fake.requests(); len(sent) != 1 || sent[0].GetTo()-sent[0].GetFrom() != 7*24*60*60 {
		t.Errorf("requests sent = %v, want one over seven days", sent)
	}
}

func TestUsageRefusals(t *testing.T) {
	for _, c := range []struct {
		name string
		args []string
	}{
		{"no url", nil},
		{"no days", []string{"--url", "http://serve.invalid", "--days", "0"}},
		{"an argument", []string{"--url", "http://serve.invalid", "extra"}},
		{"an unknown flag", []string{"--url", "http://serve.invalid", "--weeks", "1"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := runUsage(t, c.args...)
			if !errors.Is(err, cli.ErrUsage) {
				t.Errorf("Usage(%q) = %v, want a usage refusal", c.args, err)
			}
		})
	}
}
