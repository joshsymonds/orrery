package enginehost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/failtext"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/redact"
	"github.com/joshsymonds/orrery/internal/store"
)

// ErrEvidenceRefused reports a bad request to run an evidence item. Run wraps it with the reason.
var ErrEvidenceRefused = errors.New("evidence run is refused")

// ErrNoEvidenceArtifact reports that a run has no file of the name asked for: no log, a name it does not list, or an
// artifact it did not keep.
var ErrNoEvidenceArtifact = errors.New("no evidence artifact")

// errEvidenceClosed is what Run returns once Close has been called.
var errEvidenceClosed = errors.New("evidence runner is closed")

// evidenceSubscribeRetry is how long a judge's wait waits after a Subscribe that failed before it subscribes to the judge again.
const evidenceSubscribeRetry = 5 * time.Second

// evidencePauseRecheck is how long a judge waits before it reads its epic again while the epic is paused.
const evidencePauseRecheck = 5 * time.Second

// suppliedReadRetry is how long a supplied read that could not start or keep a file waits before it reads again, and
// suppliedReadRetryMax the longest wait. Each failure that differs from every one before it multiplies the wait by
// suppliedReadRetryGrowth, up to the longest.
const (
	suppliedReadRetry       = 5 * time.Second
	suppliedReadRetryMax    = 5 * time.Minute
	suppliedReadRetryGrowth = 2
)

// EvidenceStore is the store an evidence runner reads epics and records runs in. *store.Store satisfies it.
type EvidenceStore interface {
	Epic(ctx context.Context, id string) (store.ChangeRow, error)
	AddEvidenceRun(ctx context.Context, run store.EvidenceRun) error
	RecordEvidenceCapture(ctx context.Context, id string, capture store.EvidenceCapture) error
	SetEvidenceJudge(ctx context.Context, id, step string) error
	RecordEvidenceVerdict(ctx context.Context, id string, verdict store.EvidenceVerdict) error
	EvidenceRun(ctx context.Context, id string) (store.EvidenceRun, error)
	EvidenceRuns(ctx context.Context, epic string) ([]store.EvidenceRun, error)
	OpenEvidenceRuns(ctx context.Context) ([]store.EvidenceRun, error)
	Step(ctx context.Context, id string) (store.StepRow, error)
	EpicHost(ctx context.Context, epic string) (string, error)
}

// EvidenceSteps starts judge steps and subscribes to their ends and holds. *Steps satisfies it.
type EvidenceSteps interface {
	Start(ctx context.Context, start StepStart) (string, error)
	Subscribe(ctx context.Context, ids []string) (*StepSubscription, error)
}

// EvidenceBriefs is the set of brief operations that Attach, Leave, Settle and the judge read and write evidence runs
// with. *store.Store satisfies it.
type EvidenceBriefs interface {
	AttachCapture(ctx context.Context, capture string, runs []string, at time.Time) ([]store.EvidenceRun, error)
	SettleCaptureBriefs(ctx context.Context, capture string, at time.Time) ([]store.EvidenceRun, error)
	Capture(ctx context.Context, id string) (store.Capture, error)
	OpenBriefs(ctx context.Context, epic string) ([]store.EvidenceRun, error)
	RunningEvidenceGatherer(ctx context.Context, epic string) (store.EvidenceGatherer, bool, error)
	LeaveEvidenceBriefs(
		ctx context.Context, epic, step, reason string, runs []string, at time.Time,
	) ([]store.EvidenceRun, error)
	MarkEvidenceGathererProgress(ctx context.Context, step string) error
}

// EvidenceGatherers is woken for an epic whose briefs wait for a gatherer. *Gatherers satisfies it.
type EvidenceGatherers interface {
	Wake(ctx context.Context, epic string)
}

// EvidenceConfig configures an Evidence. Store records the runs and Steps runs the judges. StateDir holds the blobs. Hosts
// resolves the host each epic is stored on to the Host its runs' git and supplied file reads run on, and a nil Hosts is
// hostexec.LocalHosts. Controller is the name Hosts gives the controller's own host, which a run of an item marked after
// release runs on. NewTimer arms a timer that sends on its channel once, after a duration, and returns the timer's stop;
// a nil NewTimer wraps time.NewTimer. A nil Now is time.Now, and a nil Logger discards. After returns the channel a failed
// store write of a run waits on before it is tried again (see retryStore), and that a judge of a paused epic waits on before
// it reads the epic again, and nil is time.After. Briefs reads and attaches captures to the runs they answer, and Gatherers
// is woken for an epic whose briefs wait; both may be nil.
type EvidenceConfig struct {
	Store      EvidenceStore
	Steps      EvidenceSteps
	Hosts      hostexec.Hosts
	Controller string
	StateDir   string
	Now        func() time.Time
	Logger     *slog.Logger
	NewTimer   func(time.Duration) (<-chan time.Time, func() bool)
	After      func(time.Duration) <-chan time.Time
	Briefs     EvidenceBriefs
	Gatherers  EvidenceGatherers
}

