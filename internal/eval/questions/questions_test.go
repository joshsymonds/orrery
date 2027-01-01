package questions

import (
	"context"
	"encoding/json/v2"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/joshsymonds/vada/internal/eval/decisions"
	"github.com/joshsymonds/vada/internal/eval/judge"
)

const (
	model  = "example/judge-1.0"
	first  = `{"ID":"i01","Cluster":"c91","Split":"calibration","Criterion":"actionability","Version":"v1","Label":true,"State":"Report and reference"}`
	second = `{"ID":"i02","Cluster":"c91","Split":"calibration","Criterion":"supported","Version":"v1","Label":null,"State":"Reviewed finding"}`
	third  = `{"ID":"i03","Cluster":"c92","Split":"holdout","Criterion":"reuse","Version":"v1","Label":false,"State":"New parser"}`
	batch  = first + "\n" + second + "\n" + third
	good   = `{"id":"provider-id","model":"example/judge-1.0","answers":{"decision":{"noul":0}},"usage":{"cost":0.15}}`
)

func noKey(t *testing.T) func(string) string {
	t.Helper()
	return func(string) string {
		t.Fatal("unexpected credential lookup")
		return ""
	}
}

func TestPreview(t *testing.T) {
	var out strings.Builder
	if err := Run(t.Context(), strings.NewReader(batch), &out, model, 0, false, noKey(t)); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != "offline preview: 3 questions for example/judge-1.0\n" {
		t.Fatalf("unexpected preview %q", got)
	}
}

func TestBeforeSpending(t *testing.T) {
	for _, tc := range []struct {
		input io.Reader
		pin   string
		max   int
		live  bool
	}{
		{strings.NewReader(""), model, 1, true},
		{strings.NewReader(batch), "example/latest", 3, true},
		{strings.NewReader(first), "", 0, false},
		{strings.NewReader(batch), model, 0, true},
		{strings.NewReader(batch), model, -1, true},
		{strings.NewReader(batch), model, 2, true},
		{strings.NewReader(batch), model, 2, false},
		{io.MultiReader(strings.NewReader(first+"\n"), iotest.ErrReader(errors.New("private"))), model, 2, true},
	} {
		var out strings.Builder
		err := Run(t.Context(), tc.input, &out, tc.pin, tc.max, tc.live, noKey(t))
		if err == nil || out.Len() != 0 || strings.Contains(err.Error(), "private") {
			t.Fatalf("unexpected result for %+v: %q, %v", tc, out.String(), err)
		}
	}
}

func TestRejectBadLastRow(t *testing.T) {
	change := func(from, to string) string { return strings.Replace(second, from, to, 1) }
	for i, bad := range []string{
		"", "null", "{", second + second, second + " private", first,
		change("i02", "sk-or-v1-private"), change("i02", ""), change("c91", " "), change("i02", "private\t"),
		change("calibration", "test"), change("calibration", "holdout"),
		change("v1", "v2"), change("supported", "private"),
		change(`"ID"`, `"id"`), change(`"Label":null,`, ""),
		change("null", `"false"`), change("{", `{"Model":"private",`),
		change("{", `{"State":"private",`), change("Reviewed finding", " "),
		change("Reviewed", "\xff"), change("Reviewed", `\ud800`),
		change("Reviewed", strings.Repeat("é", decisions.MaxStateBytes/2)),
		change("Reviewed", strings.Repeat("x", 1<<20)),
	} {
		var out strings.Builder
		err := Run(t.Context(), strings.NewReader(first+"\n"+bad+"\n"), &out, model, 2, true, noKey(t))
		if err == nil || !strings.Contains(err.Error(), "2") || strings.Contains(err.Error(), "private") ||
			out.Len() != 0 {
			t.Fatalf("bad last row %d: %v, %q", i, err, out.String())
		}
	}
}

