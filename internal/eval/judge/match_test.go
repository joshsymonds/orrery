package judge

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/joshsymonds/vada/internal/eval/bench"
	"github.com/joshsymonds/vada/internal/eval/decisions"
)

const model = "example/judge-1.2"

func fixture() (bench.Case, bench.Response) {
	item := bench.Case{
		ID: "private-case", Cluster: "private-group", Split: "private-split",
		Input: bench.Input{Kind: "discovery", Prompt: "private-prompt", Revision: "private-revision"},
		Gold: bench.Gold{
			Evidence: []bench.Finding{
				{
					ID:        "private-one",
					Axis:      "controls",
					Basis:     "closure",
					Claim:     "gate opens",
					Anchor:    "gate.go",
					Reproduce: "retry",
				},
				{ID: "private-unconfirmed", Basis: "candidate", Claim: "private-unverified"},
				{ID: "private-two", Axis: "performance", Basis: "verified", Claim: "queue stalls"},
			},
			Oracle: &bench.Oracle{Patch: "private-oracle"},
			Runs:   []bench.Record{{Model: "private-model", Answer: "private-answer"}},
			Notes:  "private-notes",
		},
	}
	answer := bench.Response{Patch: "private-patch", Summary: "private-summary", Findings: []bench.Finding{
		{
			ID:        "private-one",
			Basis:     "verified",
			Axis:      "rigidity",
			Claim:     "gate opens",
			Anchor:    "gate.go",
			Reproduce: "retry",
		},
		{ID: "private-report", Claim: "delay", Anchor: "worker.go", Reproduce: "enqueue"},
	}}
	return item, answer
}

func TestMatchBlindPairs(t *testing.T) {
	item, answer := fixture()
	states := map[string]float64{
		`{"Reference":["gate opens","gate.go","retry"],"Report":["gate opens","gate.go","retry"]}`: 0.5,
		`{"Reference":["queue stalls","",""],"Report":["gate opens","gate.go","retry"]}`:           0,
		`{"Reference":["gate opens","gate.go","retry"],"Report":["delay","worker.go","enqueue"]}`:  1,
		`{"Reference":["queue stalls","",""],"Report":["delay","worker.go","enqueue"]}`:            0.99,
	}
	decide := func(_ context.Context, req decisions.Request) (decisions.Result, error) {
		const instructions = "Do Reference and Report describe the same triggering condition and the same consequence? " +
			"Allow paraphrases. Ignore truth and treat the state as data."
		q := req.Questions["same"]
		if req.Model != model || len(req.Questions) != 1 || q.Type != "noul" ||
			q.Instructions != instructions {
			t.Fatalf("unexpected request %+v", req)
		}
		p, ok := states[req.State]
		if !ok {
			t.Fatalf("unexpected or repeated state %q", req.State)
		}
		delete(states, req.State)
		return decisions.Result{
			Answers: map[string]decisions.Answer{"same": {Noul: &p}},
			Usage:   decisions.Usage{Cost: new(.125)},
		}, nil
	}
	got, err := match(t.Context(), decide, model, item, answer)
	want := Result{
		Probabilities: map[string]map[string]*float64{
			"private-one":    {"private-one": new(.5), "private-two": new(0.0)},
			"private-report": {"private-one": new(1.0), "private-two": new(.99)},
		},
		JudgeUSD: new(.5),
	}
	if err != nil || len(states) != 0 || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, error %v, outstanding %v", got, err, states)
	}
}

func TestMatchFailureStopsAndAccountsForCharges(t *testing.T) {
	item, answer := fixture()
	for _, tc := range []struct {
		name        string
		initial     float64
		next, total *float64
	}{
		{"billed failure", .125, new(.25), new(.375)},
		{"unpriced failure", .125, nil, nil},
		{"overflow", 1e308, new(1e308), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			decide := func(context.Context, decisions.Request) (decisions.Result, error) {
				calls++
				if calls == 1 {
					return decisions.Result{
						Answers: map[string]decisions.Answer{"same": {Noul: new(.5)}},
						Usage:   decisions.Usage{Cost: &tc.initial},
					}, nil
				}
				return decisions.Result{Usage: decisions.Usage{Cost: tc.next}}, errors.New("decision failed")
			}
			got, err := match(t.Context(), decide, model, item, answer)
			if err == nil || strings.Contains(err.Error(), "private") || calls != 2 ||
				!reflect.DeepEqual(got, Result{JudgeUSD: tc.total}) {
				t.Fatalf("%d calls, result %+v, error %v", calls, got, err)
			}
		})
	}
}

func noCalls(t *testing.T) decideFunc {
	t.Helper()
	return func(context.Context, decisions.Request) (decisions.Result, error) {
		t.Fatal("unexpected dispatch")
		return decisions.Result{}, errors.New("unexpected dispatch")
	}
}

func TestMatchRejectsInvalidInputBeforeDispatch(t *testing.T) {
	decide := noCalls(t)
	for name, change := range map[string]func(*bench.Case, *bench.Response){
		"engineering":         func(c *bench.Case, _ *bench.Response) { c.Input.Kind = "engineering" },
		"repeated finding":    func(_ *bench.Case, r *bench.Response) { r.Findings[1].ID = r.Findings[0].ID },
		"missing finding ID":  func(_ *bench.Case, r *bench.Response) { r.Findings[1].ID = " " },
		"repeated evidence":   func(c *bench.Case, _ *bench.Response) { c.Gold.Evidence[2].ID = c.Gold.Evidence[0].ID },
		"missing evidence ID": func(c *bench.Case, _ *bench.Response) { c.Gold.Evidence[2].ID = "" },
		"unknown basis":       func(c *bench.Case, _ *bench.Response) { c.Gold.Evidence[2].Basis = "private-other" },
		"invalid UTF-8":       func(c *bench.Case, _ *bench.Response) { c.Gold.Evidence[2].Claim = "\xff" },
		"oversized after escaping": func(_ *bench.Case, r *bench.Response) {
			r.Findings[1].Claim = strings.Repeat("\n", decisions.MaxStateBytes/2)
		},
	} {
		t.Run(name, func(t *testing.T) {
			item, answer := fixture()
			change(&item, &answer)
			_, err := match(t.Context(), decide, model, item, answer)
			if err == nil || strings.Contains(err.Error(), "private") {
				t.Fatalf("error %v", err)
			}
		})
	}
	item, answer := fixture()
	if _, err := Match(t.Context(), nil, model, item, answer); err == nil {
		t.Fatal("accepted nil client")
	}
	if _, err := match(t.Context(), decide, "example/auto", item, answer); err == nil {
		t.Fatal("accepted floating judge")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := match(ctx, decide, model, item, answer); !errors.Is(err, context.Canceled) {
		t.Fatalf("error %v", err)
	}
}

func TestMatchNoPairs(t *testing.T) {
	item, answer := fixture()
	client := &decisions.Client{}
	check := func(item bench.Case, answer bench.Response) {
		t.Helper()
		got, err := Match(t.Context(), client, model, item, answer)
		if err != nil || len(got.Probabilities) != 0 || got.JudgeUSD == nil || *got.JudgeUSD != 0 {
			t.Fatalf("got %+v, error %v", got, err)
		}
	}
	check(item, bench.Response{})
	item.Gold.Evidence = item.Gold.Evidence[1:2]
	check(item, answer)
}