// Evidence runs evidence items. A captured item is filed as a brief for the epic's gatherers, which capture it and attach the
// capture (see Captures and Attach). A supplied item is stored and read by a drive that Run starts in the background. Each
// run is judged and recorded once. cancels holds the cancel of each drive still under way, by run id, and Close cancels them
// all. A run has at most one drive (see driveOnce), so a judging run has one judge at a time however many paths take it up.
type Evidence struct {
	store      EvidenceStore
	steps      EvidenceSteps
	captures   evidenceCapture
	blobs      evidenceBlobs
	now        func() time.Time
	newTimer   func(time.Duration) (<-chan time.Time, func() bool)
	logger     *slog.Logger
	after      func(time.Duration) <-chan time.Time
	hosts      hostexec.Hosts
	controller string
	briefs     EvidenceBriefs
	gatherers  EvidenceGatherers

	mu      sync.Mutex
	closed  bool
	cancels map[string]context.CancelCauseFunc
	drives  sync.WaitGroup
	// calls counts the calls under way that can start or end work (see callsInFlight).
	calls callsInFlight
}

// NewEvidence returns an Evidence for cfg. Its blobs are kept under StateDir/evidence/blobs.
func NewEvidence(cfg EvidenceConfig) *Evidence {
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	newTimer := cfg.NewTimer
	if newTimer == nil {
		newTimer = func(d time.Duration) (<-chan time.Time, func() bool) {
			timer := time.NewTimer(d)
			return timer.C, timer.Stop
		}
	}
	after := cfg.After
	if after == nil {
		after = time.After
	}
	hosts := cfg.Hosts
	if hosts == nil {
		hosts = hostexec.LocalHosts()
	}
	blobs := evidenceBlobs{dir: filepath.Join(cfg.StateDir, "evidence", "blobs")}
	return &Evidence{
		store:      cfg.Store,
		steps:      cfg.Steps,
		captures:   evidenceCapture{blobs: blobs},
		blobs:      blobs,
		now:        now,
		newTimer:   newTimer,
		logger:     logger,
		after:      after,
		hosts:      hosts,
		controller: cfg.Controller,
		briefs:     cfg.Briefs,
		gatherers:  cfg.Gatherers,
		cancels:    map[string]context.CancelCauseFunc{},
	}
}

// Run runs the item named item of epic at revision, in phase red or green. item is a Requirement's R<n>, whose item must
// be set. Run refuses a bad request with an error matching ErrEvidenceRefused, and an epic that does not exist with the
// store's error. A captured item is filed as a brief: it is stored waiting with its item, revision and phase, its epic's
// gatherer is woken, and nothing starts. A supplied item is stored waiting, then driven in the background. Either way Run
// returns the stored run.
func (e *Evidence) Run(ctx context.Context, epic, item, revision, phase string) (store.EvidenceRun, error) {
	defer e.calls.enter()()
	row, err := e.store.Epic(ctx, epic)
	if err != nil {
		return store.EvidenceRun{}, fmt.Errorf("evidence run of epic %s: %w", epic, err)
	}
	spec, err := evidenceRunItemOf(row, item)
	if err != nil {
		return store.EvidenceRun{}, err
	}
	if phase != evidence.PhaseRed && phase != evidence.PhaseGreen {
		return store.EvidenceRun{}, fmt.Errorf("%w: phase %q is not red or green", ErrEvidenceRefused, phase)
	}
	host, err := hostOfRun(ctx, e.store, e.hosts, e.controller, epic, spec)
	if err != nil {
		return store.EvidenceRun{}, err
	}
	commit, err := stepGitResolve(ctx, host, row.Repository, revision)
	if err != nil {
		return store.EvidenceRun{}, fmt.Errorf(
			"%w: revision %q does not resolve: %w", ErrEvidenceRefused, revision, err,
		)
	}
	id, err := newSessionID()
	if err != nil {
		return store.EvidenceRun{}, err
	}
	run := store.EvidenceRun{
		ID: id, Epic: epic, Item: item, Revision: commit, Phase: phase, Source: evidenceRunSource(spec),
		Spec: spec, Created: e.now(),
	}
	return e.file(ctx, row.Repository, run)
}

// file files run, a new run of its epic, and returns it as stored. Every run is stored waiting. A captured run is filed as a
// brief: its epic's gatherer is woken, so nothing starts for it here. A supplied run is driven in the background (see
// start). A runner that is closed refuses either with errEvidenceClosed, and the run stays stored for a restart to take up.
func (e *Evidence) file(ctx context.Context, repo string, run store.EvidenceRun) (store.EvidenceRun, error) {
	captured := run.Source == evidence.SourceCaptured
	run.State = store.RunWaiting
	if err := e.store.AddEvidenceRun(ctx, run); err != nil {
		return store.EvidenceRun{}, fmt.Errorf("add evidence run %s: %w", run.ID, err)
	}
	stored, err := e.store.EvidenceRun(ctx, run.ID)
	if err != nil {
		return store.EvidenceRun{}, fmt.Errorf("read evidence run %s: %w", run.ID, err)
	}
	if captured {
		if wakeErr := e.wake(ctx, run.Epic); wakeErr != nil {
			return store.EvidenceRun{}, wakeErr
		}
		return stored, nil
	}
	if startErr := e.start(ctx, repo, stored); startErr != nil {
		return store.EvidenceRun{}, startErr
	}
	return stored, nil
}

