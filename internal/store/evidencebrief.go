package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// The states a captured brief waits and gathers in before a capture is attached to it. A waiting brief has no gatherer and
// no capture yet; a gathering brief is held by the gatherer step that took it, and goes back to waiting when that gatherer
// ends without attaching a capture. A supplied run is waiting too, but no gatherer takes it: its capture is recorded by
// the engine (see RecordEvidenceCapture).
const (
	RunWaiting   = "waiting"
	RunGathering = "gathering"
)

// ErrNoCapture reports that no capture has the id asked for.
var ErrNoCapture = errors.New("no capture")

// ErrGathererRunning reports that the epic already has a running gatherer, so another cannot start until it ends.
var ErrGathererRunning = errors.New("epic has a running gatherer")

// ErrGathererNotRunning reports that the step asked to end is not the running gatherer of its epic.
var ErrGathererNotRunning = errors.New("gatherer is not running")

// GathererLeft is how a gatherer ended, as EndEvidenceGatherer settles the briefs it still holds with it. Given names
// the briefs the gatherer was given, in its prompt or as an event. Restarted is whether its step ended
// engine_restarted, which was not the gatherer's doing. Ending is how its step ended, as a reason names it: its end,
// then its reason after ": " when it has one. Note is the note of the last return its step kept, whatever its end, and
// "" when it kept none or that return gave no note.
type GathererLeft struct {
	Given     []string
	Restarted bool
	Ending    string
	Note      string
}

// Capture is one command orreryd ran for evidence: the command, the repository files it keeps, the evidence runs it
// answers, and what it left. Argv and Files keep their order. Briefs holds the ids of the runs, which the store returns
// in id order. Limit is the
// time limit in seconds. State is running until the capture ends, and Grant and Holder name the pool grant and holder it
// runs under. Started is when that grant was recorded, and is zero until then. Artifacts are the files it kept, in
// order, and Delivered is set once the step that asked for it has been told it ended. Cost is what the capture's run
// measured, set by RecordCaptureEnd, and nil when it was not measured or the capture still runs. Host is the host the
// capture runs on, and "" for the host of its epic.
// Times are stored at whole seconds, and Ended is zero while the capture runs.
type Capture struct {
	ID          string
	Epic        string
	Repository  string
	Step        string
	Role        string
	Runner      string
	Host        string
	Commit      string
	Argv        []string
	Files       []string
	Briefs      []string
	Limit       int64
	State       string
	Grant       string
	Holder      string
	Exit        int
	TimedOut    bool
	NotCaptured string
	LogHash     string
	LogBytes    int64
	StderrHash  string
	StderrBytes int64
	Artifacts   []EvidenceArtifact
	Delivered   bool
	Created     time.Time
	Started     time.Time
	Ended       time.Time
	Cost        *GateCost
}

// EvidenceGatherer is one gatherer step of an epic, numbered by Seq in the order the epic started them. Ended is zero
// while the gatherer runs, and an epic has at most one running gatherer. Progress is set once the gatherer has reported
// progress, and EndReason is how it ended: its end and reason, then "; its note says: " and the note of the last return
// its step kept when that return gave one, so the next gatherer of a brief it held reads both.
type EvidenceGatherer struct {
	Epic      string
	Seq       int64
	Step      string
	Started   time.Time
	Ended     time.Time
	Progress  bool
	EndReason string
}

// captureWorkKind is the kind of the pending work a capture is: the work its asking step waits on until the capture's
// end is delivered to it. captureWorkEventPrefix heads the event of that work, the prefix and the capture id, which the
// capture's end block carries as its prompt id.
const (
	captureWorkKind        = "capture"
	captureWorkEventPrefix = "capture:"
)

// AddCapture stores c as a running capture in one write, with its host, files and briefs in the order given. The write
// also begins the capture's pending work under its asking step, started at the capture's creation, so a capture that is
// not stored leaves no pending work either.
func (s *Store) AddCapture(ctx context.Context, capture Capture) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		argv, err := encodeStrings(capture.Argv)
		if err != nil {
			return fmt.Errorf("argv of capture %s: %w", capture.ID, err)
		}
		files, err := encodeStrings(capture.Files)
		if err != nil {
			return fmt.Errorf("files of capture %s: %w", capture.ID, err)
		}
		if err = queries.InsertEvidenceCapture(ctx, sqlcgen.InsertEvidenceCaptureParams{
			ID: capture.ID, Epic: capture.Epic, Repository: capture.Repository, Step: capture.Step,
			Role: capture.Role, Runner: capture.Runner, CommitSha: capture.Commit, Argv: argv, Files: files,
			LimitSeconds: capture.Limit, State: captureRunning, Created: capture.Created.Unix(),
		}); err != nil {
			return fmt.Errorf("insert capture %s: %w", capture.ID, err)
		}
		if err = queries.SetEvidenceCaptureHost(ctx, sqlcgen.SetEvidenceCaptureHostParams{
			Host: capture.Host, ID: capture.ID,
		}); err != nil {
			return fmt.Errorf("host of capture %s: %w", capture.ID, err)
		}
		for _, run := range capture.Briefs {
			if err = queries.InsertEvidenceCaptureBrief(ctx, sqlcgen.InsertEvidenceCaptureBriefParams{
				Capture: capture.ID, Run: run,
			}); err != nil {
				return fmt.Errorf("brief %s of capture %s: %w", run, capture.ID, err)
			}
		}
		if err = BeginWork(ctx, queries, PendingWork{
			Session: capture.Step, Kind: captureWorkKind, Work: capture.ID, Event: captureWorkEventPrefix + capture.ID,
			Started: capture.Created,
		}); err != nil {
			return fmt.Errorf("pending work of capture %s: %w", capture.ID, err)
		}
		return nil
	})
}

// SetCaptureGrant records the pool grant and holder that a running capture runs under, and at as when it started. A
// capture in any other state is ErrEvidenceState, and an unknown capture is ErrNoCapture.
func (s *Store) SetCaptureGrant(ctx context.Context, id, grant, holder string, at time.Time) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := requireCaptureState(ctx, queries, id, captureRunning); err != nil {
			return err
		}
		if err := queries.SetEvidenceCaptureGrant(ctx, sqlcgen.SetEvidenceCaptureGrantParams{
			GrantID: grant, Holder: holder, Started: at.Unix(), ID: id,
		}); err != nil {
			return fmt.Errorf("set grant of capture %s: %w", id, err)
		}
		return nil
	})
}

