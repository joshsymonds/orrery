package eval

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/vada/internal/eval/bench"
	"github.com/joshsymonds/vada/internal/eval/campaign"
	eng "github.com/joshsymonds/vada/internal/eval/engineering"
	"github.com/joshsymonds/vada/internal/eval/report"
	"github.com/joshsymonds/vada/internal/eval/score"
)

func TestOfflineTrialExport(t *testing.T) {
	cfg, dir := fixture(t)
	s, err := load(cfg, dir)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.run.Execute(t.Context(), false, func(context.Context, campaign.Request) campaign.Worker {
		return campaign.Worker{
			Status:          "complete",
			Rounds:          1,
			Requests:        1,
			InputTokens:     21,
			CacheReadTokens: 79,
			Response:        bench.Response{Summary: "private answer"},
		}
	}); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	args := []string{"compare", "--config", cfg, "--dir", dir, "--jsonl"}
	if err = Command(t.Context(), args, &buf, nil); err != nil {
		t.Fatal(err)
	}
	var trial bench.Trial
	if err = json.Unmarshal(buf.Bytes(), &trial); err != nil {
		t.Fatal(err)
	}
	if trial.Status != "complete" || trial.ObservedTokens == nil || *trial.ObservedTokens != 100 ||
		trial.Metrics["first_round"] != 1 ||
		trial.RoutedUSD != nil {
		t.Fatal(trial)
	}
	for _, word := range []string{"private answer", "secret", "brief", "Findings", "Patch"} {
		if strings.Contains(buf.String(), word) {
			t.Fatal("export exposed private data", word)
		}
	}
	if err = Command(t.Context(), append(append([]string{}, args...), "--baseline", cfg), &buf, nil); err == nil {
		t.Fatal("silently ignored baseline")
	}
}

func TestRubricCommandsRejectUnsafeCombinations(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "sample.jsonl")
	if err := os.WriteFile(file, []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"scenarios", "--dir", "relative"},
		{"scenarios", "--dir", dir, "--live"},
		{"calibrate", "--input", file, "--live"},
		{"calibrate", "--input", file, "extra"},
		{"questions", "--input", file, "--model", "typesafe/jev-1.16-20261216", "--live"},
		{"questions", "--input", file, "--live", "--max-questions", "2"},
		{"questions", "--model", "typesafe/jev-1.16-20261216", "--input", file, "--live", "--max-questions", "2"},
	} {
		var buf bytes.Buffer
		err := Command(
			t.Context(),
			args,
			&buf,
			func(string) string { t.Fatal("unexpected credential read"); return "" },
		)
		if err == nil || buf.Len() > 0 {
			t.Fatalf("%q produced %q, err=%v", args, buf.String(), err)
		}
	}
}

func TestGenerateScenarios(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "pack")
	var buf bytes.Buffer
	if err := Command(t.Context(), []string{"scenarios", "--dir", dir}, &buf, nil); err != nil {
		t.Fatal(err)
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) == 0 {
		t.Fatalf("no scenario artifacts, %v", err)
	}
}

