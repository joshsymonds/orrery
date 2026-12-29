package delivery

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/capture"
	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
	"github.com/joshsymonds/orrery/internal/delivery/scheduling/reuse"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

type interruptedRead struct{ hostexec.Host }

func (interruptedRead) ReadRooted(context.Context, string, string) ([]byte, error) {
	return nil, context.DeadlineExceeded
}

func TestScheduledDeliveryTransfer(t *testing.T) {
	dir, root := t.TempDir(), t.TempDir()
	data := []byte("report")
	a := &wire.CommandArtifact{Path: "report", Digest: digestBytes(data), Size: int64(len(data))}
	r := &receipt{Artifacts: []*wire.CommandArtifact{a}}
	o := &order{Outputs: []string{a.Path}}
	if err := os.WriteFile(filepath.Join(root, a.Digest), data, privateMode); err != nil {
		t.Fatal(err)
	}
	copyFrom := func(h hostexec.Host) error {
		return copyArtifacts(t.Context(), t.TempDir(), dir, root, o, commandTarget{Host: h}, r)
	}
	if err := copyFrom(interruptedRead{}); !errors.Is(err, context.DeadlineExceeded) || r.Result.ExitCode != 0 {
		t.Errorf("lost response: %v %+v", err, r)
	}
	if err := copyFrom(hostexec.NewLocal()); err != nil || !exists(filepath.Join(dir, outputsDir), a.Path) {
		t.Fatal(err)
	}
	a.Size++
	err := copyFrom(hostexec.NewLocal())
	if err != nil || r.Result.ExitCode != capture.NoExit || exists(dir, outputsDir) {
		t.Errorf("corrupt replay: %v %+v", err, r)
	}
}

func TestScheduledDeliveryIsolation(t *testing.T) {
	a := fleet.Request{Capabilities: []string{"tool", "kvm"}}
	b := fleet.Request{Capabilities: []string{"kvm", "tool"}}
	if isolationOf(a) != isolationOf(b) || a.Capabilities[0] != "tool" {
		t.Fatal("capability order changed the key or request")
	}
}

// Stop between publishing success and writing the physical receipt.
func publishPassed(t *testing.T, f *captureFixture, a *v1.CommandAttempt) *reuse.Request {
	t.Helper()
	dir := f.spool(a)
	asked, err := readRecord[reuse.Request](dir, sharedFile)
	if err != nil {
		t.Fatal(err)
	}
	ctx, now := t.Context(), f.now()
	if err = f.endShared(
		ctx,
		reuse.Result{
			Attempt:  a.Execution,
			Launch:   1,
			Outcome:  reuse.Passed,
			Realized: asked.Inputs,
			Evidence: reuse.Evidence{
				Observation: a.Id,
				Execution:   a.Execution,
				Host:        "local",
				Started:     now,
				Ended:       now,
			},
		},
	); err != nil {
		t.Fatal(err)
	}
	return asked
}

func TestScheduledDeliveryHit(t *testing.T) {
	f := claimedPair(t)
	f.recoverClaims(t)
	s := f.state(t)
	a, b := s.attempt("first"), s.attempt("second")
	dir := f.spool(a)
	b.Placement.Outcome = reusedRun
	o, fl, physical := physicalResult(t, f, a)
	fl.Reservation.LaunchedAt = f.now().Add(-time.Hour)
	if err := persist(filepath.Join(dir, flightFile), fl); err != nil {
		t.Fatal(err)
	}
	f.showFlight(b)
	if b.Started != 0 || b.Deadline != 0 {
		t.Errorf("hit inherited start %d deadline %d", b.Started, b.Deadline)
	}
	b.Ended = f.now().UnixMilli()
	over, failure := f.requestFinished(t.Context(), f.spool(b), map[string]*state{s.id: s})
	if failure != nil || !over {
		t.Errorf("ended subscriber retained: %v", failure)
	}
	asked := publishPassed(t, f, a)
	if err := f.writeReceipt(dir, physical); err != nil {
		t.Fatal(err)
	}
	asked.Consumer, asked.Attempt = s.id+"/third/third", "third"
	d, err := f.shared.Claim(t.Context(), *asked)
	if err != nil || d.Kind != reuse.Hit {
		t.Fatal(d, err)
	}
	reader := reuse.Reader{Consumer: asked.Consumer, Principal: asked.Principal}
	got, err := f.shared.Receipt(t.Context(), reader)
	if err != nil || f.confirmSuccess(got, o) != nil {
		t.Fatal("valid hit refused", got, err)
	}
	if err = os.Remove(filepath.Join(dir, flightFile)); err != nil {
		t.Fatal(err)
	}
	if f.stillGranted(t.Context(), o, a.Execution) || !errors.Is(f.confirmSuccess(got, o), reuse.ErrDenied) {
		t.Error("missing flight treated as queued")
	}
}