// RecordCaptureEnd stores what a running capture left in one write, with its files in the order given, and ends it at
// end.At. A capture in any other state is ErrEvidenceState and changes nothing.
func (s *Store) RecordCaptureEnd(ctx context.Context, id string, end EvidenceCapture) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := requireCaptureState(ctx, queries, id, captureRunning); err != nil {
			return err
		}
		cpuUsec, peakBytes := costColumns(end.Cost)
		if err := queries.RecordEvidenceCaptureEnd(ctx, sqlcgen.RecordEvidenceCaptureEndParams{
			Exit: int64(end.Exit), TimedOut: boolInt(end.TimedOut), NotCaptured: end.NotCaptured, LogHash: end.LogHash,
			LogBytes: end.LogBytes, StderrHash: end.StderrHash, StderrBytes: end.StderrBytes, CpuUsec: cpuUsec,
			PeakBytes: peakBytes, Ended: end.At.Unix(), ID: id,
		}); err != nil {
			return fmt.Errorf("record end of capture %s: %w", id, err)
		}
		if err := insertInOrder(end.Artifacts, func(position int64, a EvidenceArtifact) error {
			return queries.InsertEvidenceCaptureFile(ctx, sqlcgen.InsertEvidenceCaptureFileParams{
				Capture: id, Position: position, Path: a.Path, State: a.State, Hash: a.Hash, Blob: a.Blob, Size: a.Size,
			})
		}); err != nil {
			return fmt.Errorf("files of capture %s: %w", id, err)
		}
		return nil
	})
}

// MarkCaptureDelivered records that the step that asked for an ended capture has been told it ended, so UndeliveredCaptures
// no longer returns it. An unknown capture is ErrNoCapture.
func (s *Store) MarkCaptureDelivered(ctx context.Context, id string) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if _, err := captureState(ctx, queries, id); err != nil {
			return err
		}
		if err := queries.MarkEvidenceCaptureDelivered(ctx, id); err != nil {
			return fmt.Errorf("mark capture %s delivered: %w", id, err)
		}
		return nil
	})
}

// Capture returns the stored capture with id, its files and briefs loaded. It returns an error matching ErrNoCapture
// when no capture has that id.
func (s *Store) Capture(ctx context.Context, id string) (Capture, error) {
	queries := sqlcgen.New(s.read)
	stored, err := queries.GetEvidenceCapture(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return Capture{}, fmt.Errorf("capture %s: %w", id, ErrNoCapture)
	}
	if err != nil {
		return Capture{}, fmt.Errorf("get capture %s: %w", id, err)
	}
	return captureOf(ctx, queries, stored)
}

// RunningCaptures returns the captures that are running, ordered by created, then id.
func (s *Store) RunningCaptures(ctx context.Context) ([]Capture, error) {
	queries := sqlcgen.New(s.read)
	stored, err := queries.ListRunningEvidenceCaptures(ctx)
	if err != nil {
		return nil, fmt.Errorf("list running captures: %w", err)
	}
	return capturesOf(ctx, queries, stored)
}

// UndeliveredCaptures returns the ended captures whose asking step has not been told they ended, ordered by end, then id.
func (s *Store) UndeliveredCaptures(ctx context.Context) ([]Capture, error) {
	queries := sqlcgen.New(s.read)
	stored, err := queries.ListUndeliveredEvidenceCaptures(ctx)
	if err != nil {
		return nil, fmt.Errorf("list undelivered captures: %w", err)
	}
	return capturesOf(ctx, queries, stored)
}

// The states a capture is in: running until RecordCaptureEnd ends it, and ended after.
const (
	captureRunning = "running"
	captureEnded   = "ended"
)

// notCapturedKilled is the NotCaptured of a capture that timed out, and of a run attached to one. It is the reason the
// capture's end gives it.
const notCapturedKilled = "killed at its limit"

// NotCapturedWardenCancel is the prefix of the NotCaptured of a capture that the warden cancels. The warden's reason
// follows it after the prefix.
const NotCapturedWardenCancel = "cancelled by the warden: "

// artifactMissing is the state of an artifact a run names that its capture kept no file of.
const artifactMissing = "missing"

// requireCaptureState returns an error matching ErrNoCapture when no capture has id, and one matching ErrEvidenceState when
// the capture is not in state want.
func requireCaptureState(ctx context.Context, queries *sqlcgen.Queries, id, want string) error {
	state, err := captureState(ctx, queries, id)
	if err != nil {
		return err
	}
	if state != want {
		return fmt.Errorf("capture %s is %s, not %s: %w", id, state, want, ErrEvidenceState)
	}
	return nil
}

// captureState returns the state of the capture with id, or an error matching ErrNoCapture when no capture has that id.
func captureState(ctx context.Context, queries *sqlcgen.Queries, id string) (string, error) {
	state, err := queries.GetEvidenceCaptureState(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("capture %s: %w", id, ErrNoCapture)
	}
	if err != nil {
		return "", fmt.Errorf("read state of capture %s: %w", id, err)
	}
	return state, nil
}

// capturesOf returns the captures of the stored rows in order, each with its files and briefs loaded.
func capturesOf(ctx context.Context, queries *sqlcgen.Queries, stored []sqlcgen.EvidenceCapture) ([]Capture, error) {
	return convertInOrder(stored, func(row sqlcgen.EvidenceCapture) (Capture, error) {
		return captureOf(ctx, queries, row)
	})
}

// captureOf returns the capture a stored row holds, with its files and briefs loaded.
func captureOf(ctx context.Context, queries *sqlcgen.Queries, stored sqlcgen.EvidenceCapture) (Capture, error) {
	files, err := queries.ListEvidenceCaptureFiles(ctx, stored.ID)
	if err != nil {
		return Capture{}, fmt.Errorf("list files of capture %s: %w", stored.ID, err)
	}
	briefs, err := queries.ListEvidenceCaptureBriefs(ctx, stored.ID)
	if err != nil {
		return Capture{}, fmt.Errorf("list briefs of capture %s: %w", stored.ID, err)
	}
	return captureWith(stored, files, briefs)
}

