// Package telemetry gives each process one OpenTelemetry meter provider that exports to a private Prometheus
// registry, the connect metrics option, the /metrics server, and the orreryd series. Nothing here exports traces,
// remote-writes or pushes to a collector: a scraper reads /metrics.
package telemetry

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"

	"connectrpc.com/connect"
	"connectrpc.com/otelconnect"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.opentelemetry.io/otel/attribute"
	otelprom "go.opentelemetry.io/otel/exporters/prometheus"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"

	"github.com/joshsymonds/orrery/internal/fleetctl"
	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/store"
)

// shutdownWait bounds how long Serve waits for in-flight scrapes once its context ends.
const shutdownWait = 5 * time.Second

// readHeaderTimeout bounds how long a scraper may take to send its request headers.
const readHeaderTimeout = 5 * time.Second

// The push failure classes. Each is present at 0 from NewDaemon.
const (
	classTransport = "transport"
	class4xx       = "4xx"
	class5xx       = "5xx"
	classOther     = "other"
)

// The explicit bucket bounds, in bytes, of orrery_prompt_bytes.
const (
	promptBucket16KiB   = 16 << 10
	promptBucket64KiB   = 64 << 10
	promptBucket256KiB  = 256 << 10
	promptBucket512KiB  = 512 << 10
	promptBucket1MiB    = 1 << 20
	promptBucket1536KiB = 1536 << 10
	promptBucket2MiB    = 2 << 20
	promptBucket3MiB    = 3 << 20
	promptBucket4MiB    = 4 << 20
	promptBucket8MiB    = 8 << 20
)

// Provider owns the process's meter provider and the private registry its metrics are exposed on.
type Provider struct {
	registry      *prometheus.Registry
	meterProvider *sdkmetric.MeterProvider
	interceptor   *otelconnect.Interceptor
}

// New returns a Provider on a fresh registry, never the global default registerer.
func New() (*Provider, error) {
	registry := prometheus.NewRegistry()
	if err := registry.Register(collectors.NewProcessCollector(collectors.ProcessCollectorOpts{})); err != nil {
		return nil, fmt.Errorf("register process collector: %w", err)
	}
	reader, err := otelprom.New(
		otelprom.WithRegisterer(registry),
		otelprom.WithoutScopeInfo(),
		otelprom.WithoutTargetInfo(),
	)
	if err != nil {
		return nil, fmt.Errorf("create prometheus exporter: %w", err)
	}
	meterProvider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	interceptor, err := otelconnect.NewInterceptor(
		otelconnect.WithMeterProvider(meterProvider),
		otelconnect.WithoutTracing(),
		otelconnect.WithAttributeFilter(keepAttribute),
	)
	if err != nil {
		return nil, fmt.Errorf("create connect interceptor: %w", err)
	}
	return &Provider{registry: registry, meterProvider: meterProvider, interceptor: interceptor}, nil
}

// keepAttribute keeps the two labels of the connect metrics: rpc.method is the procedure and
// rpc.response.status_code is the code. Every other attribute otelconnect adds is dropped.
func keepAttribute(_ connect.Spec, kv attribute.KeyValue) bool {
	return kv.Key == "rpc.method" || kv.Key == "rpc.response.status_code"
}

// HandlerOptions record the server metrics of every RPC on the handler they are passed to.
func (p *Provider) HandlerOptions() []connect.HandlerOption {
	return []connect.HandlerOption{connect.WithInterceptors(p.interceptor)}
}

// Handler serves the registry's exposition.
func (p *Provider) Handler() http.Handler {
	return promhttp.HandlerFor(p.registry, promhttp.HandlerOpts{})
}

// Serve answers GET /metrics from Handler on ln until ctx ends. It then shuts down within shutdownWait and returns nil.
func (p *Provider) Serve(ctx context.Context, ln net.Listener) error {
	return p.serve(ctx, ln, nil)
}

// ServeWithAlerts is Serve, and also answers POST /alerts with alerts.
func (p *Provider) ServeWithAlerts(ctx context.Context, ln net.Listener, alerts http.Handler) error {
	return p.serve(ctx, ln, alerts)
}