func TestCounterfactualReplay(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "suite")
	if err := Command(t.Context(), []string{"scenarios", "--dir", dir}, &bytes.Buffer{}, nil); err != nil {
		t.Fatal(err)
	}
	var c config
	if err := readJSON(filepath.Join(dir, "plan.json"), &c); err != nil {
		t.Fatal(err)
	}
	c.CaseIDs = []string{"case-01", "case-02", "case-07"}
	c.Variants[0].Pipeline = "specialist-rigidity"
	c.MaxSteps = 3
	p := filepath.Join(dir, "pilot.json")
	writeJSONFile(t, p, c)
	s, err := load(p, filepath.Join(dir, "out"))
	if err != nil {
		t.Fatal(err)
	}
	if err = s.run.Execute(t.Context(), false, func(context.Context, campaign.Request) campaign.Worker {
		return campaign.Worker{Status: "complete", Rounds: 1, Response: bench.Response{Summary: "complete"}}
	}); err != nil {
		t.Fatal(err)
	}
	rows, err := s.rows(t.Context(), false)
	if err != nil || len(rows) != 3 {
		t.Fatalf("rows=%d err=%v", len(rows), err)
	}
	grades := map[string]assessment{}
	for _, r := range rows {
		id, idErr := s.id(r)
		if idErr != nil {
			t.Fatal(idErr)
		}
		if r.Trial.Kind == "engineering" {
			grades[id] = assessment{Engineering: &eng.Grades{Obligations: map[string]eng.Decision{
				"first": {Outcome: "yes", Ref: "test:1"}, "second": {Outcome: "yes", Ref: "test:2"},
			}}}
			continue
		}
		arm := "flag"
		if len(r.Case.Gold.Evidence) == 0 {
			arm = "accept"
		}
		grades[id] = assessment{Grades: score.Grades{
			Clean:     arm == "accept",
			Restraint: true,
			Counterfactual: &score.Counterfactual{
				Family:  "ceiling",
				Arm:     arm,
				Correct: &score.Observation{Value: new(arm == "accept"), Evidence: "quiet"},
			},
		}}
	}
	key := filepath.Join(dir, "grades")
	writeJSONFile(t, key, grades)
	var buf bytes.Buffer
	if err = s.compare(t.Context(), &buf, options{grades: key}); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"counterfactual_denominator", "unsupported_demand", "verified_recall", "obligation_yes", "specialist-rigidity"} {
		if !strings.Contains(buf.String(), v) {
			t.Errorf("missing %s", v)
		}
	}
	buf.Reset()
	if err = s.compare(t.Context(), &buf, options{grades: key, jsonl: true}); err != nil {
		t.Fatal(err)
	}
	trials, err := report.Read(&buf)
	if err != nil {
		t.Fatal(err)
	}
	var pairs int
	for _, trial := range trials {
		if value, ok := trial.Metrics["counterfactual"]; ok {
			pairs++
			if value != 0 {
				t.Fatal("a silent reviewer passed the positive arm")
			}
		}
	}
	if pairs != 1 {
		t.Fatal(pairs)
	}
}

func writeJSONFile(t *testing.T, path string, v any) {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestRubricKeyConsistency(t *testing.T) {
	var f criteria
	a := assessment{Grades: score.Grades{Restraint: true}}
	if err := f.validate("case", a); err != nil {
		t.Fatal(err)
	}
	if err := f.validate("case", assessment{}); err == nil {
		t.Fatal("restraint changed")
	}
	a.Engineering = &eng.Grades{}
	if _, err := (study{}).metrics(
		t.Context(),
		bench.Case{Input: bench.Input{Kind: "discovery"}},
		bench.Response{},
		a,
		false,
	); err == nil {
		t.Fatal("wrong kind")
	}
}

func TestOfflineRubricPackets(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"questions", "--input", "testdata/authority.jsonl", "--model", "example/judge-1.0"}, "offline preview: 12 questions"},
		{[]string{"calibrate", "--input", "calibration/testdata/synthetic.jsonl"}, "manual"},
	} {
		var out bytes.Buffer
		if err := Command(
			t.Context(),
			tc.args,
			&out,
			func(string) string { t.Fatal("offline read credentials"); return "" },
		); err != nil ||
			!strings.Contains(out.String(), tc.want) {
			t.Fatalf("expected %s, got %s err=%v", tc.want, out.String(), err)
		}
	}
}