// captureWith returns the capture a stored row holds, with its files as the artifacts it left and its briefs as given.
func captureWith(
	stored sqlcgen.EvidenceCapture, files []sqlcgen.EvidenceCaptureFile, briefs []string,
) (Capture, error) {
	argv, err := decodeStrings(stored.Argv)
	if err != nil {
		return Capture{}, fmt.Errorf("argv of capture %s: %w", stored.ID, err)
	}
	paths, err := decodeStrings(stored.Files)
	if err != nil {
		return Capture{}, fmt.Errorf("files of capture %s: %w", stored.ID, err)
	}
	capture := Capture{
		ID: stored.ID, Epic: stored.Epic, Repository: stored.Repository, Step: stored.Step, Role: stored.Role,
		Runner: stored.Runner, Host: stored.Host, Commit: stored.CommitSha, Argv: argv, Files: paths, Briefs: briefs,
		Limit: stored.LimitSeconds, State: stored.State, Grant: stored.GrantID, Holder: stored.Holder,
		Exit: int(stored.Exit), TimedOut: stored.TimedOut != 0, NotCaptured: stored.NotCaptured,
		LogHash: stored.LogHash, LogBytes: stored.LogBytes, StderrHash: stored.StderrHash,
		StderrBytes: stored.StderrBytes, Artifacts: mapInOrder(files, captureArtifactOf),
		Delivered: stored.Delivered != 0, Created: time.Unix(stored.Created, 0),
		Cost: costOf(stored.CpuUsec, stored.PeakBytes),
	}
	if stored.Started != 0 {
		capture.Started = time.Unix(stored.Started, 0)
	}
	if stored.Ended != 0 {
		capture.Ended = time.Unix(stored.Ended, 0)
	}
	return capture, nil
}

// captureArtifactOf returns the artifact a stored file row holds.
func captureArtifactOf(file sqlcgen.EvidenceCaptureFile) EvidenceArtifact {
	return EvidenceArtifact{Path: file.Path, State: file.State, Hash: file.Hash, Blob: file.Blob, Size: file.Size}
}

// CapturesAt returns the captures of repository at commit, ordered by created, then id, each with its files and briefs
// loaded.
func (s *Store) CapturesAt(ctx context.Context, repository, commit string) ([]Capture, error) {
	queries := sqlcgen.New(s.read)
	stored, err := queries.ListEvidenceCapturesAt(ctx, sqlcgen.ListEvidenceCapturesAtParams{
		Repository: repository, CommitSha: commit,
	})
	if err != nil {
		return nil, fmt.Errorf("list captures at %s: %w", commit, err)
	}
	return capturesOf(ctx, queries, stored)
}

// AttachCapture attaches the capture to each of runs, in one write, and returns the runs as stored, in the order given.
// A capture that is still running is joined to each run that is waiting or gathering: the capture is linked to the run,
// so Capture.Briefs names it, and the run keeps its state. Its gatherer keeps it gathering while the capture runs, and
// SettleCaptureBriefs attaches the capture to it once the capture ends. A joined run is returned with no capture id,
// exit or logs. An ended capture is attached to each run that is waiting or gathering, and linked to it: the run takes
// the capture's id, its exit, timeout and logs, and the artifacts its item names, which are the capture's file of each
// path or a missing file when the capture kept none. A run whose capture timed out or exited EnvironmentExit ends not
// captured, and a run whose capture has another reason ends with that reason (see attachNotCaptured). Any other run
// moves to judging. A capture that does not exist is ErrNoCapture. A run that names no stored run is ErrNoEvidenceRun,
// and one that is not waiting or gathering ErrEvidenceState. Any refusal changes nothing. at is when the ended capture
// was attached, and the time each run it ends not captured ends.
func (s *Store) AttachCapture(ctx context.Context, capture string, runs []string, at time.Time) ([]EvidenceRun, error) {
	var attached []EvidenceRun
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		state, err := captureState(ctx, queries, capture)
		if err != nil {
			return err
		}
		if state == captureRunning {
			attached, err = joinRuns(ctx, queries, capture, runs)
			return err
		}
		ended, err := endedCapture(ctx, queries, capture)
		if err != nil {
			return err
		}
		attached, err = attachEndedRuns(ctx, queries, ended, runs, at)
		return err
	})
	if err != nil {
		return nil, err
	}
	return attached, nil
}

// joinRuns joins the running capture to each of runs, in order, as AttachCapture describes, and returns the runs as
// stored.
func joinRuns(ctx context.Context, queries *sqlcgen.Queries, capture string, runs []string) ([]EvidenceRun, error) {
	joined := make([]EvidenceRun, 0, len(runs))
	for _, id := range runs {
		run, err := joinRun(ctx, queries, capture, id)
		if err != nil {
			return nil, err
		}
		joined = append(joined, run)
	}
	return joined, nil
}

// joinRun links the running capture to the run with id, as AttachCapture describes, and returns the run as stored. The
// run keeps its state. A run that is not waiting or gathering is ErrEvidenceState, and one that names no stored run
// ErrNoEvidenceRun.
func joinRun(ctx context.Context, queries *sqlcgen.Queries, capture, id string) (EvidenceRun, error) {
	if err := requireBriefOpen(ctx, queries, id); err != nil {
		return EvidenceRun{}, err
	}
	if err := linkBrief(ctx, queries, capture, id); err != nil {
		return EvidenceRun{}, err
	}
	row, err := queries.GetEvidenceRun(ctx, id)
	if err != nil {
		return EvidenceRun{}, fmt.Errorf("get evidence run %s: %w", id, err)
	}
	return evidenceRunOf(ctx, queries, row)
}

// attachEndedRuns attaches the ended capture to each of runs, in order, as AttachCapture describes, and returns the runs
// as stored.
func attachEndedRuns(
	ctx context.Context, queries *sqlcgen.Queries, capture Capture, runs []string, at time.Time,
) ([]EvidenceRun, error) {
	attached := make([]EvidenceRun, 0, len(runs))
	for _, id := range runs {
		run, err := attachRun(ctx, queries, capture, id, attachNotCaptured(capture), at)
		if err != nil {
			return nil, err
		}
		attached = append(attached, run)
	}
	return attached, nil
}

// linkBrief records that the capture with id answers the run with id, unless its links already name the run.
func linkBrief(ctx context.Context, queries *sqlcgen.Queries, capture, id string) error {
	linked, err := queries.ListEvidenceCaptureBriefs(ctx, capture)
	if err != nil {
		return fmt.Errorf("list briefs of capture %s: %w", capture, err)
	}
	if slices.Contains(linked, id) {
		return nil
	}
	if err = queries.InsertEvidenceCaptureBrief(ctx, sqlcgen.InsertEvidenceCaptureBriefParams{
		Capture: capture, Run: id,
	}); err != nil {
		return fmt.Errorf("brief %s of capture %s: %w", id, capture, err)
	}
	return nil
}