// wake wakes the gatherer of epic for the brief just filed. It returns errEvidenceClosed once Close has been called, and a nil
// gatherers wakes nobody.
func (e *Evidence) wake(ctx context.Context, epic string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return errEvidenceClosed
	}
	if e.gatherers != nil {
		e.gatherers.Wake(ctx, epic)
	}
	return nil
}

// Runs returns the runs of epic in the order the store gives them.
func (e *Evidence) Runs(ctx context.Context, epic string) ([]store.EvidenceRun, error) {
	runs, err := e.store.EvidenceRuns(ctx, epic)
	if err != nil {
		return nil, fmt.Errorf("runs of epic %s: %w", epic, err)
	}
	return runs, nil
}

// Artifact returns the bytes of a file of run and the hash they are stored under. The name "" is the run's stdout log,
// and any other name is the kept artifact with that path. A log is returned redacted, under the hash of the redacted
// bytes, and an artifact as it was stored. A run that does not exist returns an error matching store.ErrNoEvidenceRun.
// A file the run does not have, or has but did not keep, returns an error matching ErrNoEvidenceArtifact.
func (e *Evidence) Artifact(ctx context.Context, run, name string) ([]byte, string, error) {
	stored, err := e.store.EvidenceRun(ctx, run)
	if err != nil {
		return nil, "", fmt.Errorf("artifact of evidence run %s: %w", run, err)
	}
	if name == "" {
		return e.readLog(stored, stored.LogHash)
	}
	blob, hash, err := evidenceRunFile(stored, name)
	if err != nil {
		return nil, "", err
	}
	data, err := e.blobs.read(blob)
	if err != nil {
		return nil, "", fmt.Errorf("artifact of evidence run %s: %w", run, err)
	}
	return data, hash, nil
}

// StderrLog returns the stderr log of run, read as Artifact reads a log, and the hash of the bytes returned. A run that
// does not exist returns an error matching store.ErrNoEvidenceRun, and a run with no stderr log one matching
// ErrNoEvidenceArtifact.
func (e *Evidence) StderrLog(ctx context.Context, run string) ([]byte, string, error) {
	stored, err := e.store.EvidenceRun(ctx, run)
	if err != nil {
		return nil, "", fmt.Errorf("stderr log of evidence run %s: %w", run, err)
	}
	return e.readLog(stored, stored.StderrHash)
}

// readLog returns the log of run stored under hash, redacted, and the sha256 of the bytes returned. Every read redacts,
// so a log stored before redaction is redacted when shown, and a log cut at its start has its first line dropped (see
// logText). A run with no log under hash returns an error matching ErrNoEvidenceArtifact.
func (e *Evidence) readLog(run store.EvidenceRun, hash string) ([]byte, string, error) {
	if hash == "" {
		return nil, "", fmt.Errorf("log of evidence run %s: %w", run.ID, ErrNoEvidenceArtifact)
	}
	raw, err := e.blobs.read(hash + ".log")
	if err != nil {
		return nil, "", fmt.Errorf("log of evidence run %s: %w", run.ID, err)
	}
	data := []byte(e.logText(raw))
	sum := sha256.Sum256(data)
	return data, hex.EncodeToString(sum[:]), nil
}

// logText returns raw, the bytes of a kept log, as a read shows them: redacted, with the first line dropped by
// redact.CutTail when the log was cut at its start (see logCut).
func (e *Evidence) logText(raw []byte) string {
	if e.logCut(raw) {
		return redact.CutTail(string(raw))
	}
	return redact.Text(string(raw))
}

// logCut reports whether raw, the bytes of a kept log, was cut at its start: a log at least as long as the capture tail
// filled its capture's tail.
func (e *Evidence) logCut(raw []byte) bool {
	return len(raw) >= e.captures.tail()
}

// Close cancels every drive and waits for each to return. A supplied run whose read has ended is recorded even so, but a
// canceled drive starts no judge, and a judge whose start it cuts short stores no step, so its run is left judging with no
// judge step for a restart's Resume to give the verdict. A read cut short is recorded as nothing, so its run stays waiting
// for a restart to read it again. Run returns an error from then on.
func (e *Evidence) Close() {
	defer e.calls.enter()()
	e.mu.Lock()
	e.closed = true
	for _, cancel := range e.cancels {
		cancel(nil)
	}
	e.mu.Unlock()
	e.drives.Wait()
}

// evidenceRunItemOf returns the evidence item the name names in row: a Requirement's item for R<n>. Any other name is
// refused, and so is a Requirement with no item, such as a Requirement stored before O3d2.
func evidenceRunItemOf(row store.ChangeRow, name string) (evidence.Item, error) {
	if !epicRequirementIDPattern.MatchString(name) {
		return evidence.Item{}, fmt.Errorf("%w: item %q is not an R<n>", ErrEvidenceRefused, name)
	}
	return evidenceRunRequirementItem(row, name)
}

// evidenceRunRequirementItem returns the item of the Requirement named name in row.
func evidenceRunRequirementItem(row store.ChangeRow, name string) (evidence.Item, error) {
	for _, requirement := range row.Requirements {
		if requirement.ID != name {
			continue
		}
		if reflect.ValueOf(requirement.Item).IsZero() {
			return evidence.Item{}, fmt.Errorf("%w: requirement %s has no evidence item", ErrEvidenceRefused, name)
		}
		return requirement.Item, nil
	}
	return evidence.Item{}, fmt.Errorf("%w: no requirement %s", ErrEvidenceRefused, name)
}

