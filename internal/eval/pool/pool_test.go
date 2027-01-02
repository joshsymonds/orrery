package pool

import (
	"bytes"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/vada/internal/eval/bench"
	"github.com/joshsymonds/vada/internal/eval/report"
	"github.com/joshsymonds/vada/internal/eval/score"
)

func packet(id string) bench.Case {
	return bench.Case{
		ID: id, Cluster: "example-design", Split: "development",
		Input: bench.Input{Kind: "discovery", Repo: "example-repo", Revision: "rev", Prompt: "Review " + id},
	}
}

func replay(c bench.Case) Row {
	return Row{Case: c, Trial: bench.Trial{
		CaseID: c.ID, Cluster: c.Cluster, Split: c.Split, Kind: c.Input.Kind,
		Model: "example-model", Effort: "high", Harness: "example-harness", Route: "local", Pipeline: "five",
		Repeat: 1, Status: "complete", WallMS: 5, RoutedUSD: new(1.5), ListUSD: new(2.0),
		JudgeUSD: new(0.25), ObservedTokens: new(int64(20)),
	}}
}

func group(t *testing.T, rows []Row, corpus ...bench.Case) []Row {
	t.Helper()
	got, err := Group(rows, corpus)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestGroupDiscovery(t *testing.T) {
	a, b, c := packet("a"), packet("b"), packet("c")
	root := bench.Finding{ID: "root", Axis: "controls", Claim: "private reference", Basis: "closure"}
	other := bench.Finding{ID: "second", Axis: "performance", Basis: "verified"}
	a.Gold = bench.Gold{Notes: "private", Evidence: []bench.Finding{root}, Runs: []bench.Record{{Answer: "hidden"}}}
	b.Gold.Notes = `{"state":"linked_elsewhere","subjects":[{"root":"root","owner":"a"}]}`
	c.Gold.Evidence = []bench.Finding{root, other}

	report := bench.Finding{ID: "r1", Claim: "same failure", Anchor: "example.go", Reproduce: "run", Axis: "controls"}
	extra := bench.Finding{ID: "r2", Claim: "another failure"}
	rows := []Row{replay(b), replay(a), replay(c)}
	rows[0].Response = bench.Response{Findings: []bench.Finding{report, extra}, Summary: "model name"}
	rows[1].Response.Findings = []bench.Finding{report}
	rows[2].Trial.WallMS = 9
	rows[2].Trial.ListUSD = nil
	got := group(t, rows, a, b, c)
	if len(got) != 1 {
		t.Fatalf("got %d rows, want one Candidate", len(got))
	}
	unit := got[0]
	if unit.Case.ID == "" || slices.Contains([]string{a.ID, b.ID, c.ID}, unit.Case.ID) {
		t.Fatalf("missing Candidate identity: %q", unit.Case.ID)
	}
	wantTrial := rows[0].Trial
	wantTrial.CaseID, wantTrial.WallMS = unit.Case.ID, 19
	wantTrial.RoutedUSD, wantTrial.ListUSD, wantTrial.JudgeUSD = new(4.5), nil, new(0.75)
	wantTrial.ObservedTokens = new(int64(60))
	if !reflect.DeepEqual(unit.Trial, wantTrial) {
		t.Fatalf("trial = %+v, want %+v", unit.Trial, wantTrial)
	}
	wantCase := a
	wantCase.ID = unit.Case.ID
	wantCase.Input.Prompt = "Review b\n\nReview a\n\nReview c"
	wantCase.Gold = bench.Gold{Evidence: []bench.Finding{root, other}}
	if !reflect.DeepEqual(unit.Case, wantCase) {
		t.Errorf("pooled case = %+v, want %+v", unit.Case, wantCase)
	}
	duplicate := report
	duplicate.ID = "r3"
	wantResponse := bench.Response{Findings: []bench.Finding{report, extra, duplicate}}
	if !reflect.DeepEqual(unit.Response, wantResponse) {
		t.Errorf("response = %+v, want %+v", unit.Response, wantResponse)
	}
	if rows[1].Response.Findings[0] != report || *rows[0].Trial.RoutedUSD != 1.5 ||
		*rows[0].Trial.ObservedTokens != 20 {
		t.Error("grouping mutated packet data")
	}
	grades := score.Grades{Findings: map[string]score.Judgment{
		"r1": {Manual: &score.Verdict{Outcome: "match", ID: root.ID}},
	}}
	metrics, err := score.Score(unit.Case, unit.Response, grades)
	if err != nil || metrics["recall"] != 0.5 || metrics["duplicates"] != 1 || metrics["unresolved"] != 1 {
		t.Fatalf("cross-packet scoring = %v, %v", metrics, err)
	}
}

func TestGroupOrderAndSelection(t *testing.T) {
	a, b, c := packet("a"), packet("b"), packet("c")
	b.Gold.Evidence = []bench.Finding{{ID: "not-selected"}}
	brief := packet("brief")
	brief.Input.Kind = "engineering"
	brief.Gold.Oracle = &bench.Oracle{Patch: "hidden"}
	engineer := replay(brief)
	engineer.Trial.Pipeline = "engineering"
	engineer.Response.Patch = "change"
	partialA, partialC := replay(a), replay(c)
	partialA.Trial.Repeat, partialC.Trial.Repeat = 2, 2
	rows := []Row{partialC, replay(a), engineer, partialA, replay(b), replay(c)}
	got := group(t, rows, a, b, c, brief)
	if len(got) != 4 || got[1].Trial.Pipeline != "five" || got[1].Trial.WallMS != 15 {
		t.Fatalf("expected pooled row at first sibling, got %+v", got)
	}
	partialA.Trial.Pipeline, partialC.Trial.Pipeline = "five-packet", "five-packet"
	if !reflect.DeepEqual(got[0], partialC) || !reflect.DeepEqual(got[2], engineer) ||
		!reflect.DeepEqual(got[3], partialA) {
		t.Errorf("partial or engineering rows changed or reordered: %+v", got)
	}
	if len(group(t, nil, a, b, c)) != 0 {
		t.Fatal("unsupplied packets generated trials")
	}
}

func TestGroupProfileAndRepeat(t *testing.T) {
	a, b := packet("a"), packet("b")
	for name, change := range map[string]func(*bench.Trial){
		"model":    func(p *bench.Trial) { p.Model = "other" },
		"effort":   func(p *bench.Trial) { p.Effort = "low" },
		"harness":  func(p *bench.Trial) { p.Harness = "other" },
		"route":    func(p *bench.Trial) { p.Route = "other" },
		"pipeline": func(p *bench.Trial) { p.Pipeline = "one" },
		"repeat":   func(p *bench.Trial) { p.Repeat++ },
	} {
		t.Run(name, func(t *testing.T) {
			x, y := replay(a), replay(b)
			change(&x.Trial)
			change(&y.Trial)
			got := group(t, []Row{replay(a), y, replay(b), x}, a, b)
			if len(got) != 2 || got[0].Case.ID != got[1].Case.ID || got[0].Trial.CaseID != got[1].Trial.CaseID ||
				got[0].Trial.WallMS != 10 || got[1].Trial.WallMS != 10 {
				t.Fatalf("profiles did not pair by Candidate: %+v", got)
			}
			partial := group(t, []Row{replay(a), y}, a, b)
			if len(partial) != 2 || !strings.HasSuffix(partial[0].Trial.Pipeline, "-packet") ||
				!strings.HasSuffix(partial[1].Trial.Pipeline, "-packet") {
				t.Fatalf("mixed profiles counted as complete: %+v", partial)
			}
		})
	}
}

func TestSpecialistComparisonSeparatesPartialSelectionFromFailedTrial(t *testing.T) {
	a, b := packet("a"), packet("b")
	x, y, partial := replay(a), replay(b), replay(a)
	x.Trial.Pipeline, y.Trial.Pipeline = "specialist-controls", "specialist-controls"
	y.Trial.Status, y.Trial.ObservedTokens = "blocked", nil
	partial.Trial.Pipeline = "specialist-rigidity"
	partial.Response.Findings = []bench.Finding{{ID: "r1", Claim: "only rigidity"}}

	rows := group(t, []Row{replay(a), x, partial, y, replay(b)}, a, b)
	if len(rows) != 3 {
		t.Fatalf("expected team, failed specialist and partial specialist, got %+v", rows)
	}
	team, failed, single := rows[0], rows[1], rows[2]
	if failed.Trial.CaseID != team.Trial.CaseID || failed.Trial.Status != "blocked" ||
		failed.Trial.ObservedTokens != nil || len(failed.Response.Findings) != 0 || team.Trial.Status != "complete" {
		t.Fatalf("failed sibling changed other trials or lost status: %+v", rows)
	}
	partial.Trial.Pipeline += "-packet"
	if !reflect.DeepEqual(single, partial) {
		t.Fatalf("partial selection changed: %+v", single)
	}

	base := report.Profile{Model: team.Trial.Model, Effort: team.Trial.Effort, Harness: team.Trial.Harness,
		Route: team.Trial.Route, Pipeline: "five"}
	var out bytes.Buffer
	if err := report.Write(&out, []bench.Trial{team.Trial, failed.Trial, single.Trial}, &base); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"specialist-controls", "specialist-rigidity-packet", "1 matched", "0 matched"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in comparison: %s", want, out.String())
		}
	}
}