// SettleCaptureBriefs settles, in one write, the briefs the ended capture was started for that are still waiting or
// gathering, and returns the runs it moved, as stored, in the order they were filed. A capture that captured is attached to
// each of them, as AttachCapture attaches it, so its asker need not outlive it. One that captured nothing (see
// attachNotCaptured) leaves a waiting brief to the next gatherer, and a gathering brief to the running gatherer that holds
// it or to another running capture that answers it. One the warden cancelled (see NotCapturedWardenCancel) moves each
// brief it answers back to waiting with no gatherer, even one a running gatherer holds, unless another running capture
// answers that brief. Any other gathering brief, whose gatherer ended while the capture ran, goes back to waiting with no
// gatherer, however many gatherers held it before. The capture is marked settled in the same write, so it is no longer in
// flight for the briefs it answers (see UnservedBriefsOf). A capture that is not ended is ErrEvidenceState, and one that
// does not exist ErrNoCapture. A capture settled again moves nothing.
func (s *Store) SettleCaptureBriefs(ctx context.Context, capture string, at time.Time) ([]EvidenceRun, error) {
	var moved []EvidenceRun
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		ended, err := endedCapture(ctx, queries, capture)
		if err != nil {
			return err
		}
		if err = queries.MarkEvidenceCaptureSettled(ctx, capture); err != nil {
			return fmt.Errorf("mark capture %s settled: %w", capture, err)
		}
		open, err := queries.ListOpenBriefsOfCapture(ctx, capture)
		if err != nil {
			return fmt.Errorf("list open briefs of capture %s: %w", capture, err)
		}
		captured := attachNotCaptured(ended) == ""
		for _, brief := range open {
			run, settled, settleErr := settleBrief(ctx, queries, ended, brief, captured, at)
			if settleErr != nil {
				return settleErr
			}
			if settled {
				moved = append(moved, run)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return moved, nil
}

// settleBrief settles brief, an open run the ended capture was started for, as SettleCaptureBriefs describes, and returns
// the run as stored and whether it moved. captured is whether the capture captured.
func settleBrief(
	ctx context.Context,
	queries *sqlcgen.Queries,
	capture Capture,
	brief sqlcgen.EvidenceRun,
	captured bool,
	at time.Time,
) (EvidenceRun, bool, error) {
	if captured {
		run, err := attachRun(ctx, queries, capture, brief.ID, attachNotCaptured(capture), at)
		return run, err == nil, err
	}
	if wardenCancelled(capture) {
		return settleCancelledBrief(ctx, queries, brief)
	}
	if brief.State != RunGathering {
		return EvidenceRun{}, false, nil
	}
	answered, err := briefAnswered(ctx, queries, brief)
	if err != nil || answered {
		return EvidenceRun{}, false, err
	}
	return releaseOpenBrief(ctx, queries, brief.ID)
}

// settleCancelledBrief settles brief, an open run a capture the warden cancelled was started for, as SettleCaptureBriefs
// describes: it goes back to waiting with no gatherer, whoever holds it, unless a running capture still answers it. It
// returns the run as stored and whether it moved.
func settleCancelledBrief(
	ctx context.Context, queries *sqlcgen.Queries, brief sqlcgen.EvidenceRun,
) (EvidenceRun, bool, error) {
	answered, err := captureAnswers(ctx, queries, brief.ID)
	if err != nil || answered {
		return EvidenceRun{}, false, err
	}
	return releaseOpenBrief(ctx, queries, brief.ID)
}

// releaseOpenBrief moves the open brief id back to waiting with no gatherer, and returns the run as stored and whether it
// moved. A waiting brief holds no gatherer, so the release leaves it as it is.
func releaseOpenBrief(ctx context.Context, queries *sqlcgen.Queries, id string) (EvidenceRun, bool, error) {
	if _, err := queries.ReleaseEvidenceBrief(ctx, id); err != nil {
		return EvidenceRun{}, false, fmt.Errorf("release brief %s: %w", id, err)
	}
	row, err := queries.GetEvidenceRun(ctx, id)
	if err != nil {
		return EvidenceRun{}, false, fmt.Errorf("get brief %s: %w", id, err)
	}
	run, err := evidenceRunOf(ctx, queries, row)
	return run, err == nil, err
}

// wardenCancelled reports whether the warden cancelled the capture, which its NotCaptured names.
func wardenCancelled(capture Capture) bool {
	return strings.HasPrefix(capture.NotCaptured, NotCapturedWardenCancel)
}

// briefAnswered reports whether the gathering brief is still answered by someone: the running gatherer of its epic holds
// it, or a capture started for it still runs.
func briefAnswered(ctx context.Context, queries *sqlcgen.Queries, brief sqlcgen.EvidenceRun) (bool, error) {
	gatherer, err := queries.GetRunningEvidenceGatherer(ctx, brief.Epic)
	switch {
	case err == nil && gatherer.Step == brief.Gatherer:
		return true, nil
	case err != nil && !errors.Is(err, sql.ErrNoRows):
		return false, fmt.Errorf("get running gatherer of epic %s: %w", brief.Epic, err)
	}
	return captureAnswers(ctx, queries, brief.ID)
}

// captureAnswers reports whether a capture started for the brief with id still runs.
func captureAnswers(ctx context.Context, queries *sqlcgen.Queries, id string) (bool, error) {
	running, err := queries.CountRunningCapturesOfBrief(ctx, id)
	if err != nil {
		return false, fmt.Errorf("count running captures of brief %s: %w", id, err)
	}
	return running > 0, nil
}

// endedCapture returns the ended capture with id as stored, with its files and briefs. A capture that is not ended is
// ErrEvidenceState, and one that does not exist ErrNoCapture.
func endedCapture(ctx context.Context, queries *sqlcgen.Queries, id string) (Capture, error) {
	if err := requireCaptureState(ctx, queries, id, captureEnded); err != nil {
		return Capture{}, err
	}
	stored, err := queries.GetEvidenceCapture(ctx, id)
	if err != nil {
		return Capture{}, fmt.Errorf("get capture %s: %w", id, err)
	}
	return captureOf(ctx, queries, stored)
}

// requireBriefOpen returns an error matching ErrNoEvidenceRun when no run has id, and one matching ErrEvidenceState when
// the run is not waiting or gathering.
func requireBriefOpen(ctx context.Context, queries *sqlcgen.Queries, id string) error {
	state, err := queries.GetEvidenceRunState(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("evidence run %s: %w", id, ErrNoEvidenceRun)
	}
	if err != nil {
		return fmt.Errorf("read state of evidence run %s: %w", id, err)
	}
	if state != RunWaiting && state != RunGathering {
		return fmt.Errorf("evidence run %s is %s, not waiting or gathering: %w", id, state, ErrEvidenceState)
	}
	return nil
}

// attachRun attaches the ended capture to the run with id, as AttachCapture describes, with notCaptured as the reason the run
// captured nothing (empty when it captured), links the capture to the run, and returns the run as stored. A run that is
// not waiting or gathering is ErrEvidenceState, and an unknown run is ErrNoEvidenceRun.
func attachRun(
	ctx context.Context, queries *sqlcgen.Queries, capture Capture, id, notCaptured string, at time.Time,
) (EvidenceRun, error) {
	if err := requireBriefOpen(ctx, queries, id); err != nil {
		return EvidenceRun{}, err
	}
	row, err := queries.GetEvidenceRun(ctx, id)
	if err != nil {
		return EvidenceRun{}, fmt.Errorf("get evidence run %s: %w", id, err)
	}
	spec, err := decodeItem(row.Spec)
	if err != nil {
		return EvidenceRun{}, fmt.Errorf("spec of evidence run %s: %w", id, err)
	}
	taken, err := queries.AttachEvidenceRunCapture(
		ctx,
		sqlcgen.AttachEvidenceRunCaptureParams{Capture: capture.ID, ID: id},
	)
	if err != nil {
		return EvidenceRun{}, fmt.Errorf("attach capture %s to evidence run %s: %w", capture.ID, id, err)
	}
	if taken != 1 {
		return EvidenceRun{}, fmt.Errorf("attach capture %s to evidence run %s: %w", capture.ID, id, ErrEvidenceState)
	}
	err = linkBrief(ctx, queries, capture.ID, id)
	if err != nil {
		return EvidenceRun{}, err
	}
	next, ended := runJudging, int64(0)
	if notCaptured != "" {
		next, ended = runEnded, at.Unix()
	}
	if err = queries.RecordEvidenceRunCapture(ctx, sqlcgen.RecordEvidenceRunCaptureParams{
		Exit: int64(capture.Exit), TimedOut: boolInt(capture.TimedOut), NotCaptured: notCaptured,
		LogHash: capture.LogHash, LogBytes: capture.LogBytes, StderrHash: capture.StderrHash,
		StderrBytes: capture.StderrBytes, State: next, Ended: ended, ID: id,
	}); err != nil {
		return EvidenceRun{}, fmt.Errorf("record capture of evidence run %s: %w", id, err)
	}
	if err = insertInOrder(
		attachArtifacts(capture.Artifacts, spec.Artifacts),
		func(position int64, a EvidenceArtifact) error {
			return queries.InsertEvidenceArtifact(ctx, sqlcgen.InsertEvidenceArtifactParams{
				Run: id, Position: position, Path: a.Path, State: a.State, Hash: a.Hash, Blob: a.Blob, Size: a.Size,
			})
		},
	); err != nil {
		return EvidenceRun{}, fmt.Errorf("artifacts of evidence run %s: %w", id, err)
	}
	row, err = queries.GetEvidenceRun(ctx, id)
	if err != nil {
		return EvidenceRun{}, fmt.Errorf("read evidence run %s: %w", id, err)
	}
	return evidenceRunOf(ctx, queries, row)
}

// attachNotCaptured returns the reason a run attached to capture captured nothing: the reason the capture's end gave it,
// which for one that exited EnvironmentExit holds the newest lines of its stderr (EnvironmentNotCaptured). A capture that
// stores no reason of its own was killed at its limit when it timed out, and failed in its environment when it exited
// EnvironmentExit. Any other such capture captured, so the reason is empty.
func attachNotCaptured(capture Capture) string {
	switch {
	case capture.NotCaptured != "":
		return capture.NotCaptured
	case capture.TimedOut:
		return notCapturedKilled
	case capture.Exit == EnvironmentExit:
		return NotCapturedEnvironment
	}
	return ""
}

// attachArtifacts returns the artifacts of a run whose item names paths, in the order given: the capture's file of each
// path, or a missing file when the capture kept none of that path.
func attachArtifacts(files []EvidenceArtifact, paths []string) []EvidenceArtifact {
	artifacts := make([]EvidenceArtifact, 0, len(paths))
	for _, path := range paths {
		i := slices.IndexFunc(files, func(file EvidenceArtifact) bool { return file.Path == path })
		if i < 0 {
			artifacts = append(artifacts, EvidenceArtifact{Path: path, State: artifactMissing})
			continue
		}
		artifacts = append(artifacts, files[i])
	}
	return artifacts
}

// OpenBriefs returns the captured runs of epic that are waiting or gathering, ordered by created, then id, each with its
// artifacts. It reads the runs in one query and the artifacts of the epic in another.
func (s *Store) OpenBriefs(ctx context.Context, epic string) ([]EvidenceRun, error) {
	queries := sqlcgen.New(s.read)
	stored, err := queries.ListOpenEvidenceBriefs(ctx, epic)
	if err != nil {
		return nil, fmt.Errorf("list open briefs of epic %s: %w", epic, err)
	}
	artifacts, err := queries.ListEpicEvidenceArtifacts(ctx, epic)
	if err != nil {
		return nil, fmt.Errorf("list evidence artifacts of epic %s: %w", epic, err)
	}
	return evidenceRunsOf(stored, artifacts)
}

// CountOpenBriefsAt returns how many captured runs of repository are waiting or gathering at commit: the briefs a
// capture of that commit could still answer.
func (s *Store) CountOpenBriefsAt(ctx context.Context, repository, commit string) (int, error) {
	count, err := sqlcgen.New(s.read).CountOpenEvidenceBriefsAt(ctx, sqlcgen.CountOpenEvidenceBriefsAtParams{
		Repository: repository, Commit: commit,
	})
	if err != nil {
		return 0, fmt.Errorf("count open briefs at %s: %w", commit, err)
	}
	return int(count), nil
}

// EpicsWithWaitingBriefs returns the ids of the epics that hold a waiting captured run, ordered by id.
func (s *Store) EpicsWithWaitingBriefs(ctx context.Context) ([]string, error) {
	epics, err := sqlcgen.New(s.read).ListEpicsWithWaitingBriefs(ctx)
	if err != nil {
		return nil, fmt.Errorf("list epics with waiting briefs: %w", err)
	}
	return epics, nil
}

// StartEvidenceGatherer records step as the next gatherer of epic, started at at, in one write. It numbers the gatherer
// after the epic's last one. An epic with a running gatherer is ErrGathererRunning and records nothing. Every waiting
// run of the epic moves to gathering, held by step, and the failed start recorded for the epic, if any
// (RecordGathererStartFailure), is removed, since a gatherer has now started.
func (s *Store) StartEvidenceGatherer(ctx context.Context, epic, step string, at time.Time) (EvidenceGatherer, error) {
	var gatherer EvidenceGatherer
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		_, err := queries.GetRunningEvidenceGatherer(ctx, epic)
		if err == nil {
			return fmt.Errorf("start gatherer %s of epic %s: %w", step, epic, ErrGathererRunning)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("read running gatherer of epic %s: %w", epic, err)
		}
		stored, err := queries.StartEvidenceGatherer(ctx, sqlcgen.StartEvidenceGathererParams{
			Epic: epic, Step: step, Started: at.Unix(),
		})
		if err != nil {
			return fmt.Errorf("insert gatherer %s of epic %s: %w", step, epic, err)
		}
		gatherer = gathererOf(stored)
		if err = queries.DeleteEvidenceGathererFailure(ctx, epic); err != nil {
			return fmt.Errorf("clear failed gatherer start of epic %s: %w", epic, err)
		}
		open, err := queries.ListOpenEvidenceBriefs(ctx, epic)
		if err != nil {
			return fmt.Errorf("list open briefs of epic %s: %w", epic, err)
		}
		for _, run := range open {
			if run.State != RunWaiting {
				continue
			}
			if takeErr := takeBrief(ctx, queries, run.ID, step); takeErr != nil {
				return takeErr
			}
		}
		return nil
	})
	if err != nil {
		return EvidenceGatherer{}, err
	}
	return gatherer, nil
}

