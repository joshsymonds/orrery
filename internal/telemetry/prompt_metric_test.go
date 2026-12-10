package telemetry_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	dto "github.com/prometheus/client_model/go"

	"github.com/joshsymonds/orrery/internal/promptsize"
	"github.com/joshsymonds/orrery/internal/telemetry"
)

// TestPromptMetricAbsentBeforeObservation registers the daemon series and scrapes them before any prompt is observed:
// no orrery_prompt_* family may appear, since the prompt labels are open.
func TestPromptMetricAbsentBeforeObservation(t *testing.T) {
	t.Parallel()

	p, err := telemetry.New()
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := telemetry.NewDaemon(t.Context(), p, time.Unix(1_800_000_000, 0)); err != nil {
		t.Fatalf("NewDaemon: %v", err)
	}

	for name := range scrape(t, p) {
		if strings.HasPrefix(name, "orrery_prompt_") {
			t.Fatalf("scrape has %s before any prompt was observed, want no orrery_prompt_* family", name)
		}
	}
}

// TestPromptMetricPromptSentRecordsBytesHistogram sends one 200000-byte prompt from role planner and section system.
// The histogram has one sample of that size with the role and section labels, and its le="262144" bucket counts it.
func TestPromptMetricPromptSentRecordsBytesHistogram(t *testing.T) {
	t.Parallel()

	p, err := telemetry.New()
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	d, err := telemetry.NewDaemon(t.Context(), p, time.Unix(1_800_000_000, 0))
	if err != nil {
		t.Fatalf("NewDaemon: %v", err)
	}
	const size = 200_000
	d.PromptSent(t.Context(), "planner", "system", size)

	families := scrape(t, p)
	family, ok := families["orrery_prompt_bytes"]
	if !ok {
		t.Fatal("scrape has no orrery_prompt_bytes family")
	}
	if got := family.GetType(); got != dto.MetricType_HISTOGRAM {
		t.Fatalf("orrery_prompt_bytes type = %v, want %v", got, dto.MetricType_HISTOGRAM)
	}
	series := promptSeries(t, family, map[string]string{"role": "planner", "section": "system"})
	histogram := series.GetHistogram()
	if got := histogram.GetSampleCount(); got != 1 {
		t.Fatalf("orrery_prompt_bytes_count = %d, want 1", got)
	}
	if got := histogram.GetSampleSum(); got != size {
		t.Fatalf("orrery_prompt_bytes_sum = %v, want %d", got, size)
	}
	var bucket *dto.Bucket
	for _, b := range histogram.GetBucket() {
		if b.GetUpperBound() == 262144 {
			bucket = b
		}
	}
	if bucket == nil {
		t.Fatal("orrery_prompt_bytes has no le=\"262144\" bucket")
	}
	if got := bucket.GetCumulativeCount(); got != 1 {
		t.Fatalf("orrery_prompt_bytes{le=\"262144\"} = %d, want 1", got)
	}
}

// TestPromptMetricPromptRefusedCountsByLabels refuses one prompt from role planner and section system for reason
// too_long. The counter is 1 with exactly those three labels.
func TestPromptMetricPromptRefusedCountsByLabels(t *testing.T) {
	t.Parallel()

	p, err := telemetry.New()
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	d, err := telemetry.NewDaemon(t.Context(), p, time.Unix(1_800_000_000, 0))
	if err != nil {
		t.Fatalf("NewDaemon: %v", err)
	}
	d.PromptRefused(t.Context(), "planner", "system", "too_long")

	families := scrape(t, p)
	got := sample(t, families, "orrery_prompt_refused_total", map[string]string{
		"role":    "planner",
		"section": "system",
		"reason":  "too_long",
	})
	if got != 1 {
		t.Fatalf("orrery_prompt_refused_total = %v, want 1", got)
	}
}

// TestPromptMetricNilDaemonDoesNothing calls both prompt methods on a nil Daemon, which must neither panic nor record.
func TestPromptMetricNilDaemonDoesNothing(t *testing.T) {
	t.Parallel()

	var d *telemetry.Daemon
	d.PromptSent(t.Context(), "planner", "system", 200_000)
	d.PromptRefused(t.Context(), "planner", "system", "too_long")
}

// TestPromptMetricScrapeServesACutMultibyteSection measures a prompt whose heading's é straddles byte 80 of its name,
// then observes that prompt's Heading through PromptSent and PromptRefused. The name is cut before é, so the scrape
// answers 200 and holds orrery_prompt_bytes; with an invalid name the exporter would answer 500.
func TestPromptMetricScrapeServesACutMultibyteSection(t *testing.T) {
	t.Parallel()

	p, err := telemetry.New()
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	d, err := telemetry.NewDaemon(t.Context(), p, time.Unix(1_800_000_000, 0))
	if err != nil {
		t.Fatalf("NewDaemon: %v", err)
	}
	text := "## a" + strings.Repeat("x", 78) + "é tail\nbody\n"
	size := promptsize.Measure(text)
	d.PromptSent(t.Context(), "step", size.Heading(), size.Bytes)
	d.PromptRefused(t.Context(), "step", size.Heading(), "prompt_too_long")

	rec := httptest.NewRecorder()
	p.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /metrics status = %d, want %d", rec.Code, http.StatusOK)
	}
	if !strings.Contains(rec.Body.String(), "orrery_prompt_bytes") {
		t.Fatal("GET /metrics body has no orrery_prompt_bytes family")
	}
}

// promptSeries returns the series of family whose labels are exactly want.
func promptSeries(t *testing.T, family *dto.MetricFamily, want map[string]string) *dto.Metric {
	t.Helper()
	for _, m := range family.GetMetric() {
		if sameLabels(labelsOf(m.GetLabel()), want) {
			return m
		}
	}
	t.Fatalf("%s has no series with labels %v", family.GetName(), want)
	return nil
}