// serve is Serve with the POST /alerts handler mounted when alerts is not nil.
func (p *Provider) serve(ctx context.Context, ln net.Listener, alerts http.Handler) error {
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", p.Handler())
	if alerts != nil {
		mux.Handle("POST /alerts", alerts)
	}
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: readHeaderTimeout}

	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	select {
	case err := <-done:
		return fmt.Errorf("serve metrics: %w", err)
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownWait)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		// Shutdown ran out of time with a scrape still in flight. Close drops it.
		if closeErr := srv.Close(); closeErr != nil {
			return fmt.Errorf("close metrics server: %w", closeErr)
		}
	}
	if err := <-done; !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("serve metrics: %w", err)
	}
	return nil
}

// Daemon records the orreryd series. Every method on a nil Daemon does nothing.
type Daemon struct {
	sessionPersistence metric.Float64Histogram
	ready              metric.Float64Gauge
	pushFailures       metric.Int64Counter
	holderLosses       metric.Int64Counter
	writerWait         metric.Float64Counter
	writerBacklogAge   metric.Float64Gauge
	storeSlowCalls     metric.Int64Counter
	promptBytes        metric.Int64Histogram
	promptRefused      metric.Int64Counter
}

// DaemonOption adds to the series NewDaemon registers.
type DaemonOption func(*daemonConfig)

// daemonConfig is what the DaemonOptions set before NewDaemon registers its series.
type daemonConfig struct {
	usage    *ledger.Reader
	inbox    *store.Reader
	inboxNow func() time.Time
}

// WithInbox registers orrery_host_inbox_oldest_age_seconds, which reads reader at each collection and observes each
// online host's oldest untaken inbox item at now. A nil reader registers nothing.
func WithInbox(reader *store.Reader, now func() time.Time) DaemonOption {
	return func(c *daemonConfig) {
		c.inbox = reader
		c.inboxNow = now
	}
}

// NewDaemon registers the orreryd series on p and records start as the start timestamp. The prompt and session
// persistence series appear on their first observations. The options add the series they name.
func NewDaemon(ctx context.Context, p *Provider, start time.Time, opts ...DaemonOption) (*Daemon, error) {
	var cfg daemonConfig
	for _, opt := range opts {
		opt(&cfg)
	}
	if cfg.usage != nil {
		if err := p.registry.Register(newLedgerMetrics(cfg.usage)); err != nil {
			return nil, fmt.Errorf("register ledger metrics: %w", err)
		}
	}
	meter := p.meterProvider.Meter("github.com/joshsymonds/orrery/internal/telemetry")
	startGauge, err := meter.Float64Gauge(
		"orrery_start_timestamp_seconds",
		metric.WithDescription("Unix time at which the process started."),
	)
	if err != nil {
		return nil, fmt.Errorf("create start timestamp gauge: %w", err)
	}
	ready, err := meter.Float64Gauge(
		"orrery_ready_timestamp_seconds",
		metric.WithDescription("Unix time at which the daemon became ready, 0 until then."),
	)
	if err != nil {
		return nil, fmt.Errorf("create ready timestamp gauge: %w", err)
	}
	pushFailures, err := meter.Int64Counter(
		"orrery_push_failures_total",
		metric.WithDescription("Failed pushes, by class of failure."),
	)
	if err != nil {
		return nil, fmt.Errorf("create push failures counter: %w", err)
	}
	holderLosses, err := meter.Int64Counter(
		"orrery_holder_losses_total",
		metric.WithDescription("Times the daemon lost its holder."),
	)
	if err != nil {
		return nil, fmt.Errorf("create holder losses counter: %w", err)
	}
	promptBytes, err := meter.Int64Histogram(
		"orrery_prompt_bytes",
		metric.WithDescription("Bytes of each prompt sent, by role and section."),
		metric.WithExplicitBucketBoundaries(
			promptBucket16KiB, promptBucket64KiB, promptBucket256KiB, promptBucket512KiB, promptBucket1MiB,
			promptBucket1536KiB, promptBucket2MiB, promptBucket3MiB, promptBucket4MiB, promptBucket8MiB,
		),
	)
	if err != nil {
		return nil, fmt.Errorf("create prompt bytes histogram: %w", err)
	}
	promptRefused, err := meter.Int64Counter(
		"orrery_prompt_refused_total",
		metric.WithDescription("Prompts refused for size, by role, section and reason."),
	)
	if err != nil {
		return nil, fmt.Errorf("create prompt refused counter: %w", err)
	}
	if cfg.inbox != nil {
		err = registerInboxGauge(meter, cfg.inbox, cfg.inboxNow)
		if err != nil {
			return nil, err
		}
	}

	startGauge.Record(ctx, unixSeconds(start))
	ready.Record(ctx, 0)
	holderLosses.Add(ctx, 0)
	for _, class := range []string{classTransport, class4xx, class5xx, classOther} {
		pushFailures.Add(ctx, 0, metric.WithAttributes(attribute.String("class", class)))
	}
	d := &Daemon{
		ready:         ready,
		pushFailures:  pushFailures,
		holderLosses:  holderLosses,
		promptBytes:   promptBytes,
		promptRefused: promptRefused,
	}
	if writerErr := d.registerWriter(ctx, meter); writerErr != nil {
		return nil, writerErr
	}
	return d, nil
}