// RecordGathererStartFailure records in one write that a start of epic's evidence gatherer failed at at, for reason,
// in place of any failed start recorded for the epic before. The record stands until a gatherer of the epic starts
// (StartEvidenceGatherer), and the stall check reads each captured run of the epic that waits from before it, while no
// gatherer of the epic runs, as one nothing works on (see UnservedRun).
func (s *Store) RecordGathererStartFailure(ctx context.Context, epic, reason string, at time.Time) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := queries.UpsertEvidenceGathererFailure(ctx, sqlcgen.UpsertEvidenceGathererFailureParams{
			Epic: epic, At: at.Unix(), Reason: reason,
		}); err != nil {
			return fmt.Errorf("record failed gatherer start of epic %s: %w", epic, err)
		}
		return nil
	})
}

// TakeEvidenceBrief makes step the gatherer of the waiting run, which moves to gathering. A run that is not waiting is
// ErrEvidenceState, and an unknown run is ErrNoEvidenceRun.
func (s *Store) TakeEvidenceBrief(ctx context.Context, run, step string) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := requireRunState(ctx, queries, run, RunWaiting); err != nil {
			return err
		}
		return takeBrief(ctx, queries, run, step)
	})
}

// takeBrief moves the waiting run id to gathering, held by step, and records step among the gatherers that took it. The run
// must be waiting: a run that is not is ErrEvidenceState.
func takeBrief(ctx context.Context, queries *sqlcgen.Queries, id, step string) error {
	taken, err := queries.TakeEvidenceBrief(ctx, sqlcgen.TakeEvidenceBriefParams{Gatherer: step, ID: id})
	if err != nil {
		return fmt.Errorf("take brief %s: %w", id, err)
	}
	if taken != 1 {
		return fmt.Errorf("take brief %s: %w", id, ErrEvidenceState)
	}
	record := sqlcgen.InsertEvidenceBriefGathererParams{Run: id, Step: step}
	if err = queries.InsertEvidenceBriefGatherer(ctx, record); err != nil {
		return fmt.Errorf("record gatherer %s of brief %s: %w", step, id, err)
	}
	return nil
}

