package fleetagent_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleetagent"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// removedTell is what the records-removed listener of a test is told of one Work: the id of the Work, and the errors of
// os.Stat on its started and done files, which are fs.ErrNotExist for a file that is gone.
type removedTell struct {
	id         string
	startedErr error
	doneErr    error
}

// startWatch is the HostWork of the unset test. Its Answer of a Work sends the error of os.Stat on the Work's started
// file on stats, before the Work is carried out, and then answers the Work as the embedded HostWork does.
type startWatch struct {
	fleetagent.HostWork
	stateDir string
	stats    chan error
}

// Answer checks the started file of work, then answers work as the embedded HostWork does.
func (w startWatch) Answer(ctx context.Context, work *fleetv1.Work) *fleetv1.Result {
	_, err := os.Stat(filepath.Join(w.stateDir, "fleet", "started", work.GetId()))
	w.stats <- err
	return w.HostWork.Answer(ctx, work)
}

// startAckedTake runs Take under cfg, with the host's name, the build of the record tests, and controller as its Fleet,
// in its own goroutine, as startRecordTake does. Its Fleet signals the id of each Result that controller accepts on
// acked. A test that waits for each ack before it stops the Take stops it after each Report has returned, so the
// Work's records are removed by the agent and not cut short by the cancel.
func startAckedTake(
	t *testing.T, cfg fleetagent.Config, controller *feedFleet, acked chan string,
) (context.CancelFunc, <-chan error) {
	t.Helper()
	cfg.Host = testHost
	cfg.Build = testBuild
	cfg.Fleet = ackedClient{FleetClient: newTakeClient(t, controller), acked: acked}
	cfg.Clock = newFakeClock()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	done := make(chan error, 1)
	go func() { done <- fleetagent.Take(ctx, cfg) }()
	return cancel, done
}

// TestAgentRecordsRemovedListenerToldOnceFilesGone delivers two Works, and checks that the records-removed listener is
// told of each of them once, and that when it is told, the Work's started and done files are both gone. The Take is
// stopped once the controller has accepted each Result, and its return waits for every run to settle, so every tell
// has been made by then.
func TestAgentRecordsRemovedListenerToldOnceFilesGone(t *testing.T) {
	t.Parallel()
	stateDir := t.TempDir()
	tells := make(chan removedTell, 4)
	controller := &feedFleet{works: make(chan *fleetv1.Work, 2), reports: make(chan *fleetv1.ReportRequest, 4)}
	cfg := fleetagent.Config{
		StateDir: stateDir,
		HostWork: newCountingHostWork(),
		RecordsRemoved: func(id string) {
			_, startedErr := os.Stat(filepath.Join(stateDir, "fleet", "started", id))
			_, doneErr := os.Stat(filepath.Join(stateDir, "fleet", "done", id))
			tells <- removedTell{id: id, startedErr: startedErr, doneErr: doneErr}
		},
	}
	acked := make(chan string, 2)
	cancel, done := startAckedTake(t, cfg, controller, acked)
	works := []*fleetv1.Work{sessionsWork("1"), sessionsWork("2")}
	for _, work := range works {
		controller.works <- work
	}
	for range works {
		if result := (<-controller.reports).GetResult(); !result.GetOk() {
			t.Errorf("result of work %s = %v, want ok", result.GetId(), result)
		}
	}
	for range works {
		<-acked
	}
	stopRecordTake(t, cancel, done)

	close(tells)
	told := make(map[string]int, len(works))
	for tell := range tells {
		told[tell.id]++
		if !errors.Is(tell.startedErr, fs.ErrNotExist) {
			t.Errorf("when work %s was told, its started file was still there: stat error %v", tell.id, tell.startedErr)
		}
		if !errors.Is(tell.doneErr, fs.ErrNotExist) {
			t.Errorf("when work %s was told, its done file was still there: stat error %v", tell.id, tell.doneErr)
		}
	}
	for _, work := range works {
		if n := told[work.GetId()]; n != 1 {
			t.Errorf("records-removed listener was told of work %s %d times, want once", work.GetId(), n)
		}
	}
	if len(told) != len(works) {
		t.Errorf("records-removed listener was told of %d works, want %d", len(told), len(works))
	}
}

// TestAgentRecordsRemovedListenerUnsetChangesNothing delivers the two Works of the listener test with no listener set.
// Each Work's started file is there when the Work is carried out, each Work is carried out once and answered, and once
// the Take has ended no record is left, as the agent removes them with no listener.
func TestAgentRecordsRemovedListenerUnsetChangesNothing(t *testing.T) {
	t.Parallel()
	stateDir := t.TempDir()
	controller := &feedFleet{works: make(chan *fleetv1.Work, 2), reports: make(chan *fleetv1.ReportRequest, 4)}
	host := newCountingHostWork()
	stats := make(chan error, 2)
	cfg := fleetagent.Config{
		StateDir: stateDir,
		HostWork: startWatch{HostWork: host, stateDir: stateDir, stats: stats},
	}
	acked := make(chan string, 2)
	cancel, done := startAckedTake(t, cfg, controller, acked)
	works := []*fleetv1.Work{sessionsWork("1"), sessionsWork("2")}
	for _, work := range works {
		controller.works <- work
	}
	for range works {
		if result := (<-controller.reports).GetResult(); !result.GetOk() {
			t.Errorf("result of work %s = %v, want ok", result.GetId(), result)
		}
	}
	for range works {
		<-acked
	}
	stopRecordTake(t, cancel, done)

	for range works {
		if err := <-stats; err != nil {
			t.Errorf("started file of a work was not there when it was carried out: %v", err)
		}
	}
	for _, work := range works {
		if n := host.countOf(work.GetId()); n != 1 {
			t.Errorf("work %s was carried out %d times, want once", work.GetId(), n)
		}
	}
	if names := recordNames(t, stateDir, "started"); len(names) != 0 {
		t.Errorf("started files left once the Take ended: %v", names)
	}
	if names := recordNames(t, stateDir, "done"); len(names) != 0 {
		t.Errorf("done files left once the Take ended: %v", names)
	}
}
