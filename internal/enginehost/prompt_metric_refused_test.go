package enginehost

import (
	"maps"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"

	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/telemetry"
)

// promptRefusedCount returns the value of the orrery_prompt_refused_total series of p whose labels are exactly want. It
// reads the series from p's /metrics handler, as a scrape does.
func promptRefusedCount(t *testing.T, p *telemetry.Provider, want map[string]string) float64 {
	t.Helper()
	rec := httptest.NewRecorder()
	p.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /metrics status = %d, want %d", rec.Code, http.StatusOK)
	}
	parser := expfmt.NewTextParser(model.LegacyValidation)
	families, err := parser.TextToMetricFamilies(rec.Body)
	if err != nil {
		t.Fatalf("parse /metrics: %v", err)
	}
	family, ok := families["orrery_prompt_refused_total"]
	if !ok {
		t.Fatal("scrape has no orrery_prompt_refused_total family")
	}
	for _, m := range family.GetMetric() {
		labels := map[string]string{}
		for _, l := range m.GetLabel() {
			labels[l.GetName()] = l.GetValue()
		}
		if maps.Equal(labels, want) {
			return m.GetCounter().GetValue()
		}
	}
	t.Fatalf("orrery_prompt_refused_total has no series with labels %v", want)
	return 0
}

// TestPromptMetricRefusedStepCountsItsRefusal covers a step refused as too long: its refusal increments
// orrery_prompt_refused_total once, with the step's role, the folded name of its largest top-level heading as the section,
// and the terminal reason.
func TestPromptMetricRefusedStepCountsItsRefusal(t *testing.T) {
	t.Parallel()
	p, err := telemetry.New()
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	daemon, err := telemetry.NewDaemon(t.Context(), p, time.Unix(1_800_000_000, 0))
	if err != nil {
		t.Fatalf("NewDaemon: %v", err)
	}
	rig := newStepsRig(t, nil)
	rig.steps.metrics = daemon
	row := awaitRefusedEnd(t, rig, rig.steps, startRefusedStep(t, rig.steps, refusedPrompt("REFUSED")))
	if row.End != stepLoopEndFailed || row.Fault != store.StepFaultPrompt {
		t.Fatalf("end = %q fault = %q, want %s with fault %s", row.End, row.Fault, stepLoopEndFailed,
			store.StepFaultPrompt)
	}

	got := promptRefusedCount(t, p, map[string]string{
		"role": refusedRole, "section": "Watch", "reason": "blocking_limit",
	})
	if got != 1 {
		t.Fatalf("orrery_prompt_refused_total = %v, want 1", got)
	}
}
