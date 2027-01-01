package history_test

import (
	"encoding/json/v2"
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/joshsymonds/vada/internal/eval/bench"
	"github.com/joshsymonds/vada/internal/eval/corpus"
	"github.com/joshsymonds/vada/internal/eval/history"
)

const (
	revision = "0123456789abcdef0123456789abcdef01234567"
	clean    = `{"status":"done","result":"{\"status\":\"done\",\"summary\":\"private\"}","submissions":[],"fault":""}`
	claim    = `{"failure":"drops input","anchor":"source.go:4","reproduce":"send twice","rating":{},"experiment":{}}`
)

func discovery() bench.Case {
	item := bench.Case{
		ID: "example-review", Cluster: "example-design", Split: "development",
		Input: bench.Input{Kind: "discovery", Repo: "example-repo", Revision: revision, Prompt: "Review."},
		Gold:  bench.Gold{Evidence: []bench.Finding{{ID: "hidden", Claim: "closure only", Basis: "closure"}}},
	}
	for i, axis := range bench.Axes {
		item.Gold.Runs = append(item.Gold.Runs, bench.Record{
			ID: "example-" + axis, Axis: axis, Model: "example-model", Role: "Reviewer", Revision: revision,
			Status: "done", Answer: clean, StartMS: 1, EndMS: 8, Tokens: int64(i + 1), ListUSD: new(1.0),
		})
	}
	return item
}

func engineering(base, retained string) bench.Case {
	return bench.Case{
		ID: "example-change", Cluster: "example-design", Split: "development",
		Input: bench.Input{Kind: "engineering", Repo: "example-repo", Revision: base, Prompt: "Implement."},
		Gold: bench.Gold{Runs: []bench.Record{{
			ID: "example-run", Model: "example-model", Role: "Engineer", Revision: retained,
			Status: "ready", Answer: `{"status":"ready","summary":"private"}`, StartMS: 2, EndMS: 6, Tokens: 12,
		}}},
	}
}