func TestEvidenceIsolationBeforeSpending(t *testing.T) {
	// Different row IDs, labels and JSON escapes still yield the same judge input.
	repeat := strings.NewReplacer("i02", "i04", "null", "false", "Reviewed", `\u0052eviewed`).Replace(second)
	other := strings.Replace(repeat, "c91", "c94", 1)
	for name, row := range map[string]string{
		"other cluster":           other,
		"other split":             strings.Replace(repeat, "calibration", "holdout", 1),
		"other cluster and split": strings.Replace(other, "calibration", "holdout", 1),
	} {
		t.Run(name, func(t *testing.T) {
			var out strings.Builder
			in := strings.NewReader(second + "\n" + third + "\n" + row)
			err := Run(t.Context(), in, &out, model, 3, true, noKey(t))
			if err == nil || !strings.Contains(err.Error(), "question 3") ||
				strings.Contains(err.Error(), "Reviewed") || out.Len() != 0 {
				t.Fatalf("unexpected result %v, %q", err, out.String())
			}
		})
	}
	for _, allowed := range []string{
		repeat,
		strings.Replace(other, "supported", "actionability", 1),
		strings.Replace(other, "finding", "finding.", 1),
	} {
		in := strings.NewReader(second + "\n" + allowed)
		if err := Run(t.Context(), in, io.Discard, model, 2, false, noKey(t)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestUnsafeState(t *testing.T) {
	for _, state := range []string{
		"Authorization: Bearer private", "OPENROUTER_API_KEY=private", "password: private",
		"sk-or-v1-private", "ghp_private12345678901234567890", "-----BEGIN PRIVATE KEY-----",
		"private\x00", "private\u202e", "private\u200b", "private@example.invalid",
		"/home/private/code", "/Users/private/code", "https://private.invalid/repo",
		"Label: true", `{"label":false}`, "Answer key = private", "Gold: private", "Verdict: private",
		"Model: private", "Author: private", "Harness=private", "Judge: private", "Cluster: private",
		"Report i02", "Family c91", "USD: 0.45", "Family c91.", "Row i01",
		"provider: private", "Candidate: private", "Reviewer: private", "ModelName: private",
		"Written by private", "openai/gpt-5", "SessionID=private", "RoutedUSD: 0.55",
		"CandidateModel=private", "Judge_model: private", "Answer: yes", "Expected label is true",
		"Model identity: private", "API key: private", "/private/data", "C:\\Users\\private",
	} {
		raw, err := json.Marshal(state)
		if err != nil {
			t.Fatal(err)
		}
		var out strings.Builder
		input := first + "\n" + strings.Replace(second, `"Reviewed finding"`, string(raw), 1)
		err = Run(t.Context(), strings.NewReader(input), &out, model, 2, true, noKey(t))
		if err == nil || out.Len() != 0 || strings.Contains(err.Error(), "private") {
			t.Fatalf("unsafe state %q: %v, %q", state, err, out.String())
		}
	}
}

func TestLaterID(t *testing.T) {
	in := strings.Replace(batch, "Report and reference", "Report i03.", 1)
	if err := Run(t.Context(), strings.NewReader(in), io.Discard, model, 3, true, noKey(t)); err == nil {
		t.Fatal("leaked an ID from a later row")
	}
}

// Stand in for Client.Decide, including its response validation contract.
func fakeProvider(t *testing.T, answer func(decisions.Request) string) decideFunc {
	t.Helper()
	return func(_ context.Context, req decisions.Request) (decisions.Result, error) {
		if req.Model != model || req.Validate() != nil {
			t.Fatal("unexpected request")
		}
		var result decisions.Result
		if json.Unmarshal([]byte(answer(req)), &result) != nil {
			return decisions.Result{}, errors.New("invalid response")
		}
		if err := result.Validate(req); err != nil {
			if result.Usage.Validate() != nil {
				return decisions.Result{}, err
			}
			return decisions.Result{Usage: result.Usage}, err
		}
		return result, nil
	}
}

func send(t *testing.T, input string, out io.Writer, decide decideFunc) error {
	t.Helper()
	packets, err := readBatch(t.Context(), strings.NewReader(input), model, 3)
	if err != nil {
		t.Fatal(err)
	}
	return submit(t.Context(), decide, packets, out)
}

func sameIssueRow(t *testing.T, state string) string {
	t.Helper()
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	return strings.NewReplacer("actionability", "same_issue", "v1", judge.SameIssueVersion,
		`"Report and reference"`, string(raw)).Replace(first)
}

func TestSameIssueCampaignRequest(t *testing.T) {
	const state = `{"Reference":["queue stalls","",""],"Report":["delay","worker.go","enqueue"]}`
	decide := fakeProvider(t, func(req decisions.Request) string {
		if len(req.Questions) != 1 || req.Questions[judge.SameIssueName] != judge.SameIssueQuestion() ||
			req.State != state {
			t.Fatalf("calibration differs from campaign matching: %+v", req)
		}
		return strings.Replace(good, "decision", "same", 1)
	})
	var out strings.Builder
	const want = `"Criterion":"same_issue","Version":"v2","Label":true,"Probability":0,"USD":0.15`
	if err := send(t, sameIssueRow(t, state), &out, decide); err != nil || !strings.Contains(out.String(), want) {
		t.Fatalf("got %q, %v", out.String(), err)
	}
	stale := strings.Replace(sameIssueRow(t, state), "v2", "v1", 1)
	if err := Run(t.Context(), strings.NewReader(stale), io.Discard, model, 1, true, noKey(t)); err == nil {
		t.Fatal("accepted the previous calibration version")
	}
}

func TestSameIssueRequiresCampaignState(t *testing.T) {
	for _, state := range []string{
		"Report and reference",
		`{"Reference":["claim","",""]}`,
		`{"Reference":["claim","",""],"Report":["claim",""]}`,
		`{"Reference":["claim","",""],"Report":["claim","","","extra"]}`,
		`{"Reference":["claim","",""],"Report":["claim","",null]}`,
		`{"Reference":["claim","",""],"Report":["claim","",""],"extra":"hidden"}`,
		`{"Report":["claim","",""],"Reference":["claim","",""]}`,
		`{"Reference":["claim","",""], "Report":["claim","",""]}`,
		`{"Reference":["claim","",""],"Report":["claim\nLabel: true","",""]}`,
	} {
		in := strings.NewReader(sameIssueRow(t, state))
		if err := Run(t.Context(), in, io.Discard, model, 1, true, noKey(t)); err == nil {
			t.Fatalf("accepted %q", state)
		}
	}
}

func TestBlindLive(t *testing.T) {
	states := []string{"Report and reference", "Reviewed finding", "New parser"}
	calls := 0
	decide := fakeProvider(t, func(req decisions.Request) string {
		q := req.Questions["decision"]
		if len(req.Questions) != 1 || q.Type != "noul" || req.State != states[calls] ||
			strings.Count(q.Instructions, "?") != 1 {
			t.Fatalf("unexpected payload %+v", req)
		}
		for _, hidden := range []string{"i01", "i02", "i03", "c91", "c92", "calibration", "holdout", "Label", "true", "false", "v1"} {
			if strings.Contains(q.Instructions, hidden) {
				t.Fatalf("leak %q", hidden)
			}
		}
		calls++
		return good
	})
	var out strings.Builder
	err := send(t, batch, &out, decide)
	const want = `{"ID":"i01","Cluster":"c91","Split":"calibration","Model":"example/judge-1.0","Criterion":"actionability","Version":"v1","Label":true,"Probability":0,"USD":0.15}
{"ID":"i02","Cluster":"c91","Split":"calibration","Model":"example/judge-1.0","Criterion":"supported","Version":"v1","Label":null,"Probability":0,"USD":0.15}
{"ID":"i03","Cluster":"c92","Split":"holdout","Model":"example/judge-1.0","Criterion":"reuse","Version":"v1","Label":false,"Probability":0,"USD":0.15}
`
	if err != nil || calls != 3 || out.String() != want {
		t.Fatalf("calls %d: %v\n%s", calls, err, out.String())
	}
}

func TestPropositions(t *testing.T) {
	seen := map[string]bool{}
	decide := fakeProvider(t, func(req decisions.Request) string {
		q := req.Questions["decision"]
		if seen[q.Instructions] || strings.Count(q.Instructions, "?") != 1 ||
			!strings.Contains(q.Instructions, "data") {
			t.Fatalf("expected distinct single question: %s", q.Instructions)
		}
		seen[q.Instructions] = true
		return good
	})
	for _, name := range strings.Fields(`supported authority_for_restriction invented_demand
		actionability materiality restriction reuse idiom architecture simplicity scope test_quality
		test_determinism test_coupling specification performance controls`) {
		row := strings.Replace(first, "actionability", name, 1)
		before := len(seen)
		if err := send(t, row, io.Discard, decide); err != nil || len(seen) != before+1 {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

func TestFailureAccounting(t *testing.T) {
	for _, tc := range []struct{ body, usd string }{
		{strings.Replace(good, "example/", "private/", 1), "0.15"},
		{strings.Replace(good, `"noul":0`, `"noul":1.1`, 1), "0.15"},
		{strings.Replace(good, "0.15", "null", 1), "null"},
		{strings.Replace(good, "0.15", "-1", 1), "null"},
		{"private", "null"},
	} {
		calls := 0
		decide := fakeProvider(t, func(decisions.Request) string {
			calls++
			if calls == 1 {
				return strings.Replace(good, "0.15", "0", 1)
			}
			return tc.body
		})
		var out strings.Builder
		err := send(t, batch, &out, decide)
		lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
		if err == nil || strings.Contains(err.Error()+out.String(), "private") || calls != 2 || len(lines) != 3 ||
			!strings.HasSuffix(lines[0], `"Probability":0,"USD":0}`) ||
			!strings.HasSuffix(lines[1], `"Probability":null,"USD":`+tc.usd+"}") ||
			!strings.HasSuffix(lines[2], `"Probability":null,"USD":null}`) {
			t.Fatalf("calls %d: %v\n%s", calls, err, out.String())
		}
	}
}

type badWriter struct{}

func (badWriter) Write([]byte) (int, error) { return 0, errors.New("private") }

func TestStopBeforeMoreCalls(t *testing.T) {
	calls := 0
	decide := fakeProvider(t, func(decisions.Request) string { calls++; return good })
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err := Run(ctx, strings.NewReader(batch), io.Discard, model, 3, true, noKey(t))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation: %v", err)
	}
	empty := func(name string) string {
		if name != "OPENROUTER_API_KEY" {
			t.Fatal("wrong key name")
		}
		return ""
	}
	if err := Run(t.Context(), strings.NewReader(batch), io.Discard, model, 3, true, empty); err == nil {
		t.Fatal("missing key")
	}
	err = send(t, batch, badWriter{}, decide)
	if err == nil || strings.Contains(err.Error(), "private") || !strings.Contains(err.Error(), "0.15") || calls != 1 {
		t.Fatalf("calls %d: %v", calls, err)
	}
}

func TestInterruptedBatch(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	packets, err := readBatch(ctx, strings.NewReader(batch), model, 3)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	decide := fakeProvider(t, func(decisions.Request) string {
		calls++
		cancel()
		return good
	})
	var out strings.Builder
	err = submit(ctx, decide, packets, &out)
	if !errors.Is(err, context.Canceled) || calls != 1 ||
		strings.Count(out.String(), `"Probability":null,"USD":null`) != 2 ||
		!strings.Contains(out.String(), `"Probability":0,"USD":0.15`) {
		t.Fatalf("calls %d: %v\n%s", calls, err, out.String())
	}
}

func TestStateBoundary(t *testing.T) {
	input := strings.Replace(first, "Report and reference", strings.Repeat(`\u00e9`, decisions.MaxStateBytes/2), 1)
	if err := Run(t.Context(), strings.NewReader(input), io.Discard, model, 1, false, noKey(t)); err != nil {
		t.Fatal(err)
	}
}