func TestScheduledReuseControls(t *testing.T) {
	f := claimedPair(t)
	f.recoverClaims(t)
	ctx, s := t.Context(), f.state(t)
	a := s.attempt("first")
	o, _, r := physicalResult(t, f, a)
	if !f.shared.Matches(a.Execution, inputsOf(o, o.Closure)) {
		t.Fatal("pending claim did not match its original profile")
	}
	other := *o
	other.Environment = "another profile with the same activation"
	if f.shared.Matches(a.Execution, inputsOf(&other, other.Closure)) {
		t.Fatal("pending claim matched another profile")
	}

	asked := publishPassed(t, f, a)
	if err := f.writeReceipt(f.spool(a), r); err != nil {
		t.Fatal(err)
	}

	// A legacy join-only declaration cannot restrict an opted-in hit.
	policy := s.Environment.Recipe.Scheduling
	policy.Reusable = []*v1.ReusableCommand{{Argv: o.Argv}}
	path := profilePath(f.root, sourceKey(s.Environment))
	if err := persist(path, s.Environment); err != nil {
		t.Fatal(err)
	}
	asked.Consumer, asked.Attempt = s.id+"/third/third", "third"
	if d, err := f.shared.Claim(ctx, *asked); err != nil || d.Kind != reuse.Hit {
		t.Fatal(d, err)
	}
	reader := reuse.Reader{Consumer: asked.Consumer, Principal: asked.Principal}
	if err := f.changeRoster(ctx, func(r *roster) error {
		r.Reuse = false
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	asked.Consumer, asked.Attempt = s.id+"/fourth/fourth", "fourth"
	if d, err := f.shared.Claim(ctx, *asked); err != nil || d.Kind != reuse.Run || d.Key != "" {
		t.Fatalf("sharing disabled: %+v %v", d, err)
	}
	if _, err := f.shared.Receipt(ctx, reader); err != nil {
		t.Fatal("disabling new sharing lost an existing subscription", err)
	}
	h := schedulerBuilder()
	h.ID = "local"
	if err := f.ledger.SetHost(ctx, h); err != nil {
		t.Fatal(err)
	}
	snap := schedulerSnapshot(t, f.Controller)
	if err := f.ledger.ApplyPolicy(
		ctx,
		fleet.PolicyChange{
			Host:     h.ID,
			Project:  o.Request.Project,
			Revision: snap.Hosts[0].Owner.Revision,
			Action:   "exclude",
			Message:  "exclude",
		},
	); err != nil {
		t.Fatal(err)
	}
	if _, err := f.shared.Receipt(ctx, reader); !errors.Is(err, reuse.ErrDenied) {
		t.Fatal("revoked host still served a result", err)
	}
}

func TestScheduledDeliveryReplay(t *testing.T) {
	f := claimedPair(t)
	f.recoverClaims(t)
	s := f.state(t)
	a, b := s.attempt("first"), s.attempt("second")
	dir := f.spool(a)
	o, fl, r := physicalResult(t, f, a)
	consumer, err := readRecord[order](f.spool(b), orderFile)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	asked := publishPassed(t, f, a)
	if _, err = f.resultFor(ctx, s, b, consumer); !errors.Is(err, reuse.ErrPending) {
		t.Errorf("unconfirmed success: %v", err)
	}
	o.Outputs = []string{"report"}
	if err = os.Mkdir(filepath.Join(dir, outputsDir), dirMode); err != nil {
		t.Fatal(err)
	}
	r.Artifacts = []*wire.CommandArtifact{{Path: "report"}}
	if err = f.keepEvidence(ctx, dir, o, fl, r); err != nil {
		t.Fatal(err)
	}
	if r.Result.ExitCode != capture.NoExit || exists(dir, outputsDir) {
		t.Errorf("revoked outputs survived: %+v", r)
	}
	if _, failure := f.resultFor(ctx, s, b, consumer); !errors.Is(failure, reuse.ErrDamaged) {
		t.Errorf("shared success survived uncertain replay: %v", failure)
	}
	asked.Attempt, asked.Consumer = "third", s.id+"/third/third"
	if d, failure := f.shared.Claim(ctx, *asked); failure != nil || d.Kind != reuse.Run {
		t.Errorf("new claim after uncertain replay: %+v %v", d, failure)
	}

	// With only the exit restored, the same evidence must satisfy the join.
	r.Result.ExitCode = 0
	if err = persist(filepath.Join(dir, receiptFile), r); err != nil {
		t.Fatal(err)
	}
	if _, err = f.resultFor(ctx, s, b, consumer); err != nil {
		t.Fatalf("matching success refused: %v", err)
	}
}

func TestScheduledDeliveryManifest(t *testing.T) {
	f := claimedPair(t)
	f.recoverClaims(t)
	s := f.state(t)
	a, b := s.attempt("first"), s.attempt("second")
	dir := f.spool(a)
	o, err := readRecord[order](dir, orderFile)
	if err != nil {
		t.Fatal(err)
	}
	fl := &flight{}
	fl.Target.Host = "local"
	if err = persist(filepath.Join(dir, flightFile), fl); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if err = f.keepEvidence(ctx, dir, o, fl, &receipt{Acknowledged: f.now().UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	got, err := f.shared.Receipt(
		ctx,
		reuse.Reader{Consumer: consumerOf(s.id, b), Principal: principalOf(o.Request.Project, s.id)},
	)
	if err != nil || got.Outcome != reuse.Uncertain {
		t.Fatalf("missing realization: %v %v", got.Outcome, err)
	}
}

func TestScheduledDeliveryOutputOrder(t *testing.T) {
	f := claimedPair(t)
	f.recoverClaims(t)
	s := f.state(t)
	a := s.attempt("first")
	dir := f.spool(a)
	o, err := readRecord[order](dir, orderFile)
	if err != nil {
		t.Fatal(err)
	}
	o.Outputs = []string{"bin/tool", "report"}
	if err = persist(filepath.Join(dir, orderFile), o); err != nil {
		t.Fatal(err)
	}
	recipe := s.Environment.Recipe
	recipe.Scheduling.Outputs = []*v1.CommandOutputs{{Argv: o.Argv, Paths: []string{"report", "bin/tool"}}}
	ctx := t.Context()
	if err = persist(profilePath(f.root, sourceKey(s.Environment)), s.Environment); err != nil {
		t.Fatal(err)
	}
	access := reuse.Access{
		Consumer:  consumerOf(s.id, a),
		Principal: principalOf(o.Request.Project, s.id),
		Boundary:  o.Request.Project,
		Attempt:   a.Execution,
	}
	policy := sharing{f.Controller}
	if err = policy.Authorize(ctx, access); err != nil {
		t.Error(err)
	}
	if err = os.Mkdir(filepath.Join(dir, outputsDir), dirMode); err != nil {
		t.Fatal(err)
	}
	if err = f.writeReceipt(dir, &receipt{Execution: a.Execution}); err != nil {
		t.Fatal(err)
	}
	if got, failure := f.resultFor(ctx, s, a, o); failure != nil || got.Result.ExitCode != 0 {
		t.Fatal(got, failure)
	}
	o.Outputs[0] = "changed"
	if err = persist(filepath.Join(dir, orderFile), o); err != nil {
		t.Fatal(err)
	}
	if err = policy.Authorize(ctx, access); !errors.Is(err, reuse.ErrDenied) {
		t.Error("changed declaration accepted", err)
	}
	// With the store away, the saved upload would refer to the removed files.
	kept := landed{Artifacts: []reuse.Artifact{{Path: "report"}}}
	if err = persist(filepath.Join(dir, landedFile), kept); err != nil {
		t.Fatal(err)
	}
	got, err := f.resultFor(ctx, s, a, o)
	if exists(dir, landedFile) {
		t.Error("offline upload still references revoked files")
	}
	if err != nil || got.Result.ExitCode != capture.NoExit || exists(dir, outputsDir) {
		t.Fatal("original delivered revoked files", got, err)
	}
	if got, err = f.resultFor(ctx, s, a, o); err != nil || got.Result.ExitCode != capture.NoExit {
		t.Fatal("replay after cleanup lost the refusal", got, err)
	}
}

func TestSharedCompletionTargetsConsumers(t *testing.T) {
	f := claimedPair(t)
	f.recoverClaims(t)
	s := f.state(t)
	a := s.attempt("first")
	o, fl, r := physicalResult(t, f, a)
	fl.Launch = "started"
	if err := persist(filepath.Join(f.spool(a), flightFile), fl); err != nil {
		t.Fatal(err)
	}
	asked, err := readRecord[reuse.Request](f.spool(a), sharedFile)
	if err != nil {
		t.Fatal(err)
	}
	asked.Consumer, asked.Attempt = "second-design/other/other", "other"
	if d, err := f.shared.Claim(t.Context(), *asked); err != nil || d.Kind != reuse.Join {
		t.Fatal(d, err)
	}
	publishPassed(t, f, a)
	dir := f.spool(a)
	if err := persist(filepath.Join(dir, receiptFile), r); err != nil {
		t.Fatal(err)
	}
	f.dirty = nil
	fl.Bearer = o.consumer()
	if err := f.track(dir, fl, fl.Reservation); err != nil {
		t.Fatal(err)
	}
	if !f.dirty[s.id] || !f.dirty["second-design"] || len(f.dirty) != 2 {
		t.Fatalf("woke %v", f.dirty)
	}
}

func TestPrivateRetryPreservesSharedRound(t *testing.T) {
	f := claimedPair(t)
	f.recoverClaims(t)
	s := f.state(t)
	a, b := s.attempt("first"), s.attempt("second")
	o, err := readRecord[order](f.spool(b), orderFile)
	if err != nil {
		t.Fatal(err)
	}
	_, fl, _ := physicalResult(t, f, a)
	fl.Bearer, fl.Launch, fl.Closed = o.consumer(), "shared", true
	fl.Reservation.LaunchedAt = f.now()
	if err = persist(filepath.Join(f.spool(a), flightFile), fl); err != nil {
		t.Fatal(err)
	}
	if err = f.runPrivately(t.Context(), s, b, o); err != nil {
		t.Fatal(err)
	}
	next, err := readRecord[order](f.spool(b), orderFile)
	if err != nil {
		t.Fatal(err)
	}
	if next.Prior != 1 || next.Round != 1 {
		t.Fatalf("shared launches %d, rounds %d", next.Prior, next.Round)
	}
	next.Repeatable = true
	if !next.replaceable(&receipt{Replace: replaceLost}) {
		t.Fatal("third attempt refused")
	}
	next.Round++
	if next.replaceable(&receipt{Replace: replaceLost}) {
		t.Fatal("fourth attempt allowed")
	}
}