func TestGroupCandidateIdentity(t *testing.T) {
	cases := []bench.Case{packet("a"), packet("b"), packet("c"), packet("d")}
	cases[1].Input.Repo = "another"
	cases[2].Input.Revision = "another"
	cases[3].Cluster = "another"
	rows := []Row{replay(cases[0]), replay(cases[1]), replay(cases[2]), replay(cases[3])}
	got := group(t, rows, cases...)
	seen := map[string]bool{}
	for _, r := range got {
		if r.Trial.Pipeline != "five" || seen[r.Case.ID] || r.Case.ID != r.Trial.CaseID {
			t.Fatalf("ambiguous singleton Candidate: %+v", r)
		}
		seen[r.Case.ID] = true
	}
	if len(seen) != len(rows) {
		t.Fatalf("got %d Candidates, want %d", len(seen), len(rows))
	}
}

func TestGroupOutcomes(t *testing.T) {
	a, b := packet("a"), packet("b")
	for _, pair := range []struct{ first, second, want string }{
		{"complete", "blocked", "blocked"},
		{"timeout", "complete", "timeout"},
		{"timeout", "infrastructure", "infrastructure"},
		{"ungraded", "ungraded", "ungraded"},
		{"complete", "ungraded", "ungraded"},
		{"unavailable", "ungraded", "unavailable"},
		{"ungraded", "blocked", "blocked"},
	} {
		x, y := replay(a), replay(b)
		x.Trial.Status, y.Trial.Status = pair.first, pair.second
		x.Trial.RoutedUSD, y.Trial.JudgeUSD, y.Trial.ObservedTokens = nil, nil, nil
		got := group(t, []Row{x, y}, a, b)
		if len(got) != 1 || got[0].Trial.Status != pair.want || got[0].Trial.WallMS != 10 ||
			got[0].Trial.RoutedUSD != nil || got[0].Trial.JudgeUSD != nil || got[0].Trial.ObservedTokens != nil ||
			got[0].Trial.ListUSD == nil || *got[0].Trial.ListUSD != 4 {
			t.Errorf("%s + %s = %+v, want %s with partial measurements", pair.first, pair.second, got, pair.want)
		}
	}
}

