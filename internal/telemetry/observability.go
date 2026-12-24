package telemetry

import (
	"context"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/joshsymonds/orrery/internal/ledger"
)

// WithLedger exports controller and gateway accounting once, on the daemon.
func WithLedger(r *ledger.Reader) DaemonOption {
	return func(c *daemonConfig) { c.usage = r }
}

type ledgerMetrics struct {
	reader                             *ledger.Reader
	counts, errors, open, duration, up *prometheus.Desc
}

func newLedgerMetrics(r *ledger.Reader) *ledgerMetrics {
	labels := []string{"kind", "outcome", "usage"}
	return &ledgerMetrics{
		reader: r,
		counts: prometheus.NewDesc(
			"orrery_llm_observations_total",
			"Finalized observations by boundary, outcome and usage evidence.",
			labels,
			nil,
		),
		duration: prometheus.NewDesc(
			"orrery_llm_interval_seconds_total",
			"Sum of observed intervals, including overlaps.",
			labels,
			nil,
		),
		errors: prometheus.NewDesc(
			"orrery_llm_write_failures_total",
			"Ledger write errors retained after rollback.",
			[]string{"operation"},
			nil,
		),
		open: prometheus.NewDesc(
			"orrery_llm_open",
			"Observations without a terminal result.",
			[]string{"kind"},
			nil,
		),
		up: prometheus.NewDesc("orrery_llm_ledger_readable", "Whether the observations could be read.", nil, nil),
	}
}

func (m *ledgerMetrics) Describe(ch chan<- *prometheus.Desc) {
	for _, d := range []*prometheus.Desc{m.counts, m.duration, m.errors, m.open, m.up} {
		ch <- d
	}
}

func (m *ledgerMetrics) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	rows, err := m.reader.Counters(ctx)
	if err != nil {
		ch <- prometheus.MustNewConstMetric(m.up, prometheus.GaugeValue, 0)
		return
	}
	ch <- prometheus.MustNewConstMetric(m.up, prometheus.GaugeValue, 1)
	for _, c := range rows {
		switch c.Outcome {
		case "write_failure":
			ch <- prometheus.MustNewConstMetric(m.errors, prometheus.CounterValue, float64(c.Count), c.Kind)
		case "open":
			ch <- prometheus.MustNewConstMetric(m.open, prometheus.GaugeValue, float64(c.Count), c.Kind)
		default:
			ch <- prometheus.MustNewConstMetric(m.counts, prometheus.CounterValue, float64(c.Count), c.Kind, c.Outcome, c.Usage)
			if c.Milliseconds > 0 {
				ch <- prometheus.MustNewConstMetric(m.duration, prometheus.CounterValue, float64(c.Milliseconds)/float64(time.Second/time.Millisecond), c.Kind, c.Outcome, c.Usage)
			}
		}
	}
}