// evidenceRunSource returns the source a run of spec has: captured when the item names a capture, else supplied.
func evidenceRunSource(spec evidence.Item) string {
	if len(spec.Capture) > 0 {
		return evidence.SourceCaptured
	}
	return evidence.SourceSupplied
}

// evidenceRunFile returns the blob name and hash of the kept artifact of run named name. It returns an error matching
// ErrNoEvidenceArtifact when run lists no artifact of that name, or lists one it did not keep.
func evidenceRunFile(run store.EvidenceRun, name string) (string, string, error) {
	for _, artifact := range run.Artifacts {
		if artifact.Path != name {
			continue
		}
		if artifact.State != artifactKept {
			return "", "", fmt.Errorf(
				"artifact %s of evidence run %s is %s: %w", name, run.ID, artifact.State, ErrNoEvidenceArtifact,
			)
		}
		return artifact.Blob, artifact.Hash, nil
	}
	return "", "", fmt.Errorf("artifact %s of evidence run %s: %w", name, run.ID, ErrNoEvidenceArtifact)
}

// epicHoster reads the name of the host a stored epic lives on. The stores of the runners satisfy it.
type epicHoster interface {
	EpicHost(ctx context.Context, epic string) (string, error)
}

// hostOfEpic returns the Host the stored epic lives on: the host name st gives it, resolved by hosts. An epic st does not
// hold, and a name hosts does not resolve, are errors.
func hostOfEpic(ctx context.Context, st epicHoster, hosts hostexec.Hosts, epic string) (hostexec.Host, error) {
	name, err := st.EpicHost(ctx, epic)
	if err != nil {
		return nil, fmt.Errorf("host of epic %s: %w", epic, err)
	}
	host, err := hosts.Host(name)
	if err != nil {
		return nil, fmt.Errorf("host of epic %s: %w", epic, err)
	}
	return host, nil
}

// recordHost returns the Host field a record of an epic's evidence holds: the controller's own name when afterRelease is set,
// and "" for the host the epic is stored on otherwise. An after-release record with no controller named is an error: it
// cannot run on the controller, and it must not fall back to the epic's host.
func recordHost(afterRelease bool, controller string) (string, error) {
	if !afterRelease {
		return "", nil
	}
	if controller == "" {
		return "", errors.New("an after-release record needs the controller's host, and none is named")
	}
	return controller, nil
}

// recordName returns the name of the host a record of epic runs on: host when it is set, and the name the epic is stored
// with when it is empty.
func recordName(ctx context.Context, st epicHoster, epic, host string) (string, error) {
	if host != "" {
		return host, nil
	}
	name, err := st.EpicHost(ctx, epic)
	if err != nil {
		return "", fmt.Errorf("host of epic %s: %w", epic, err)
	}
	return name, nil
}

// hostOfRecord returns the name and the Host a record of epic runs on: recordName's name, resolved by hosts.
func hostOfRecord(
	ctx context.Context, st epicHoster, hosts hostexec.Hosts, epic, host string,
) (string, hostexec.Host, error) {
	name, err := recordName(ctx, st, epic, host)
	if err != nil {
		return "", nil, err
	}
	resolved, err := hosts.Host(name)
	if err != nil {
		return "", nil, fmt.Errorf("host of epic %s: %w", epic, err)
	}
	return name, resolved, nil
}

// hostOfRun returns the name and the Host a run of epic whose item is spec runs on: the controller's own when spec is marked
// after release, and the host the epic is stored on otherwise (see recordHost).
func hostOfRun(
	ctx context.Context, st epicHoster, hosts hostexec.Hosts, controller, epic string, spec evidence.Item,
) (hostexec.Host, error) {
	field, err := recordHost(spec.AfterRelease, controller)
	if err != nil {
		return nil, fmt.Errorf("host of epic %s: %w", epic, err)
	}
	_, host, err := hostOfRecord(ctx, st, hosts, epic, field)
	return host, err
}

// runHostName returns the name of the host a run of epic whose item is spec runs on, as hostOfRun gives it, without resolving
// it.
func runHostName(ctx context.Context, st epicHoster, controller, epic string, spec evidence.Item) (string, error) {
	field, err := recordHost(spec.AfterRelease, controller)
	if err != nil {
		return "", fmt.Errorf("host of epic %s: %w", epic, err)
	}
	return recordName(ctx, st, epic, field)
}

// start drives run at repo in the background, as driveOnce drives it. It returns an error when the runner is closed, and the
// run then stays as it was stored for a restart to resume.
func (e *Evidence) start(ctx context.Context, repo string, run store.EvidenceRun) error {
	_, err := e.driveOnce(ctx, run.ID, func(driveCtx context.Context) { e.drive(driveCtx, repo, run) })
	return err
}