func (d *Daemon) registerWriter(ctx context.Context, meter metric.Meter) error {
	writerWait, err := meter.Float64Counter(
		"orrery_writer_wait_seconds_total",
		metric.WithDescription("Seconds spent waiting on the writer."),
	)
	if err != nil {
		return fmt.Errorf("create writer wait counter: %w", err)
	}
	writerBacklogAge, err := meter.Float64Gauge(
		"orrery_writer_backlog_age_seconds",
		metric.WithDescription("Age in seconds of the oldest write in the writer backlog."),
	)
	if err != nil {
		return fmt.Errorf("create writer backlog age gauge: %w", err)
	}
	storeSlowCalls, err := meter.Int64Counter(
		"orrery_store_slow_calls_total",
		metric.WithDescription("Store calls that took longer than 100 ms."),
	)
	if err != nil {
		return fmt.Errorf("create store slow calls counter: %w", err)
	}
	// Include the receipt and persistence targets and cover long stalls.
	seconds := []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2, 5, 10, 30, 60, 300, 600}
	sessionPersistence, err := meter.Float64Histogram(
		"orrery_session_persistence_seconds",
		metric.WithDescription(
			"Seconds from enqueue of the oldest operation in a committed session batch through persistence.",
		),
		metric.WithExplicitBucketBoundaries(seconds...),
	)
	if err != nil {
		return fmt.Errorf("create session persistence histogram: %w", err)
	}
	writerWait.Add(ctx, 0)
	writerBacklogAge.Record(ctx, 0)
	storeSlowCalls.Add(ctx, 0)
	d.writerWait = writerWait
	d.writerBacklogAge = writerBacklogAge
	d.storeSlowCalls = storeSlowCalls
	d.sessionPersistence = sessionPersistence
	return nil
}

// Ready records at as the time the daemon became ready.
func (d *Daemon) Ready(ctx context.Context, at time.Time) {
	if d == nil {
		return
	}
	d.ready.Record(ctx, unixSeconds(at))
}

// PushFailed counts a failed push by the class of its HTTP status. Status 0 means no response was received.
func (d *Daemon) PushFailed(ctx context.Context, status int) {
	if d == nil {
		return
	}
	class := attribute.String("class", pushFailureClass(status))
	d.pushFailures.Add(ctx, 1, metric.WithAttributes(class))
}

// HolderLost counts one loss of the holder.
func (d *Daemon) HolderLost(ctx context.Context) {
	if d == nil {
		return
	}
	d.holderLosses.Add(ctx, 1)
}