// EndEvidenceGatherer ends the running gatherer step of epic, which is step, at at, in one write, and settles the
// briefs it still holds as left says. A brief step holds that a running capture was started for stays gathering, for
// SettleCaptureBriefs to settle once that capture ends. Each other brief goes back to waiting with no gatherer when the
// gatherer was not given it, when its step ended engine_restarted, or when the gatherer made progress (see
// gathererProgressed). Any other ends not captured, with a reason that names the step and how it ended and the note of
// its last kept return when it gave one, so no judge starts for it and the planner decides what follows. The gatherer's
// end is recorded with how it ended and that note (see EvidenceGatherer.EndReason), so the next gatherer of a brief
// that went back to waiting reads both in the brief's history. The briefs that went back to waiting are returned as
// stored. A step that is not the running gatherer of epic is ErrGathererNotRunning and changes nothing.
func (s *Store) EndEvidenceGatherer(
	ctx context.Context, epic, step string, left GathererLeft, at time.Time,
) ([]EvidenceRun, error) {
	var released []EvidenceRun
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		waiting, err := endGathererBriefs(ctx, queries, epic, step, left, at)
		if err != nil {
			return err
		}
		released, err = briefsOf(ctx, queries, waiting)
		return err
	})
	if err != nil {
		return nil, err
	}
	return released, nil
}

// endGathererBriefs ends the running gatherer step of epic within queries' write, and returns the ids of the briefs
// step held that went back to waiting. A brief a running capture answers stays gathering whatever the gatherer did, and
// the rest are released or ended as EndEvidenceGatherer describes.
func endGathererBriefs(
	ctx context.Context, queries *sqlcgen.Queries, epic, step string, left GathererLeft, at time.Time,
) ([]string, error) {
	endReason := left.Ending
	if left.Note != "" {
		endReason += "; its note says: " + left.Note
	}
	ended, err := queries.EndEvidenceGatherer(ctx, sqlcgen.EndEvidenceGathererParams{
		Ended: at.Unix(), EndReason: endReason, Epic: epic, Step: step,
	})
	if err != nil {
		return nil, fmt.Errorf("end gatherer %s of epic %s: %w", step, epic, err)
	}
	if ended != 1 {
		return nil, fmt.Errorf("end gatherer %s of epic %s: %w", step, epic, ErrGathererNotRunning)
	}
	stored, err := queries.GetEvidenceGathererOf(ctx, step)
	if err != nil {
		return nil, fmt.Errorf("get gatherer %s: %w", step, err)
	}
	progressed, err := gathererProgressed(ctx, queries, stored)
	if err != nil {
		return nil, err
	}
	held, err := queries.ListUnansweredBriefsOfGatherer(ctx, step)
	if err != nil {
		return nil, fmt.Errorf("list briefs of gatherer %s: %w", step, err)
	}
	reason := fmt.Sprintf(
		"evidence gatherer %s ended (%s) having started, attached, joined or left no brief", step, left.Ending,
	)
	if left.Note != "" {
		reason += ", and its note says: " + left.Note
	}
	waiting := make([]string, 0, len(held))
	for _, run := range held {
		if !slices.Contains(left.Given, run.ID) || left.Restarted || progressed {
			if releaseErr := releaseBrief(ctx, queries, run.ID); releaseErr != nil {
				return nil, releaseErr
			}
			waiting = append(waiting, run.ID)
			continue
		}
		if endErr := endBriefLeft(ctx, queries, run.ID, reason, at); endErr != nil {
			return nil, endErr
		}
	}
	return waiting, nil
}