// driveOnce runs work as the drive of the run with id, in the background, and reports whether it started it. It starts
// nothing and reports false while a drive of the run is under way already, so a run has one drive, and a judging run one
// judge, whichever path starts it: Run, Attach, Settle, Resume or the stall check's TakeUpJudging. work runs under a context
// that keeps ctx's values but not its cancel or its mark as the interpreter pass's (hostexec.OffPass), that Close cancels,
// and that finish cancels with nil once work returns. It returns errEvidenceClosed, starting nothing, once Close has been
// called.
func (e *Evidence) driveOnce(ctx context.Context, id string, work func(ctx context.Context)) (bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return false, errEvidenceClosed
	}
	if _, driven := e.cancels[id]; driven {
		return false, nil
	}
	driveCtx, cancel := context.WithCancelCause(hostexec.OffPass(ctx))
	e.cancels[id] = cancel
	e.drives.Go(func() {
		work(driveCtx)
		e.finish(id)
	})
	return true, nil
}

// finish cancels the drive of run id with nil and forgets it, once the drive has returned.
func (e *Evidence) finish(id string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if cancel, ok := e.cancels[id]; ok {
		cancel(nil)
		delete(e.cancels, id)
	}
}

// drive runs the supplied run to its verdict. Its reading of its files, read again while the machinery fails it (see
// capture), is recorded (see recordCapture), even when ctx has ended, and a run whose reading captured nothing ends
// there. A drive whose ctx has ended then stops before judging, and a Resume gives the judge. Otherwise its judge gives
// the verdict. A read cut short records nothing, so the next restart reads the files again, and so does one whose
// epic's host cannot be read.
func (e *Evidence) drive(ctx context.Context, repo string, run store.EvidenceRun) {
	host, err := hostOfRun(ctx, e.store, e.hosts, e.controller, run.Epic, run.Spec)
	if err != nil {
		e.logger.InfoContext(ctx, "evidence capture left for a restart", "run", run.ID, "err", err)
		return
	}
	capture, err := e.capture(ctx, host, repo, run)
	if err != nil {
		e.logger.InfoContext(ctx, "evidence capture left for a restart", "run", run.ID, "err", err)
		return
	}
	if !e.recordCapture(ctx, run.ID, capture) {
		return
	}
	if capture.NotCaptured != "" || ctx.Err() != nil {
		return
	}
	e.judgeRun(ctx, repo, evidenceRunCaptured(run, capture))
}

// recordCapture stores capture as the capture of the run with id, retrying a write the store refuses until it lands (see
// retryStore), since nothing drives a run the store keeps waiting. Only the end of ctx, which Close cancels, stops the
// retries: the run is then left waiting for a restart's Resume, and recordCapture reports false.
func (e *Evidence) recordCapture(ctx context.Context, id string, capture store.EvidenceCapture) bool {
	err := e.retry(ctx, "evidence capture", id,
		func(storeCtx context.Context) error { return e.store.RecordEvidenceCapture(storeCtx, id, capture) })
	if err != nil {
		e.logger.ErrorContext(ctx, "evidence capture unstored at close, left for a restart", "run", id, "err", err)
		return false
	}
	return true
}

// recordJudge stores step as the judge of the run with id, retrying a write the store refuses until it lands or ctx ends
// (see retryStore). It returns the error of the last try once ctx has ended.
func (e *Evidence) recordJudge(ctx context.Context, id, step string) error {
	err := e.retry(ctx, "evidence judge", id,
		func(storeCtx context.Context) error { return e.store.SetEvidenceJudge(storeCtx, id, step) })
	if err != nil {
		return fmt.Errorf("record judge of evidence run %s: %w", id, err)
	}
	return nil
}

// capture reads the supplied files of run at repo's revision on host. A read that ctx cut short has not ended, so it returns
// an error and a restart reads the files again rather than recording the cut.
//
// A read that could not start or could not keep a file failed in orrery's machinery, not in what the run shows, so it
// is read again for free after a wait on after, which starts at suppliedReadRetry and doubles up to
// suppliedReadRetryMax. A read that fails with the same reason as an earlier read, the one just before it or any before
// that, once each is read with its numbers, ids and scratch paths taken out (failtext.Normalize), made no progress: it
// is returned not captured, with that reason and the fact that a read again failed the same way, so the run ends and
// whoever reads it decides what follows.
func (e *Evidence) capture(
	ctx context.Context, host hostexec.Host, repo string, run store.EvidenceRun,
) (store.EvidenceCapture, error) {
	var seen []string
	wait := suppliedReadRetry
	for {
		capture := readSupplied(ctx, host, repo, run.Revision, run.Spec.Supplied, e.blobs)
		if capture.NotCaptured != "" && ctx.Err() != nil {
			return store.EvidenceCapture{}, fmt.Errorf("read evidence run %s: %w", run.ID, ctx.Err())
		}
		if capture.NotCaptured == "" {
			return capture, nil
		}
		failure := failtext.Normalize(capture.NotCaptured)
		if slices.Contains(seen, failure) {
			capture.NotCaptured += "; read again after a wait, it failed as an earlier read did, so orrery reads it " +
				"no more"
			return capture, nil
		}
		e.logger.WarnContext(ctx, "supplied evidence read failed; read again after a wait",
			"run", run.ID, "reason", capture.NotCaptured, "wait", wait)
		select {
		case <-ctx.Done():
			return store.EvidenceCapture{}, fmt.Errorf("read evidence run %s: %w", run.ID, ctx.Err())
		case <-e.after(wait):
		}
		seen, wait = append(seen, failure), min(suppliedReadRetryGrowth*wait, suppliedReadRetryMax)
	}
}

