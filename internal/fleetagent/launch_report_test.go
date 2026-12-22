package fleetagent_test

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleetagent"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// Synchronize on the node actually observing the loss. Returning an RPC
// error alone can race the next Take.
type launchReportLoss struct {
	slog.Handler
	seen chan struct{}
}

func (l launchReportLoss) Enabled(context.Context, slog.Level) bool { return true }

func (l launchReportLoss) Handle(_ context.Context, r slog.Record) error {
	if r.Message == "fleetagent: host-work result not sent" {
		l.seen <- struct{}{}
	}
	return nil
}

// Exercise the work loop with a counting launcher. A lost Report must be
// resent on reconnect. A launch redelivered while its Report is outstanding
// must use the saved result too.
func TestLaunchReportRedelivery(t *testing.T) {
	t.Parallel()
	for _, late := range []bool{false, true} {
		name := "report lost before reconnect"
		if late {
			name = "redelivery during report"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			launch := &fleetv1.Work{Id: "41", Kind: &fleetv1.Work_Launch{Launch: &fleetv1.Launch{
				Session: "s", Native: &fleetv1.LaunchSpec{Harness: "codex"},
			}}}
			seen, release := make(chan struct{}, 1), make(chan struct{})
			unblock := sync.OnceFunc(func() { close(release) })
			first := make(chan *fleetv1.Result, 1)
			var reported atomic.Bool
			refuse := func(r *fleetv1.ReportRequest) error {
				if reported.CompareAndSwap(false, true) {
					first <- r.GetResult()
					<-release
					return errRefused
				}
				return nil
			}
			drop := make(chan struct{})
			reconnect := takeStream{hold: true}
			if late {
				reconnect.works = []*fleetv1.Work{launch}
			}
			controller := newPaneController(refuse,
				takeStream{works: []*fleetv1.Work{launch}, beforeEnd: func() { <-drop }}, reconnect)
			host, clock := newCountingHostWork(), newFakeClock()
			cancel, done := startRecordTake(t, fleetagent.Config{
				StateDir: t.TempDir(), HostWork: host, Clock: clock,
				Logger: slog.New(launchReportLoss{slog.DiscardHandler, seen}),
			}, controller)
			t.Cleanup(unblock)
			want := <-first
			if !late {
				unblock()
				<-seen
			}
			close(drop)
			(<-clock.waits).ch <- time.Time{}
			got := (<-controller.reports).GetResult()
			if late {
				unblock()
				<-seen
			}
			stopRecordTake(t, cancel, done)
			if !proto.Equal(got, want) || got.GetId() != "41" || !got.GetOk() || host.countOf("41") != 1 {
				t.Fatalf("first %v, recovered %v, launches %d", want, got, host.countOf("41"))
			}
		})
	}
}
