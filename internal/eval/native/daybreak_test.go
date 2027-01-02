package native_test

import (
	"strings"
	"testing"

	"github.com/joshsymonds/vada/internal/eval/native"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

func daybreak() native.Job {
	j := discovery()
	j.Agent, j.Model = "", "gpt-6-sol+daybreak"
	j.Axes, j.Prompt = []string{"controls"}, "Check only the specified redaction guarantee."
	return j
}

func serveDaybreak(t *testing.T, j native.Job) (native.Config, *engine) {
	t.Helper()
	cfg, e := serve(t, j)
	e.agent.Agent, e.agent.Model = "eval-sol", "gpt-6-sol"
	e.codexModels = []string{j.Model}
	e.row.Agent = "vada-codex"
	e.row.Result = `{"status":"done","summary":"guarantee met","findings":[]}`
	return cfg, e
}

func TestDaybreakRun(t *testing.T) {
	j := daybreak()
	cfg, e := serveDaybreak(t, j)
	got, err := native.Run(t.Context(), cfg, j)
	if err != nil || got.Status != "complete" || got.ResolvedModel != j.Model ||
		got.Response.Summary != "guarantee met" {
		t.Fatalf("result %+v, error %v", got, err)
	}
	r := e.start.Load()
	if r == nil || r.Agent != "" || r.Harness != j.Harness || r.Model != j.Model || r.Effort != j.Effort ||
		r.Host != cfg.Host || r.Workspace != j.Workspace || r.Revision != j.Revision || !r.ReadOnly ||
		!strings.HasSuffix(r.Prompt, j.Prompt) || e.models.Load() != 2 {
		t.Fatalf("start %v, catalog checks %d", r, e.models.Load())
	}
	checkSchema(t, r.Schema, e.row.Result)
}

func TestDaybreakAdmission(t *testing.T) {
	j := daybreak()
	cfg, e := serveDaybreak(t, j)
	for _, change := range []func(*native.Job){
		func(j *native.Job) { j.Agent = "eval-sol" },
		func(j *native.Job) { j.Model = "gpt-6-sol" },
		func(j *native.Job) { j.Harness = "muse" },
		func(j *native.Job) { j.Effort = "high+extra" },
		func(j *native.Job) { j.Effort = "" },
	} {
		bad := j
		change(&bad)
		if _, err := native.Run(t.Context(), cfg, bad); err == nil || e.models.Load() != 0 {
			t.Fatalf("admitted %+v", bad)
		}
	}
	e.agent.Agent, e.agent.Model = "", j.Model
	e.codexModels = []string{"gpt-6-sol"}
	if _, err := native.Run(t.Context(), cfg, j); err == nil || e.models.Load() != 1 || e.opened.Load() {
		t.Fatalf("expected catalog refusal before watch, got %v", err)
	}
}

func TestDaybreakRowBinding(t *testing.T) {
	for _, mode := range []string{"agent", "model", "harness", "lost", "lostAgent", "lostModel"} {
		t.Run(mode, func(t *testing.T) {
			j := daybreak()
			cfg, e := serveDaybreak(t, j)
			e.lostStart = strings.HasPrefix(mode, "lost")
			if e.lostStart {
				e.row.End = ""
				e.listed = []*v1.Step{e.row}
			}
			switch mode {
			case "agent", "lostAgent":
				e.row.Agent = ""
			case "model", "lostModel":
				e.row.Model = "gpt-6-sol"
			case "harness":
				e.row.Harness = "muse"
			}
			got, err := native.Run(t.Context(), cfg, j)
			wantID, wantStops := stepID, int32(1)
			if e.lostStart && mode != "lost" {
				wantID, wantStops = "", 0
			}
			if err == nil || got.Uncertain != (wantID == "") || got.StepID != wantID ||
				e.stops.Load() != wantStops || (e.lists.Load() == 1) != e.lostStart {
				t.Fatalf("result %+v, error %v, stops %d", got, err, e.stops.Load())
			}
		})
	}
}

func TestDaybreakRefusal(t *testing.T) {
	for _, mode := range []string{"start", "submission"} {
		t.Run(mode, func(t *testing.T) {
			j := daybreak()
			cfg, e := serveDaybreak(t, j)
			e.refused = mode == "start"
			e.row.End, e.row.Status, e.row.Result, e.row.Reason = "failed", "", "", "no Daybreak access"
			got, err := native.Run(t.Context(), cfg, j)
			if err == nil || got.Status != "infrastructure" || got.Uncertain || e.start.Load() == nil ||
				e.lists.Load() != 0 || e.stops.Load() != 0 {
				t.Fatalf("result %+v, error %v", got, err)
			}
			if e.refused {
				if got.StepID != "" || !strings.Contains(err.Error(), "workspace refused") {
					t.Fatalf("lost refusal: %+v, %v", got, err)
				}
			} else if got.StepID != stepID || got.End != "failed" || got.Reason != e.row.Reason {
				t.Fatalf("lost failed step: %+v", got)
			}
		})
	}
}