// evidenceRunCaptured returns run with the exit, timeout, logs and artifacts its capture left, which the judge reads.
func evidenceRunCaptured(run store.EvidenceRun, capture store.EvidenceCapture) store.EvidenceRun {
	run.Exit = capture.Exit
	run.TimedOut = capture.TimedOut
	run.LogHash = capture.LogHash
	run.LogBytes = capture.LogBytes
	run.StderrHash = capture.StderrHash
	run.StderrBytes = capture.StderrBytes
	run.Artifacts = capture.Artifacts
	return run
}

// judgeRun gives run its verdict. A run that has a verdict without a judge (see unjudgedVerdict) is recorded with it, and no
// judge starts. Otherwise its judges run from the first, as judgeOn runs them.
func (e *Evidence) judgeRun(ctx context.Context, repo string, run store.EvidenceRun) {
	if verdict, reason, ok := e.unjudgedVerdict(ctx, repo, run); ok {
		e.recordVerdict(ctx, run, verdict, reason)
		return
	}
	e.judgeOn(ctx, repo, run, run.Judges, nil)
}

// judgeOn starts run's judges after the judges it has had, one at a time, until it has a verdict to record, and records
// it once. A judge that answers gives the verdict, and one that gives no answer is followed by another on the same kept
// output unless judgeNext finds it made no progress. seen holds the ends of the judges before the first one judgeOn
// starts, as judgeNext compares them, and none for a first judge. A judge that does not start gives no verdict, with
// the reason it did not start, and none follows it: its start would be refused the same way, so the run's reader
// decides what follows.
func (e *Evidence) judgeOn(ctx context.Context, repo string, run store.EvidenceRun, judges int, seen []string) {
	for {
		started, row, refusal, err := e.judgeOnce(ctx, repo, run, judges+1)
		if err != nil {
			e.logger.WarnContext(ctx, "evidence judge stopped", "run", run.ID, "err", err)
			return
		}
		if !started {
			e.recordVerdict(ctx, run, "", "the judge did not start: "+refusal)
			return
		}
		judges++
		next := judgeNext(row, seen)
		if !next.again {
			e.recordVerdict(ctx, run, next.verdict, next.reason)
			return
		}
		seen = next.seen
	}
}

// judgeStep is what follows a judge of a run that ended: the verdict to record and its reason, or again, with seen the
// ends the next judge's own is compared with.
type judgeStep struct {
	verdict, reason string
	again           bool
	seen            []string
}

// judgeNext decides what follows row, the end of a judge of run, given seen, the ends of the judges before it as the
// comparison keeps them. A judge that answers, holds, fails or undetermined (see judgeVerdict), gives the verdict. A
// judge with no answer, which crashed, ran out its limit or was stopped, is followed by another on the same kept
// output: one that was stopped, by its owner or by a pause of its epic, and one that a restart ended, without comparing
// its end or keeping it, since neither was the judge's doing (judgeEndCompared). Any other is compared by its end with
// every end in seen: an end an earlier judge ended with too, the one just before it or any before that, made no
// progress on the same input, so no judge follows and the run records no verdict, with the reason that says so. The
// rule reads only the stored end, so a judge read again after a restart is decided as it was while it ran.
func judgeNext(row store.StepRow, seen []string) judgeStep {
	verdict, reason := judgeVerdict(row)
	if verdict != "" {
		return judgeStep{verdict: verdict, reason: reason}
	}
	if !judgeEndCompared(row.End) {
		return judgeStep{again: true, seen: seen}
	}
	if slices.Contains(seen, row.End) {
		return judgeStep{reason: fmt.Sprintf(
			"%s; an earlier judge ended %s too, on the same kept output, so orrery judged it no further",
			reason, row.End,
		)}
	}
	return judgeStep{again: true, seen: append(slices.Clone(seen), row.End)}
}

// judgeEndCompared reports whether a judge that ended with end is compared with the judges before it: every end but a
// stop, which its owner or a pause of its epic made, and a restart's, neither of which was the judge's doing.
func judgeEndCompared(end string) bool {
	return end != stepStoppedEnd && end != stepRestartedEnd
}

// epicPaused reports whether epic is paused in the store.
func (e *Evidence) epicPaused(ctx context.Context, epic string) (bool, error) {
	row, err := e.store.Epic(ctx, epic)
	if err != nil {
		return false, fmt.Errorf("epic %s: %w", epic, err)
	}
	return row.Paused, nil
}

// awaitResume returns once epic is not paused. While it is, it reads the epic again each evidencePauseRecheck, so a judge that
// waits here starts once the epic is resumed. It returns an error when the epic cannot be read, or when ctx ends first.
func (e *Evidence) awaitResume(ctx context.Context, epic string) error {
	for {
		paused, err := e.epicPaused(ctx, epic)
		if err != nil || !paused {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for epic %s to resume: %w", epic, ctx.Err())
		case <-e.after(evidencePauseRecheck):
		}
	}
}

