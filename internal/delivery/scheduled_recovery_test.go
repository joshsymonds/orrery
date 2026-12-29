package delivery

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
	"github.com/joshsymonds/orrery/internal/delivery/scheduling/reuse"
	"github.com/joshsymonds/orrery/internal/delivery/scheduling/transport"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// These write faults start after the cold-learning boundary exercised in
// TestSchedulingSharesOneLaunch. No process is needed to recover a claim.
func claimedPair(t *testing.T) *captureFixture {
	t.Helper()
	return scheduledPair(t, &v1.SchedulingPolicy{})
}

func scheduledPair(t *testing.T, policy *v1.SchedulingPolicy) *captureFixture {
	t.Helper()
	f := newCaptureFixture(t)
	ctx := t.Context()
	f.shell(t, "touch flake.nix flake.lock; git add .; "+commit)
	s := f.state(t)
	q := &v1.Capture{Argv: []string{"true"}, Schedule: &v1.Schedule{Cpus: 1, MemoryMib: 512, Reuse: true}}
	if err := f.configure(
		ctx,
		s,
		&v1.ProjectRecipe{Activate: "flake", Shell: "ci", Scheduling: policy},
		"",
	); err != nil {
		t.Fatal(err)
	}
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	p, err := f.approvedProfile(s.Environment.Version)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.changeRoster(ctx, func(r *roster) error {
		r.Hosts["local"] = enrolled{}
		r.Closures[closureKey(p.activation(), runtime.GOOS+"/"+runtime.GOARCH)] = digestOf("closure")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	h := schedulerBuilder()
	h.ID = "local"
	if err = f.ledger.SetHost(ctx, h); err != nil {
		t.Fatal(err)
	}
	f.openSharing(ctx)
	t.Cleanup(func() { f.closeSharing(ctx) })
	for _, id := range []string{"first", "second"} {
		if _, err = f.capture(ctx, f.Controller, engineer, id, q); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func (f *captureFixture) recoverClaims(t *testing.T) {
	t.Helper()
	ctx := t.Context()
	if err := f.advance(ctx, f.state(t)); err != nil {
		t.Fatal(err)
	}
	s := f.state(t)
	snap, err := f.ledger.Snapshot(ctx)
	if err != nil || len(snap.Queue) != 1 || s.attempt("second").Placement.Original != s.attempt("first").Execution {
		t.Fatalf("queue %+v %v attempts %v", snap.Queue, err, s.Attempts)
	}
}

// The old controller admitted claims without a profile digest for approved sources.
type legacySharing struct{ sharing }

func (legacySharing) Approve(_ context.Context, r reuse.Request) (reuse.Grant, error) {
	return reuse.Grant{Approved: true, Boundary: r.Inputs.Repository, Version: "opt-in/1", MaxAge: keepResults}, nil
}

func TestSharedLegacyPairAcrossRestart(t *testing.T) {
	f := scheduledPair(t, &v1.SchedulingPolicy{Hosts: []*v1.HostGrant{{Host: "local"}}})
	ctx, s := t.Context(), f.state(t)
	f.closeSharing(ctx)
	store, err := reuse.Open(filepath.Join(f.root, "results"), legacySharing{sharing{f.Controller}}, reuse.Options{
		Now: f.now, Retain: keepResults, History: keepReceipts, MaxBytes: resultBytes, MaxAttempts: resultCount,
	})
	if err != nil {
		t.Fatal(err)
	}
	f.shared = store
	p, err := f.approvedProfile(s.Environment.Version)
	if err != nil {
		t.Fatal(err)
	}
	a, b := s.attempt("first"), s.attempt("second")
	for _, attempt := range []*v1.CommandAttempt{a, b} {
		dir := f.spool(attempt)
		o, failure := readRecord[order](dir, orderFile)
		if failure != nil {
			t.Fatal(failure)
		}
		// Before project grouping, both the project and budget used the source key.
		o.Request.Project, o.Activation = p.Source, p.activation()
		asked, failure := f.question(ctx, dir, o.consumer(), o)
		if failure != nil {
			t.Fatal(failure)
		}
		delete(asked.Inputs.External, "profile")
		if failure = persist(filepath.Join(dir, sharedFile), asked); failure != nil {
			t.Fatal(failure)
		}
	}
	f.recoverClaims(t)
	dir := f.spool(a)
	o, fl, r := physicalResult(t, f, a)
	fl.Launch, fl.Reservation.Host, fl.Reservation.LaunchedAt = "worker", fl.Target.Host, f.now()
	if err = persist(filepath.Join(dir, flightFile), fl); err != nil {
		t.Fatal(err)
	}
	f.closeSharing(ctx)
	f.Controller = f.restarted()
	f.openSharing(ctx)
	asked, err := readRecord[reuse.Request](f.spool(b), sharedFile)
	if err != nil {
		t.Fatal(err)
	}
	if d, failure := f.shared.Claim(ctx, *asked); failure != nil || !d.Replayed || d.Kind != reuse.Join {
		t.Fatal("lost existing subscription", d, failure)
	}
	asked.Consumer, asked.Attempt = s.id+"/third/third", "third"
	if d, failure := f.shared.Claim(ctx, *asked); failure != nil || d.Kind != reuse.Run || d.Key != "" {
		t.Fatal("new subscription without a profile", d, failure)
	}
	if err = f.keepEvidence(ctx, dir, o, fl, r); err != nil {
		t.Fatal(err)
	}
	if err = f.advance(ctx, f.state(t)); err != nil {
		t.Fatal(err)
	}
	s = f.state(t)
	for _, before := range []*v1.CommandAttempt{a, b} {
		got := s.attempt(before.Id)
		if got.Execution != before.Execution || got.Ended == 0 {
			t.Fatalf("lost or replaced %s: %v", before.Id, got)
		}
		obs := f.recorded(t, got.Observation)
		if obs.Attempt != before.Id || obs.ExitCode == nil || *obs.ExitCode != 0 {
			t.Errorf("%s lost its verified exit: %v", before.Id, obs)
		}
	}
}

func TestSharedProfileIsolation(t *testing.T) {
	f := claimedPair(t)
	f.recoverClaims(t)
	a := f.state(t).attempt("first")
	o, err := readRecord[order](f.spool(a), orderFile)
	if err != nil {
		t.Fatal(err)
	}
	o.Environment = "another profile with the same activation"
	if f.shared.Matches(a.Execution, inputsOf(o, o.Closure)) {
		t.Fatal("new claim matched another profile")
	}
}

func TestSharedRunSurvivesTheLossOfAnyWrite(t *testing.T) {
	f := claimedPair(t)
	ctx := t.Context()
	// Each failed save leaves the previous durable transition intact.
	for _, name := range []string{"ReplaceSchedulingRecord", "ReplaceDelivery"} {
		stop := errors.New("stop at " + name)
		f.writes.FailStatement(func(query string) bool { return query == name }, stop)
		if err := f.advance(ctx, f.state(t)); !errors.Is(err, stop) {
			t.Fatalf("fault at %s: %v", name, err)
		}
		f.closeSharing(ctx)
		f.Controller = f.restarted()
		f.openSharing(ctx)
	}
	// Lose the reply after the subscription commits but before the Design records the Join.
	s := f.state(t)
	dir := f.spool(s.attempt("second"))
	stop := errors.New("stop before saving the Join")
	f.writes.FailStatement(func(query string) bool {
		return query == "ReplaceDelivery" && exists(dir, claimFile)
	}, stop)
	if err := f.advance(ctx, s); !errors.Is(err, stop) {
		t.Fatalf("fault saving the Join: %v", err)
	}
	if p := f.state(t).attempt("second").Placement; p.GetOutcome() != "" || p.GetOriginal() != "" {
		t.Fatalf("placement already saved: %v", p)
	}
	if err := os.Remove(filepath.Join(dir, claimFile)); err != nil {
		t.Fatal(err)
	}
	f.closeSharing(ctx)
	f.Controller = f.restarted()
	f.openSharing(ctx)
	f.recoverClaims(t)
	reply, err := readRecord[reuse.Decision](dir, claimFile)
	if err != nil || !reply.Replayed || reply.Kind != reuse.Join || reply.Attempt != s.attempt("first").Execution {
		t.Fatalf("expected replayed Join for first run, got %+v, %v", reply, err)
	}
}

func TestStoreLearnsWhatItMissed(t *testing.T) {
	f := claimedPair(t)
	ctx := t.Context()
	f.recoverClaims(t)
	s := f.state(t)
	a, b := s.attempt("first"), s.attempt("second")
	request, err := readRecord[reuse.Request](f.spool(a), sharedFile)
	if err != nil {
		t.Fatal(err)
	}
	f.closeSharing(ctx)
	f.shared = nil
	now := f.now()
	result := reuse.Result{
		Attempt:  a.Execution,
		Launch:   1,
		Outcome:  reuse.Passed,
		Realized: request.Inputs,
		Evidence: reuse.Evidence{
			Observation: a.Id,
			Execution:   a.Execution,
			Host:        "local",
			Started:     now,
			Ended:       now,
			Text:        "retained",
		},
	}
	if err = f.endShared(ctx, result); err != nil || !exists(f.spool(a), landedFile) {
		t.Fatal(err)
	}
	f.Controller = f.restarted()
	f.openSharing(ctx)
	r, err := f.shared.Receipt(ctx, reuse.Reader{Consumer: consumerOf(s.id, b), Principal: request.Principal})
	if err != nil || r.Evidence.Text != "retained" || r.Kind != reuse.Join || exists(f.spool(a), landedFile) {
		t.Fatal(r, err)
	}
}

func TestInterruptedPreparationLeavesNoEdits(t *testing.T) {
	t.Parallel()
	c := New(nil, nil, t.TempDir(), "local", nil, nil)
	held := fleet.Snapshot{Queue: []fleet.Queued{{Request: fleet.Request{ID: "live"}}}}
	for _, id := range []string{"lost", "live", "unclaimed"} {
		dir := c.flightDir(id)
		if err := os.MkdirAll(filepath.Join(dir, ".reuse-unfinished"), dirMode); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(dir, transport.SnapshotPrefix+"scratch"), dirMode); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, packFile), []byte("edits"), privateMode); err != nil {
			t.Fatal(err)
		}
	}
	// A session can stop between writing its order and recording its interest.
	path := filepath.Join(c.flightDir("unclaimed"), orderFile)
	orphan := &order{Design: "@run-interrupted", Request: fleet.Request{ID: "unclaimed"}}
	if err := persist(path, orphan); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for _, at := range []time.Time{now, now.Add(ledgerHistory + time.Hour)} {
		c.now = func() time.Time { return at }
		if err := c.sweepOutputs(t.Context(), held, at.Add(-ledgerHistory)); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{packFile, transport.SnapshotPrefix + "scratch", ".reuse-unfinished"} {
		if exists(c.flightDir("lost"), name) || exists(c.flightDir("unclaimed"), name) ||
			!exists(c.flightDir("live"), name) {
			t.Error(name)
		}
	}
}