func recorded(t *testing.T, item bench.Case) bench.Trial {
	t.Helper()
	data, err := json.Marshal(item)
	if err != nil {
		t.Fatal(err)
	}
	c, err := corpus.Read(strings.NewReader(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	return c.History[0]
}

func TestRestoreSubmissions(t *testing.T) {
	item := discovery()
	runs := item.Gold.Runs
	runs[0].Answer = strings.Replace(clean, "[]", `[{"id":"private-a","unix_millis":42,"claim":`+claim+`},
		{"id":"private-b","claim":{"failure":"also fails","anchor":"here","reproduce":"retry"}}]`, 1)
	runs[2].Answer = strings.Replace(clean, "[]", `[{"id":"private-c","claim":`+claim+`}]`, 1)
	trial := recorded(t, item)
	got, response, ok := history.Restore(item, trial)
	want := trial
	want.Status, want.ObservedTokens = "complete", new(int64(15))
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("trial = %+v, want %+v", got, want)
	}
	wantResponse := bench.Response{Findings: []bench.Finding{
		{
			ID:        "r1",
			Axis:      "conformance",
			Claim:     "drops input",
			Anchor:    "source.go:4",
			Reproduce: "send twice",
			Basis:     "candidate",
		},
		{ID: "r2", Axis: "conformance", Claim: "also fails", Anchor: "here", Reproduce: "retry", Basis: "candidate"},
		{
			ID:        "r3",
			Axis:      "controls",
			Claim:     "drops input",
			Anchor:    "source.go:4",
			Reproduce: "send twice",
			Basis:     "candidate",
		},
	}}
	if !ok || !reflect.DeepEqual(response, wantResponse) {
		t.Fatalf("response = %+v, gradeable = %v", response, ok)
	}
}

func TestRestoreCleanReview(t *testing.T) {
	item := discovery()
	got, response, ok := history.Restore(item, recorded(t, item))
	if !ok || got.Status != "complete" || len(response.Findings) != 0 || response.Summary != "" {
		t.Fatalf("explicitly empty submissions with nonempty gold: %+v %+v %v", got, response, ok)
	}
}

func TestRestoreRequiresReliableSubmissions(t *testing.T) {
	for _, answer := range []string{
		"", "malformed", "null", "{}", `{"status":"done","findings":[]}`,
		`{"status":"done","submissions":null}`, `{"status":"blocked","submissions":[]}`,
		`{"status":"done","submissions":[],"submissions":[]}`, `{"status":"done","submissions":[{}]}`,
		`{"status":"done","submissions":[{"claim":{"failure":"bad","anchor":"here","reproduce":" "}}]}`,
	} {
		item := discovery()
		item.Gold.Runs[0].Answer = strings.Replace(clean, "[]", `[{"id":"private","claim":`+claim+`}]`, 1)
		item.Gold.Runs[1].Answer = answer
		got, response, ok := history.Restore(item, recorded(t, item))
		if ok || len(response.Findings) != 0 || got.Status != "complete" {
			t.Errorf("answer %q gave %+v %+v %v", answer, got, response, ok)
		}
	}
	incomplete := discovery()
	incomplete.Gold.Runs = incomplete.Gold.Runs[1:]
	if _, _, ok := history.Restore(incomplete, recorded(t, incomplete)); ok {
		t.Error("accepted a packet missing a specialist")
	}
	for _, change := range []func([]bench.Record){
		func(r []bench.Record) { r[0].Axis = "unknown" },
		func(r []bench.Record) { r[0].Axis = r[1].Axis },
		func(r []bench.Record) { r[0].Revision = strings.Repeat("a", 40) },
	} {
		item := discovery()
		change(item.Gold.Runs)
		if _, _, ok := history.Restore(item, recorded(t, item)); ok {
			t.Error("accepted inconsistent run")
		}
	}
}

func TestRestoreExecution(t *testing.T) {
	for status, want := range map[string]string{
		"ready": "complete", "done": "complete", "blocked": "blocked", "missing": "unavailable",
		"": "unavailable", "timeout": "timeout", "infrastructure": "infrastructure", "unexpected": "unavailable",
	} {
		item := engineering(revision, revision)
		item.Gold.Runs[0].Status = status
		got, response, ok := history.Restore(item, recorded(t, item))
		if ok || got.Status != want || got.ObservedTokens == nil || *got.ObservedTokens != 12 ||
			!reflect.DeepEqual(response, bench.Response{}) {
			t.Errorf("engineering %q gave %+v %+v %v", status, got, response, ok)
		}
	}
	item := discovery()
	item.Gold.Runs[0].Status = "blocked"
	for _, status := range []string{"blocked", "unavailable"} {
		trial := recorded(t, item)
		got, _, ok := history.Restore(item, trial)
		if ok || got.Status != status || got.ObservedTokens == nil || *got.ObservedTokens != 15 {
			t.Errorf("incomplete Discovery: %+v %v", got, ok)
		}
		item.Gold.Runs[1].Status = "missing"
	}
}

func TestRestoreUnknownTokens(t *testing.T) {
	item := discovery()
	for i := range item.Gold.Runs {
		item.Gold.Runs[i].Tokens = 0
	}
	got, _, _ := history.Restore(item, recorded(t, item))
	if got.ObservedTokens != nil {
		t.Error("invented zero usage")
	}
	item.Gold.Runs[0].Tokens, item.Gold.Runs[1].Tokens = math.MaxInt64, 1
	got, _, _ = history.Restore(item, recorded(t, item))
	if got.ObservedTokens != nil {
		t.Error("overflowing total")
	}
}

func TestPipeline(t *testing.T) {
	item := engineering(revision, revision)
	for _, notes := range []string{`{"cohort":"commission"}`, `{"cohort":"initial-correction","more":1}`,
		`{"cohort":"subsequent-correction"}`, `{"cohort":"unknown"}`, `{"Cohort":"commission"}`, "invalid"} {
		item.Gold.Notes = notes
		if got, want := history.Pipeline(item), recorded(t, item).Pipeline; got != want {
			t.Errorf("%s: %s want %s", notes, got, want)
		}
	}
	item.Gold.Runs = nil
	item.Gold.Notes = `{"cohort":"commission"}`
	if history.Pipeline(item) != "engineering" || history.Pipeline(discovery()) != "five" {
		t.Error("standalone or Discovery pipeline")
	}
}