// judgeOnce starts judge number judge on run's kept output and waits for it to end. A judge does not start while run's
// epic is paused, so it waits for the epic to be resumed first (see awaitResume). It returns whether the judge started
// and was recorded as run's judge, and the row it ended with, or the reason it did not start. An error is returned only
// when the step cannot be recorded or waited for.
func (e *Evidence) judgeOnce(
	ctx context.Context, repo string, run store.EvidenceRun, judge int,
) (bool, store.StepRow, string, error) {
	if err := ctx.Err(); err != nil {
		return false, store.StepRow{}, "", fmt.Errorf("judge evidence run %s: %w", run.ID, err)
	}
	if err := e.awaitResume(ctx, run.Epic); err != nil {
		return false, store.StepRow{}, "", fmt.Errorf("judge evidence run %s: %w", run.ID, err)
	}
	step, refusal := e.startJudge(ctx, repo, run, judge)
	if refusal != "" {
		return false, store.StepRow{}, refusal, nil
	}
	if err := ctx.Err(); err != nil {
		return false, store.StepRow{}, "", fmt.Errorf("judge evidence run %s: %w", run.ID, err)
	}
	if err := e.recordJudge(ctx, run.ID, step); err != nil {
		return false, store.StepRow{}, "", err
	}
	row, err := e.awaitJudge(ctx, step)
	if err != nil {
		return true, store.StepRow{}, "", err
	}
	return true, row, "", nil
}

// startJudge starts judge number judge of run at repo under the id evidenceJudgeID derives for it. It returns the step's id,
// or the reason the step did not start: its prompt could not be built, its capture or task could not be read, or Start
// refused it. A run of a task (T<seq>) reads the task from its epic, and its prompt opens with the lines judgeSpecLines gives
// for the task, then a blank line. A run with a log or a kept XML artifact has the test facts judgeFactsLines reads from them
// after judgePrompt's lines, after a blank line. A run with a capture reads the capture, and its prompt has the lines
// judgeCaptureLines gives after those, after a blank line. A green run that is not a task's reads its epic's runs, and its
// prompt ends with the lines judgeCarryLines gives, after a blank line. A red run that is not a task's, with no capture,
// reads no row, and its prompt is judgePrompt's with its facts. The start carries each blob the prompt names, so a judge on
// another host reads them at the same paths there. Start returns the id of a step whose StartStep failed after
// its row was written, with that row ended failed, so such a judge returns its id and its end gives the reason; the start's
// error is that end's reason.
func (e *Evidence) startJudge(ctx context.Context, repo string, run store.EvidenceRun, judge int) (string, string) {
	blobs, named := e.blobs.naming()
	prompt, err := judgePrompt(run, blobs)
	if err != nil {
		return "", err.Error()
	}
	if facts := e.judgeFactsLines(run); len(facts) > 0 {
		prompt += "\n\n" + strings.Join(facts, "\n")
	}
	captureLines, err := e.judgeCapture(ctx, run)
	if err != nil {
		return "", err.Error()
	}
	if len(captureLines) > 0 {
		prompt += "\n\n" + strings.Join(captureLines, "\n")
	}
	lines, err := e.judgeTaskLines(ctx, run)
	if err != nil {
		return "", err.Error()
	}
	if len(lines) > 0 {
		prompt = strings.Join(lines, "\n") + "\n\n" + prompt
	}
	carry, err := e.judgeCarry(ctx, run, blobs)
	if err != nil {
		return "", err.Error()
	}
	if len(carry) > 0 {
		prompt += "\n\n" + strings.Join(carry, "\n")
	}
	start := judgeStart(run, repo, prompt)
	start.ID = evidenceJudgeID(run.ID, judge)
	start.Carry = *named
	for {
		step, startErr := e.steps.Start(ctx, start)
		if startErr == nil || step != "" {
			return step, ""
		}
		if !errors.Is(startErr, store.ErrChangePaused) {
			return "", startErr.Error()
		}
		// The pause won after awaitResume. Keep the same capture and
		// judge number. Nothing was launched or counted.
		if err = e.awaitResume(ctx, run.Epic); err != nil {
			return "", err.Error()
		}
	}
}

// judgeCapture returns the lines judgeCaptureLines gives for run when run has a capture, which it reads from the briefs
// store, and nil for a run with none, which reads nothing. The other briefs the capture answers are read from the evidence
// store, and judgeCaptureLines gives the lines of a capture that answers them. It returns an error when there is no briefs
// store to read the capture from, or the capture or one of its briefs cannot be read.
func (e *Evidence) judgeCapture(ctx context.Context, run store.EvidenceRun) ([]string, error) {
	if run.Capture == "" {
		return nil, nil
	}
	if e.briefs == nil {
		return nil, fmt.Errorf("capture %s of evidence run %s: no briefs store", run.Capture, run.ID)
	}
	capture, err := e.briefs.Capture(ctx, run.Capture)
	if err != nil {
		return nil, fmt.Errorf("capture of evidence run %s: %w", run.ID, err)
	}
	var others []store.EvidenceRun
	for _, id := range capture.Briefs {
		if id == run.ID {
			continue
		}
		other, otherErr := e.store.EvidenceRun(ctx, id)
		if otherErr != nil {
			return nil, fmt.Errorf("brief %s of capture %s: %w", id, capture.ID, otherErr)
		}
		others = append(others, other)
	}
	return judgeCaptureLines(run, capture, others...)
}