func TestGroupRejectsAmbiguousRows(t *testing.T) {
	a, b := packet("a"), packet("b")
	a.Gold.Evidence = []bench.Finding{{ID: "root", Claim: "private"}}

	x, y := replay(a), replay(b)
	for name, change := range map[string]func(*Row){
		"duplicate":        func(r *Row) { *r = x },
		"unknown":          func(r *Row) { *r = replay(packet("c")) },
		"trial":            func(r *Row) { r.Trial.CaseID = a.ID },
		"kind":             func(r *Row) { r.Case.Input.Kind = "engineering" },
		"revision":         func(r *Row) { r.Case.Input.Revision = "other" },
		"status":           func(r *Row) { r.Trial.Status = "unknown" },
		"elapsed overflow": func(r *Row) { r.Trial.WallMS = math.MaxInt64 },
	} {
		t.Run(name, func(t *testing.T) {
			row := y
			change(&row)
			got, err := Group([]Row{x, row}, []bench.Case{a, b})
			if err == nil || got != nil || strings.Contains(err.Error(), "private") {
				t.Fatalf("got %+v, %v, want a redacted error", got, err)
			}
		})
	}
}

func TestGroupRejectsConflictingEvidence(t *testing.T) {
	a, b := packet("a"), packet("b")
	a.Gold.Evidence = []bench.Finding{{ID: "root", Claim: "private"}}
	b.Gold.Evidence = []bench.Finding{{ID: "root", Claim: "conflict"}}
	got, err := Group([]Row{replay(a), replay(b)}, []bench.Case{a, b})
	if err == nil || got != nil || strings.Contains(err.Error(), "private") {
		t.Fatalf("got %+v, %v, want a redacted error", got, err)
	}
}