// UnservedBriefsOf returns the captured runs that the gatherer step holds gathering and that no capture in flight
// answers, ordered by created, then id: no capture linked to the run is running, and none has ended with its briefs not
// yet settled (SettleCaptureBriefs) and its end not yet delivered. A capture's briefs are settled before its end is
// delivered, so a delivered capture that was never settled, as one whose asker settles no briefs, is not in flight
// either. These are the briefs the gatherer has started, attached or joined no capture for and has not left, and those
// whose capture captured nothing and left them with it.
func (s *Store) UnservedBriefsOf(ctx context.Context, step string) ([]EvidenceRun, error) {
	queries := sqlcgen.New(s.read)
	stored, err := queries.ListUnservedBriefsOfGatherer(ctx, step)
	if err != nil {
		return nil, fmt.Errorf("list unserved briefs of gatherer %s: %w", step, err)
	}
	runs := make([]EvidenceRun, 0, len(stored))
	for _, row := range stored {
		run, runErr := evidenceRunOf(ctx, queries, row)
		if runErr != nil {
			return nil, runErr
		}
		runs = append(runs, run)
	}
	return runs, nil
}

// ReleaseOrphanedBriefs sends the gathering runs of epic that nothing works on back to waiting with no gatherer, in one
// write, and returns them as stored, in the order they were filed. Those are the runs UnservedRun names as held: each
// is held by a gatherer whose end is recorded, or by a step no gatherer is recorded under, and no capture in flight
// answers it (ListUnservedEpicBriefs). The gatherer that held each stays among the run's earlier gatherers, with how it
// ended, so the next gatherer reads that in the run's history (see BriefHistory). No current path leaves such a run, so
// this is a backstop: no planner action moves a gathering run, and the gatherers take a waiting one.
func (s *Store) ReleaseOrphanedBriefs(ctx context.Context, epic string) ([]EvidenceRun, error) {
	var released []EvidenceRun
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		rows, err := queries.ListUnservedEpicBriefs(ctx, epic)
		if err != nil {
			return fmt.Errorf("list unserved briefs of epic %s: %w", epic, err)
		}
		ids := make([]string, 0, len(rows))
		for _, row := range rows {
			if releaseErr := releaseBrief(ctx, queries, row.ID); releaseErr != nil {
				return releaseErr
			}
			ids = append(ids, row.ID)
		}
		released, err = briefsOf(ctx, queries, ids)
		return err
	})
	if err != nil {
		return nil, err
	}
	return released, nil
}

// gathererProgressed reports whether the gatherer stored as row made progress: it reported progress, or a capture was
// started for its step.
func gathererProgressed(ctx context.Context, queries *sqlcgen.Queries, row sqlcgen.EvidenceGatherer) (bool, error) {
	if row.Progress != 0 {
		return true, nil
	}
	captures, err := queries.CountEvidenceCapturesOfStep(ctx, row.Step)
	if err != nil {
		return false, fmt.Errorf("count captures of gatherer %s: %w", row.Step, err)
	}
	return captures > 0, nil
}

// releaseBrief moves the gathering brief id back to waiting with no gatherer. A brief that is not gathering is
// ErrEvidenceState.
func releaseBrief(ctx context.Context, queries *sqlcgen.Queries, id string) error {
	released, err := queries.ReleaseEvidenceBrief(ctx, id)
	if err != nil {
		return fmt.Errorf("release brief %s: %w", id, err)
	}
	if released != 1 {
		return fmt.Errorf("release brief %s: %w", id, ErrEvidenceState)
	}
	return nil
}

// endBriefLeft ends the gathering brief id as not captured at at, with reason, for the gatherer that left it unattached. The
// brief is released first, so no gatherer holds it once it has ended.
func endBriefLeft(ctx context.Context, queries *sqlcgen.Queries, id, reason string, at time.Time) error {
	if err := releaseBrief(ctx, queries, id); err != nil {
		return err
	}
	if err := queries.RecordEvidenceRunCapture(ctx, sqlcgen.RecordEvidenceRunCaptureParams{
		NotCaptured: reason, State: runEnded, Ended: at.Unix(), ID: id,
	}); err != nil {
		return fmt.Errorf("end brief %s not captured: %w", id, err)
	}
	return nil
}

// briefsOf returns the stored runs of ids, in the order given, each with its artifacts.
func briefsOf(ctx context.Context, queries *sqlcgen.Queries, ids []string) ([]EvidenceRun, error) {
	runs := make([]EvidenceRun, 0, len(ids))
	for _, id := range ids {
		stored, err := queries.GetEvidenceRun(ctx, id)
		if err != nil {
			return nil, fmt.Errorf("get brief %s: %w", id, err)
		}
		run, err := evidenceRunOf(ctx, queries, stored)
		if err != nil {
			return nil, err
		}
		runs = append(runs, run)
	}
	return runs, nil
}

// RunningEvidenceGatherer returns the running gatherer of epic, and whether the epic has one.
func (s *Store) RunningEvidenceGatherer(ctx context.Context, epic string) (EvidenceGatherer, bool, error) {
	stored, err := sqlcgen.New(s.read).GetRunningEvidenceGatherer(ctx, epic)
	if errors.Is(err, sql.ErrNoRows) {
		return EvidenceGatherer{}, false, nil
	}
	if err != nil {
		return EvidenceGatherer{}, false, fmt.Errorf("get running gatherer of epic %s: %w", epic, err)
	}
	return gathererOf(stored), true, nil
}

// RunningEvidenceGatherers returns the running gatherers of every epic, ordered by epic, then seq.
func (s *Store) RunningEvidenceGatherers(ctx context.Context) ([]EvidenceGatherer, error) {
	stored, err := sqlcgen.New(s.read).ListRunningEvidenceGatherers(ctx)
	if err != nil {
		return nil, fmt.Errorf("list running gatherers: %w", err)
	}
	return mapInOrder(stored, gathererOf), nil
}

// EvidenceGathererOf returns the gatherer whose step is step, and whether one has that step.
func (s *Store) EvidenceGathererOf(ctx context.Context, step string) (EvidenceGatherer, bool, error) {
	stored, err := sqlcgen.New(s.read).GetEvidenceGathererOf(ctx, step)
	if errors.Is(err, sql.ErrNoRows) {
		return EvidenceGatherer{}, false, nil
	}
	if err != nil {
		return EvidenceGatherer{}, false, fmt.Errorf("get gatherer of step %s: %w", step, err)
	}
	return gathererOf(stored), true, nil
}