// SessionPersisted records the age of the oldest operation in a successful flush.
func (d *Daemon) SessionPersisted(ctx context.Context, age time.Duration) {
	if d != nil {
		d.sessionPersistence.Record(ctx, age.Seconds())
	}
}

// WriterWaited adds wait to the time spent waiting on the writer.
func (d *Daemon) WriterWaited(ctx context.Context, wait time.Duration) {
	if d == nil {
		return
	}
	d.writerWait.Add(ctx, wait.Seconds())
}

// StoreSlowCall counts one store call that took longer than 100 ms.
func (d *Daemon) StoreSlowCall(ctx context.Context) {
	if d == nil {
		return
	}
	d.storeSlowCalls.Add(ctx, 1)
}

// WriterBacklog records age as the age of the oldest write in the writer backlog.
func (d *Daemon) WriterBacklog(ctx context.Context, age time.Duration) {
	if d == nil {
		return
	}
	d.writerBacklogAge.Record(ctx, age.Seconds())
}

// PromptSent records one prompt of bytes bytes sent by role, from section.
func (d *Daemon) PromptSent(ctx context.Context, role, section string, bytes int64) {
	if d == nil {
		return
	}
	d.promptBytes.Record(ctx, bytes, metric.WithAttributes(
		attribute.String("role", role),
		attribute.String("section", section),
	))
}

// PromptRefused counts one prompt, from role and section, that was refused for reason.
func (d *Daemon) PromptRefused(ctx context.Context, role, section, reason string) {
	if d == nil {
		return
	}
	d.promptRefused.Add(ctx, 1, metric.WithAttributes(
		attribute.String("role", role),
		attribute.String("section", section),
		attribute.String("reason", reason),
	))
}

// registerInboxGauge registers orrery_host_inbox_oldest_age_seconds on meter. Each collection reads reader and observes
// one value per online host: the seconds since the host's oldest untaken inbox item was queued, judged at now, or 0
// when it has none. A host that is offline or was never heard is not observed, so it has no series.
func registerInboxGauge(meter metric.Meter, reader *store.Reader, now func() time.Time) error {
	_, err := meter.Float64ObservableGauge(
		"orrery_host_inbox_oldest_age_seconds",
		metric.WithDescription("Seconds since each online host's oldest untaken inbox item was queued, 0 when none."),
		metric.WithFloat64Callback(func(ctx context.Context, o metric.Float64Observer) error {
			return observeInbox(ctx, o, reader, now())
		}),
	)
	if err != nil {
		return fmt.Errorf("create host inbox age gauge: %w", err)
	}
	return nil
}

// observeInbox observes, at now, the oldest untaken inbox age of each host in reader's store that is online. A store
// that is unavailable holds no reports, so nothing is observed for it.
func observeInbox(ctx context.Context, observer metric.Float64Observer, reader *store.Reader, now time.Time) error {
	reports, err := reader.HostReports(ctx)
	if errors.Is(err, store.ErrUnavailable) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read host reports: %w", err)
	}
	stats, err := reader.InboxStats(ctx)
	if errors.Is(err, store.ErrUnavailable) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read inbox stats: %w", err)
	}
	for _, report := range reports {
		if !fleetctl.Online(report.Heard, now) {
			continue
		}
		var age time.Duration
		if stat, ok := stats[report.Host]; ok {
			age = max(0, now.Sub(stat.FirstQueued))
		}
		observer.Observe(age.Seconds(), metric.WithAttributes(attribute.String("host", report.Host)))
	}
	return nil
}

// pushFailureClass names the class of a failed push by its HTTP status.
func pushFailureClass(status int) string {
	switch {
	case status == 0:
		return classTransport
	case status >= 400 && status <= 499:
		return class4xx
	case status >= 500 && status <= 599:
		return class5xx
	default:
		return classOther
	}
}

// unixSeconds is t as fractional unix seconds, the unit of the timestamp gauges.
func unixSeconds(t time.Time) float64 {
	return float64(t.Unix()) + float64(t.Nanosecond())/1e9
}