func TestGroupUnknownTotals(t *testing.T) {
	a, b := packet("a"), packet("b")
	x, y := replay(a), replay(b)
	x.Trial.ObservedTokens = new(int64(math.MaxInt64))
	x.Trial.ListUSD, y.Trial.ListUSD = new(math.MaxFloat64), new(math.MaxFloat64)
	x.Trial.RoutedUSD, y.Trial.RoutedUSD = new(0.0), new(0.0)
	got := group(t, []Row{x, y}, a, b)
	if len(got) != 1 || got[0].Trial.ObservedTokens != nil || got[0].Trial.ListUSD != nil ||
		got[0].Trial.RoutedUSD == nil || *got[0].Trial.RoutedUSD != 0 {
		t.Fatalf("expected unknown overflows and known zero, got %+v", got)
	}
}

func TestGroupRejectsRepeatedCorpusPacket(t *testing.T) {
	a := packet("a")
	if _, err := Group([]Row{replay(a)}, []bench.Case{a, a}); err == nil {
		t.Fatal("duplicate packet changed the expected sibling count")
	}
}

func TestHistoricalElapsedTime(t *testing.T) {
	cases := []bench.Case{
		{
			ID:    "a",
			Input: bench.Input{Kind: "discovery"},
			Gold:  bench.Gold{Runs: []bench.Record{{StartMS: 10, EndMS: 20}}},
		},
		{
			ID:    "b",
			Input: bench.Input{Kind: "discovery"},
			Gold:  bench.Gold{Runs: []bench.Record{{StartMS: 11, EndMS: 21}}},
		},
	}
	rows := make([]Row, 0, len(cases))
	for _, c := range cases {
		rows = append(
			rows,
			Row{
				Case: c,
				Trial: bench.Trial{
					CaseID:  c.ID,
					Kind:    "discovery",
					Harness: "recorded",
					Route:   "historical",
					Status:  "complete",
					WallMS:  10,
				},
			},
		)
	}
	got, err := Group(rows, cases)
	if err != nil || len(got) != 1 || got[0].Trial.WallMS != 11 {
		t.Fatalf("expected elapsed time for overlapping calls, got %+v %v", got, err)
	}
}

func TestHarnessFailureInvalidatesPacketGroup(t *testing.T) {
	a, b := packet("a"), packet("b")
	x, y := replay(a), replay(b)
	y.Trial.Status = "harness_failure"
	got := group(t, []Row{x, y}, a, b)
	if len(got) != 1 || got[0].Trial.Status != "harness_failure" || *got[0].Trial.ObservedTokens != 40 ||
		*got[0].Trial.RoutedUSD != 3 {
		t.Fatalf("invalidated trial lost failure or usage: %+v", got)
	}
	var out bytes.Buffer
	if err := report.Write(
		&out,
		[]bench.Trial{got[0].Trial},
		nil,
	); err != nil ||
		!strings.Contains(out.String(), "harness_failure") {
		t.Fatalf("missing harness failure: %s %v", out.String(), err)
	}
}