func TestPrivateAnswerJoin(t *testing.T) {
	cfg, dir := fixture(t)
	s, err := load(cfg, dir)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.run.Execute(t.Context(), false, func(context.Context, campaign.Request) campaign.Worker {
		return campaign.Worker{Status: "complete", Response: bench.Response{Summary: "Insist on a cap"}}
	}); err != nil {
		t.Fatal(err)
	}
	invoke := func(verb string, extra ...string) (string, error) {
		var out bytes.Buffer
		args := append([]string{verb, "--config", cfg, "--dir", dir}, extra...)
		e := Command(t.Context(), args, &out, nil)
		return out.String(), e
	}
	blind, err := invoke("blind")
	var id struct{ ID string }
	if err != nil || json.Unmarshal([]byte(blind), &id) != nil || id.ID == "" || strings.Contains(blind, "Insist") {
		t.Fatal(blind, err)
	}
	line, err := invoke("compare", "--jsonl")
	var row struct{ BlindID string }
	if err != nil || json.Unmarshal([]byte(line), &row) != nil || row.BlindID != id.ID ||
		strings.Contains(line, "Insist") {
		t.Error(line, err)
	}
	detail, err := invoke("blind", "--summaries")
	if err != nil || !strings.Contains(detail, "Insist on a cap") || !strings.Contains(detail, id.ID) {
		t.Error(detail, err)
	}
	k := filepath.Join(dir, "badgrades")
	writeJSONFile(t, k, map[string]assessment{id.ID: {JudgeUSD: new(-1.0)}})
	if out, e := invoke("compare", "--grades", k, "--jsonl"); e == nil || out != "" {
		t.Error("invalid price exported", out, e)
	}
}

func TestCalibrationBudget(t *testing.T) {
	args := []string{"calibrate", "--input", "calibration/testdata/synthetic.jsonl"}
	var buf bytes.Buffer
	if err := Command(
		t.Context(),
		append(args, "--min-clusters", "1", "--max-wrong-yes", "0", "--max-wrong-no", "0.02"),
		&buf,
		nil,
	); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"MaxFalseAcceptRate":0,`, `"MaxFalseRejectRate":0.02`, `"MinClustersPerDecision":1`, `"Validation":"insufficient"`} {
		if !strings.Contains(buf.String(), want) {
			t.Fatal(buf.String())
		}
	}
	for _, flags := range [][]string{{"--min-clusters", "0"}, {"--max-wrong-yes", "NaN"}, {"--max-wrong-no", "-0.2"}, {"--max-wrong-yes", "1.1"}} {
		buf.Reset()
		if err := Command(t.Context(), append(args, flags...), &buf, nil); err == nil || buf.Len() != 0 {
			t.Fatal(flags)
		}
	}
}

func TestInvalidComparison(t *testing.T) {
	for _, status := range []string{"harness_failure", "infrastructure", "complete"} {
		t.Run(status, func(t *testing.T) {
			cfg, dir := fixture(t)
			s, err := load(cfg, dir)
			if err != nil {
				t.Fatal(err)
			}
			err = s.run.Execute(t.Context(), false, func(context.Context, campaign.Request) campaign.Worker {
				return campaign.Worker{
					Status:      status,
					Requests:    1,
					InputTokens: 12,
					RoutedUSD:   new(0.125),
					Response:    bench.Response{Summary: "private note"},
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			if err = s.compare(t.Context(), &out, options{jsonl: true}); err != nil {
				t.Fatal(err)
			}
			var r struct {
				BlindID, Status string
				ObservedTokens  int64
				RoutedUSD       float64
			}
			if err = json.Unmarshal(
				out.Bytes(),
				&r,
			); err != nil || r.Status != status || r.ObservedTokens != 12 ||
				r.RoutedUSD != 0.125 {
				t.Fatal(out.String(), err)
			}
			opts := options{}
			if status == complete {
				opts.grades = filepath.Join(t.TempDir(), "grades")
				writeJSONFile(
					t,
					opts.grades,
					map[string]any{r.BlindID: map[string]string{"EvidenceConcern": "private note"}},
				)
			} else if r.BlindID != "" {
				t.Fatal("invalid answer export")
			}
			out.Reset()
			err = s.compare(t.Context(), &out, opts)
			if err == nil || !strings.Contains(err.Error(), "comparison held") ||
				strings.Contains(err.Error(), "private note") ||
				out.Len() != 0 {
				t.Fatalf("published invalid comparison: %v %s", err, out.String())
			}
		})
	}
}