// judgeTaskLines returns the lines judgeSpecLines gives for run when run is a task's run, which its Item names as T<seq>, and
// nil for any other run, which reads nothing. It returns an error when the epic cannot be read, or the epic has no task run names.
func (e *Evidence) judgeTaskLines(ctx context.Context, run store.EvidenceRun) ([]string, error) {
	if !strings.HasPrefix(run.Item, "T") {
		return nil, nil
	}
	row, err := e.store.Epic(ctx, run.Epic)
	if err != nil {
		return nil, fmt.Errorf("epic %s of evidence run %s: %w", run.Epic, run.ID, err)
	}
	for _, task := range row.Tasks {
		if fmt.Sprintf("T%d", task.Seq) == run.Item {
			return judgeSpecLines(run, task), nil
		}
	}
	return nil, fmt.Errorf("task %s of evidence run %s: epic %s has no such task", run.Item, run.ID, run.Epic)
}

// judgeWait is the state of one await of a judge step: its subscription, and the one retry timer armed while a Subscribe has
// failed.
type judgeWait struct {
	id     string
	sub    *StepSubscription
	retry  <-chan time.Time
	disarm func() bool
}

// awaitJudge waits until the judge step with id ends, and returns its row. It subscribes to the step's ends and holds, and never
// polls. A row that only holds the step is ignored, since the judge reads only its verdict. A Subscribe that fails with an error
// matching store.ErrNoStep is returned, as nothing will end the step. Any other failed Subscribe is logged and arms one retry timer
// of evidenceSubscribeRetry, and when it fires the step is subscribed to again. It returns an error when ctx ends first. The
// subscription is closed, and an armed timer stopped, when it returns.
func (e *Evidence) awaitJudge(ctx context.Context, id string) (store.StepRow, error) {
	wait := &judgeWait{id: id}
	defer wait.close()
	if err := e.subscribeJudge(ctx, wait); err != nil {
		return store.StepRow{}, err
	}
	for {
		select {
		case <-ctx.Done():
			return store.StepRow{}, fmt.Errorf("wait for judge step %s: %w", id, ctx.Err())
		case <-wait.ready():
			if row, ok := judgeEndRow(wait.sub.Take()); ok {
				return row, nil
			}
		case <-wait.retry:
			wait.retry, wait.disarm = nil, nil
			if err := e.subscribeJudge(ctx, wait); err != nil {
				return store.StepRow{}, err
			}
		}
	}
}

// subscribeJudge subscribes wait to its judge step. A Subscribe that fails with an error matching store.ErrNoStep is returned
// wrapped, as nothing will end the step. Any other failure is logged, and arms the retry timer of wait.
func (e *Evidence) subscribeJudge(ctx context.Context, wait *judgeWait) error {
	sub, err := e.steps.Subscribe(ctx, []string{wait.id})
	if errors.Is(err, store.ErrNoStep) {
		return fmt.Errorf("wait for judge step %s: %w", wait.id, err)
	}
	if err != nil {
		e.logger.ErrorContext(ctx, "subscribe to judge step", "step", wait.id, "err", err)
		wait.retry, wait.disarm = e.newTimer(evidenceSubscribeRetry)
		return nil
	}
	wait.sub = sub
	return nil
}

// ready returns the channel that signals the pending rows of wait. It is nil while wait has no subscription, which blocks a
// select on it.
func (wait *judgeWait) ready() <-chan struct{} {
	if wait.sub == nil {
		return nil
	}
	return wait.sub.Ready()
}

// close stops the armed retry timer of wait, if one is armed, and closes its subscription, if it has one.
func (wait *judgeWait) close() {
	if wait.disarm != nil {
		wait.disarm()
	}
	if wait.sub != nil {
		wait.sub.Close()
	}
}

// judgeEndRow returns the first row in rows that ends its step, and whether there is one. A row that only holds its step is not.
func judgeEndRow(rows []store.StepRow) (store.StepRow, bool) {
	for _, row := range rows {
		if row.End != "" {
			return row, true
		}
	}
	return store.StepRow{}, false
}

// recordVerdict records verdict and reason for run, and whether run passes its phase, unless ctx has ended, which it logs
// with the reason it did not record. A write the store refuses is retried until it lands or ctx ends (see retryStore), and a
// run left judging then gets its verdict from a restart's Resume, which waits on its ended judge.
func (e *Evidence) recordVerdict(ctx context.Context, run store.EvidenceRun, verdict, reason string) {
	if ctx.Err() != nil {
		e.logger.InfoContext(
			ctx, "evidence verdict not recorded: the drive was stopped, so the run stays judging for the next start",
			"run", run.ID, "reason", reason,
		)
		return
	}
	verdictRecord := store.EvidenceVerdict{
		Verdict: verdict,
		Reason:  reason,
		Passed:  evidence.Passed(run.Phase, run.NotCaptured, verdict),
		At:      e.now(),
	}
	err := e.retry(ctx, "evidence verdict", run.ID,
		func(storeCtx context.Context) error {
			return e.store.RecordEvidenceVerdict(storeCtx, run.ID, verdictRecord)
		})
	if err != nil {
		e.logger.ErrorContext(ctx, "evidence verdict unstored at close, left for a restart", "run", run.ID, "err", err)
	}
}