// gathererOf returns the gatherer a stored row holds. Ended is zero while the gatherer runs.
func gathererOf(stored sqlcgen.EvidenceGatherer) EvidenceGatherer {
	gatherer := EvidenceGatherer{
		Epic: stored.Epic, Seq: stored.Seq, Step: stored.Step, Started: time.Unix(stored.Started, 0),
		Progress: stored.Progress != 0, EndReason: stored.EndReason,
	}
	if stored.Ended != 0 {
		gatherer.Ended = time.Unix(stored.Ended, 0)
	}
	return gatherer
}

// BriefHistory is what a captured run went through before its current gatherer. Gatherers are the earlier gatherers
// that held it, in the order they started, and Captures are the captures it was linked to that captured nothing.
type BriefHistory struct {
	Gatherers []EvidenceGatherer
	Captures  []Capture
}

// LeaveEvidenceBriefs leaves the captured runs of epic that step holds unattached, in one write, and returns the runs as
// stored, in the order given. Each is ended as not captured with the reason "left by evidence gatherer <step>: <reason>",
// and step is marked as having made progress. step must be the running gatherer of epic, or the call is
// ErrGathererNotRunning. An empty reason is ErrEvidenceState, and so is a run that step does not hold gathering or that a
// running capture answers. An unknown run is ErrNoEvidenceRun. Any refusal changes nothing.
func (s *Store) LeaveEvidenceBriefs(
	ctx context.Context, epic, step, reason string, runs []string, at time.Time,
) ([]EvidenceRun, error) {
	var left []EvidenceRun
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := requireRunningGatherer(ctx, queries, epic, step); err != nil {
			return err
		}
		if reason == "" {
			return fmt.Errorf("leave briefs of gatherer %s: empty reason: %w", step, ErrEvidenceState)
		}
		for _, id := range runs {
			if err := requireHeldBrief(ctx, queries, id, step); err != nil {
				return err
			}
		}
		leftReason := fmt.Sprintf("left by evidence gatherer %s: %s", step, reason)
		for _, id := range runs {
			if err := endBriefLeft(ctx, queries, id, leftReason, at); err != nil {
				return err
			}
		}
		if err := queries.MarkEvidenceGathererProgress(ctx, step); err != nil {
			return fmt.Errorf("mark gatherer %s progress: %w", step, err)
		}
		var err error
		left, err = briefsOf(ctx, queries, runs)
		return err
	})
	if err != nil {
		return nil, err
	}
	return left, nil
}

// requireRunningGatherer returns an error matching ErrGathererNotRunning unless step is the running gatherer of epic.
func requireRunningGatherer(ctx context.Context, queries *sqlcgen.Queries, epic, step string) error {
	running, err := queries.GetRunningEvidenceGatherer(ctx, epic)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("gatherer %s of epic %s: %w", step, epic, ErrGathererNotRunning)
	}
	if err != nil {
		return fmt.Errorf("read running gatherer of epic %s: %w", epic, err)
	}
	if running.Step != step {
		return fmt.Errorf("gatherer %s of epic %s: %w", step, epic, ErrGathererNotRunning)
	}
	return nil
}

// requireHeldBrief returns an error matching ErrEvidenceState unless the run id is gathering, held by step, and no running
// capture answers it. An unknown run is ErrNoEvidenceRun.
func requireHeldBrief(ctx context.Context, queries *sqlcgen.Queries, id, step string) error {
	row, err := queries.GetEvidenceRun(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("evidence run %s: %w", id, ErrNoEvidenceRun)
	}
	if err != nil {
		return fmt.Errorf("get evidence run %s: %w", id, err)
	}
	if row.State != RunGathering || row.Gatherer != step {
		return fmt.Errorf(
			"evidence run %s is %s held by %q, not gathering for gatherer %s: %w",
			id, row.State, row.Gatherer, step, ErrEvidenceState,
		)
	}
	running, err := queries.CountRunningCapturesOfBrief(ctx, id)
	if err != nil {
		return fmt.Errorf("count running captures of evidence run %s: %w", id, err)
	}
	if running > 0 {
		return fmt.Errorf("evidence run %s is answered by a running capture: %w", id, ErrEvidenceState)
	}
	return nil
}

// MarkEvidenceGathererProgress records in one write that the gatherer step has reported progress, so its end keeps the
// briefs it holds for their captures and sends the rest back to waiting (see EndEvidenceGatherer). A step no gatherer has
// is ErrGathererNotRunning and changes nothing.
func (s *Store) MarkEvidenceGathererProgress(ctx context.Context, step string) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if _, err := queries.GetEvidenceGathererOf(ctx, step); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("gatherer %s: %w", step, ErrGathererNotRunning)
			}
			return fmt.Errorf("get gatherer %s: %w", step, err)
		}
		if err := queries.MarkEvidenceGathererProgress(ctx, step); err != nil {
			return fmt.Errorf("mark gatherer %s progress: %w", step, err)
		}
		return nil
	})
}

// BriefHistory returns the history of the captured run whose id is run: the ended gatherers that held it, oldest first, and
// the ended captures linked to it that captured nothing, each with the reason it captured nothing (see attachNotCaptured).
// The gatherer that holds it now is not among the gatherers.
func (s *Store) BriefHistory(ctx context.Context, run string) (BriefHistory, error) {
	queries := sqlcgen.New(s.read)
	stored, err := queries.ListEvidenceBriefGatherers(ctx, run)
	if err != nil {
		return BriefHistory{}, fmt.Errorf("list gatherers of brief %s: %w", run, err)
	}
	history := BriefHistory{Gatherers: []EvidenceGatherer{}, Captures: []Capture{}}
	for _, row := range stored {
		if row.Ended != 0 {
			history.Gatherers = append(history.Gatherers, gathererOf(row))
		}
	}
	captures, err := queries.ListEndedCapturesOfBrief(ctx, run)
	if err != nil {
		return BriefHistory{}, fmt.Errorf("list captures of brief %s: %w", run, err)
	}
	for _, row := range captures {
		capture, captureErr := captureOf(ctx, queries, row)
		if captureErr != nil {
			return BriefHistory{}, captureErr
		}
		reason := attachNotCaptured(capture)
		if reason == "" {
			continue
		}
		capture.NotCaptured = reason
		history.Captures = append(history.Captures, capture)
	}
	return history, nil
}
