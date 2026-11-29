package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/failtext"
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

// GathererLeft is what the end of a gatherer does with the briefs it still holds that no running capture answers. Given
// names the briefs the gatherer was given, in its prompt or as an event, and each is recorded as given to it. Reason,
// when not empty, ends each held brief that was given not captured with Reason, so no judge starts for it and whoever
// reads the run decides what follows: the gatherer ended done and left it on purpose. Crash is the end of a gatherer
// that crashed, and Ending how it ended, as a reason names it: a held brief it was given ends not captured, saying so,
// when an earlier gatherer given that same brief crashed with the same end, since the gatherers made no progress on it.
// Crash is empty for a gatherer that ended done, and for one a restart ended, which was not its doing. Every other held
// brief goes back to waiting, for the next gatherer: the gatherer crashed otherwise than any earlier gatherer given it,
// a restart ended it, or it was never given the brief.
type GathererLeft struct {
	Reason string
	Given  []string
	Crash  string
	Ending string
}

// Capture is one command orreryd ran for evidence: the command, the repository files it keeps, the evidence runs it
// answers, and what it left. Argv and Files keep their order. Briefs holds the ids of the runs, which the store returns
// in id order. Limit is the
// time limit in seconds. State is running until the capture ends, and Grant and Holder name the pool grant and holder it
// runs under. Artifacts are the files it kept, in order, and Delivered is set once the step that asked for it has been told
// it ended.
// Times are stored at whole seconds, and Ended is zero while the capture runs.
type Capture struct {
	ID          string
	Epic        string
	Repository  string
	Step        string
	Role        string
	Runner      string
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
	Ended       time.Time
}

// EvidenceGatherer is one gatherer step of an epic, numbered by Seq in the order the epic started them. Ended is zero
// while the gatherer runs, and an epic has at most one running gatherer.
type EvidenceGatherer struct {
	Epic    string
	Seq     int64
	Step    string
	Started time.Time
	Ended   time.Time
}

// AddCapture stores c as a running capture in one write, with its files and briefs in the order given.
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
		for _, run := range capture.Briefs {
			if err = queries.InsertEvidenceCaptureBrief(ctx, sqlcgen.InsertEvidenceCaptureBriefParams{
				Capture: capture.ID, Run: run,
			}); err != nil {
				return fmt.Errorf("brief %s of capture %s: %w", run, capture.ID, err)
			}
		}
		return nil
	})
}

// SetCaptureGrant records the pool grant and holder that a running capture runs under. A capture in any other state is
// ErrEvidenceState, and an unknown capture is ErrNoCapture.
func (s *Store) SetCaptureGrant(ctx context.Context, id, grant, holder string) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := requireCaptureState(ctx, queries, id, captureRunning); err != nil {
			return err
		}
		if err := queries.SetEvidenceCaptureGrant(ctx, sqlcgen.SetEvidenceCaptureGrantParams{
			GrantID: grant, Holder: holder, ID: id,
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
		if err := queries.RecordEvidenceCaptureEnd(ctx, sqlcgen.RecordEvidenceCaptureEndParams{
			Exit: int64(end.Exit), TimedOut: boolInt(end.TimedOut), NotCaptured: end.NotCaptured, LogHash: end.LogHash,
			LogBytes: end.LogBytes, StderrHash: end.StderrHash, StderrBytes: end.StderrBytes, Ended: end.At.Unix(),
			ID: id,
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
		Runner: stored.Runner, Commit: stored.CommitSha, Argv: argv, Files: paths, Briefs: briefs,
		Limit: stored.LimitSeconds, State: stored.State, Grant: stored.GrantID, Holder: stored.Holder,
		Exit: int(stored.Exit), TimedOut: stored.TimedOut != 0, NotCaptured: stored.NotCaptured,
		LogHash: stored.LogHash, LogBytes: stored.LogBytes, StderrHash: stored.StderrHash,
		StderrBytes: stored.StderrBytes, Artifacts: mapInOrder(files, captureArtifactOf),
		Delivered: stored.Delivered != 0, Created: time.Unix(stored.Created, 0),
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

// AttachCapture attaches the ended capture to each of runs, in one write, and returns the runs as stored, in the order
// given. Each run that is waiting or gathering takes the capture's id, its exit, timeout and logs, and the artifacts its
// item names: the capture's file of each path, or a missing file when the capture kept none. A run whose capture timed out
// or exited EnvironmentExit ends not captured, and a run whose capture has another reason ends with that reason (see
// attachNotCaptured). Any other run moves to judging. A capture that is not ended is ErrEvidenceState, and one that does
// not exist ErrNoCapture. A run that names no stored run is ErrNoEvidenceRun, and one that is not waiting or gathering
// ErrEvidenceState. Any refusal changes nothing. at is when the capture was attached, and the time each run it ends not
// captured ends.
func (s *Store) AttachCapture(ctx context.Context, capture string, runs []string, at time.Time) ([]EvidenceRun, error) {
	var attached []EvidenceRun
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		ended, err := endedCapture(ctx, queries, capture)
		if err != nil {
			return err
		}
		attached = make([]EvidenceRun, 0, len(runs))
		for _, id := range runs {
			run, attachErr := attachRun(ctx, queries, ended, id, attachNotCaptured(ended), at)
			if attachErr != nil {
				return attachErr
			}
			attached = append(attached, run)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return attached, nil
}

// SettleCaptureBriefs settles, in one write, the briefs the ended capture was started for that are still waiting or
// gathering, and returns the runs it moved, as stored, in the order they were filed. A capture that captured is
// attached to each of them, as AttachCapture attaches it, so its asker need not outlive it. One that captured nothing
// (see attachNotCaptured) leaves a waiting brief to the next gatherer, and a gathering brief to the running gatherer
// that holds it or to another running capture that answers it. Any other gathering brief, whose gatherer ended while
// the capture ran, goes back to waiting for the next gatherer, unless an earlier capture of it ran the same argv under
// the same runner at the same commit and captured nothing too: the same command failed again, which made no progress,
// so the brief takes the capture instead and ends not captured with the capture's reason and that fact (see
// repeatedNotCaptured). A capture that is not ended is ErrEvidenceState, and one that does not exist ErrNoCapture. A
// capture settled again moves nothing.
func (s *Store) SettleCaptureBriefs(ctx context.Context, capture string, at time.Time) ([]EvidenceRun, error) {
	var moved []EvidenceRun
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		ended, err := endedCapture(ctx, queries, capture)
		if err != nil {
			return err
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
	if brief.State != RunGathering {
		return EvidenceRun{}, false, nil
	}
	answered, err := briefAnswered(ctx, queries, brief)
	if err != nil || answered {
		return EvidenceRun{}, false, err
	}
	repeated, err := repeatedNotCaptured(ctx, queries, capture, brief.ID)
	if err != nil {
		return EvidenceRun{}, false, err
	}
	if repeated != "" {
		run, attachErr := attachRun(ctx, queries, capture, brief.ID, repeated, at)
		return run, attachErr == nil, attachErr
	}
	if _, err = queries.ReleaseEvidenceBrief(ctx, brief.ID); err != nil {
		return EvidenceRun{}, false, fmt.Errorf("release brief %s: %w", brief.ID, err)
	}
	row, err := queries.GetEvidenceRun(ctx, brief.ID)
	if err != nil {
		return EvidenceRun{}, false, fmt.Errorf("get brief %s: %w", brief.ID, err)
	}
	run, err := evidenceRunOf(ctx, queries, row)
	return run, err == nil, err
}

// repeatedNotCaptured returns the reason the brief id ends not captured with when capture, which captured nothing,
// repeats an earlier ended capture of the brief that captured nothing too, for the same reason (notCapturedSign), and
// ran the same argv under the same runner at the same commit: the capture's reason, then the earlier capture and its
// reason. It is "" when no earlier capture of the brief is such a one, so the brief goes to the next gatherer: a
// capture of the same command that failed another way made progress.
func repeatedNotCaptured(ctx context.Context, queries *sqlcgen.Queries, capture Capture, id string) (string, error) {
	stored, err := queries.ListEndedCapturesOfBrief(ctx, id)
	if err != nil {
		return "", fmt.Errorf("list ended captures of brief %s: %w", id, err)
	}
	for _, row := range stored {
		if row.ID == capture.ID {
			continue
		}
		earlier, ofErr := captureOf(ctx, queries, row)
		if ofErr != nil {
			return "", ofErr
		}
		reason := attachNotCaptured(earlier)
		if reason == "" || earlier.Runner != capture.Runner || earlier.Commit != capture.Commit ||
			!slices.Equal(earlier.Argv, capture.Argv) || notCapturedSignOf(earlier) != notCapturedSignOf(capture) {
			continue
		}
		return fmt.Sprintf("%s; capture %s of the same command at the same commit captured nothing too (%s), so "+
			"orrery offers the brief to no more gatherers", attachNotCaptured(capture), earlier.ID, reason), nil
	}
	return "", nil
}

// notCapturedSign is what two captures that captured nothing are compared by, to tell whether the second failed as the
// first did: the exit, whether it timed out, and its reason (attachNotCaptured) as a backstop reads it. A reason of a
// capture that exited EnvironmentExit is read by the failure signature it carries (environmentSign), and any other
// reason with its numbers, ids and scratch paths taken out (failtext.Normalize).
type notCapturedSign struct {
	exit     int
	timedOut bool
	reason   string
}

// notCapturedSignOf returns the sign of capture, a capture that captured nothing.
func notCapturedSignOf(capture Capture) notCapturedSign {
	reason := attachNotCaptured(capture)
	if strings.HasPrefix(reason, NotCapturedEnvironment) {
		reason = NotCapturedEnvironment + "\n" + environmentSign(reason)
	} else {
		reason = failtext.Normalize(reason)
	}
	return notCapturedSign{exit: capture.Exit, timedOut: capture.TimedOut, reason: reason}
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
	running, err := queries.CountRunningCapturesOfBrief(ctx, brief.ID)
	if err != nil {
		return false, fmt.Errorf("count running captures of brief %s: %w", brief.ID, err)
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

// attachRun attaches the ended capture to the run with id, as AttachCapture describes, with notCaptured as the reason
// the run captured nothing, empty for a capture that captured, and returns the run as stored. A run that is not waiting
// or gathering is ErrEvidenceState, and an unknown run is ErrNoEvidenceRun.
func attachRun(
	ctx context.Context, queries *sqlcgen.Queries, capture Capture, id, notCaptured string, at time.Time,
) (EvidenceRun, error) {
	state, err := queries.GetEvidenceRunState(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return EvidenceRun{}, fmt.Errorf("evidence run %s: %w", id, ErrNoEvidenceRun)
	}
	if err != nil {
		return EvidenceRun{}, fmt.Errorf("read state of evidence run %s: %w", id, err)
	}
	if state != RunWaiting && state != RunGathering {
		return EvidenceRun{}, fmt.Errorf(
			"evidence run %s is %s, not waiting or gathering: %w",
			id,
			state,
			ErrEvidenceState,
		)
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

// attachNotCaptured returns the reason a run attached to capture captured nothing: the reason the capture's end gave
// it, which for one that exited EnvironmentExit holds the newest lines of its stderr (EnvironmentNotCaptured). A
// capture that stores no reason of its own was killed at its limit when it timed out, and failed in its environment
// when it exited EnvironmentExit. Any other such capture captured, so the reason is empty.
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
// run of the epic moves to gathering, held by step.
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

// takeBrief moves the waiting run id to gathering, held by step. The run must be waiting: a run that is not is
// ErrEvidenceState.
func takeBrief(ctx context.Context, queries *sqlcgen.Queries, id, step string) error {
	taken, err := queries.TakeEvidenceBrief(ctx, sqlcgen.TakeEvidenceBriefParams{Gatherer: step, ID: id})
	if err != nil {
		return fmt.Errorf("take brief %s: %w", id, err)
	}
	if taken != 1 {
		return fmt.Errorf("take brief %s: %w", id, ErrEvidenceState)
	}
	return nil
}

// EndEvidenceGatherer ends the running gatherer step of epic, which is step, at at, in one write. A brief step holds
// that a running capture was started for stays gathering, for SettleCaptureBriefs to settle once that capture ends.
// Each other brief step holds is settled as left says (see GathererLeft and leftReason): one it was given ends not
// captured when it left it done or crashed as an earlier gatherer given it did, so no judge starts for it, and any
// other goes back to waiting with no gatherer. Each brief step was given is recorded as given to it, with how it
// crashed. The briefs that went back to waiting are returned as stored. A step that is not the running gatherer of epic
// is ErrGathererNotRunning and changes nothing.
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

// endGathererBriefs ends the running gatherer step of epic within queries' write, settles the briefs it holds that no
// running capture answers as left says, records each brief it was given as given to it, and returns the ids of those
// that went back to waiting.
func endGathererBriefs(
	ctx context.Context, queries *sqlcgen.Queries, epic, step string, left GathererLeft, at time.Time,
) ([]string, error) {
	ended, err := queries.EndEvidenceGatherer(ctx, sqlcgen.EndEvidenceGathererParams{
		Ended: at.Unix(), Epic: epic, Step: step,
	})
	if err != nil {
		return nil, fmt.Errorf("end gatherer %s of epic %s: %w", step, epic, err)
	}
	if ended != 1 {
		return nil, fmt.Errorf("end gatherer %s of epic %s: %w", step, epic, ErrGathererNotRunning)
	}
	held, err := queries.ListUnansweredBriefsOfGatherer(ctx, step)
	if err != nil {
		return nil, fmt.Errorf("list briefs of gatherer %s: %w", step, err)
	}
	var waiting []string
	for _, run := range held {
		reason, reasonErr := leftReason(ctx, queries, step, run.ID, left)
		if reasonErr != nil {
			return nil, reasonErr
		}
		if reason != "" {
			if endErr := endBriefNotCaptured(ctx, queries, run.ID, reason, at); endErr != nil {
				return nil, endErr
			}
			continue
		}
		if _, releaseErr := queries.ReleaseEvidenceBrief(ctx, run.ID); releaseErr != nil {
			return nil, fmt.Errorf("release brief %s: %w", run.ID, releaseErr)
		}
		waiting = append(waiting, run.ID)
	}
	for _, id := range left.Given {
		if givenErr := queries.InsertEvidenceBriefGatherer(ctx, sqlcgen.InsertEvidenceBriefGathererParams{
			Run: id, Step: step, CrashEnd: left.Crash,
		}); givenErr != nil {
			return nil, fmt.Errorf("record brief %s given to gatherer %s: %w", id, step, givenErr)
		}
	}
	return waiting, nil
}

// leftReason returns the reason the brief id, which gatherer step held at its end, ends not captured with as left says,
// read in the caller's write, or "" when it goes back to waiting. A brief step was not given goes back. One it was
// given ends with left's Reason when step ended done. When step crashed, it ends when an earlier gatherer given that
// same brief crashed with the same end, the first such by gatherer number, with a reason that names both: the gatherers
// made no progress on it, so whoever reads the run decides what follows. It goes back otherwise, however many gatherers
// crashed holding it, so long as each crashed otherwise than every earlier one given it.
func leftReason(ctx context.Context, queries *sqlcgen.Queries, step, id string, left GathererLeft) (string, error) {
	switch {
	case !slices.Contains(left.Given, id):
		return "", nil
	case left.Reason != "":
		return left.Reason, nil
	case left.Crash == "":
		return "", nil
	}
	earlier, err := queries.GetEarlierBriefCrash(ctx, sqlcgen.GetEarlierBriefCrashParams{
		Run: id, CrashEnd: left.Crash, Step: step,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read the gatherers given brief %s: %w", id, err)
	}
	return fmt.Sprintf(
		"its gatherer %s ended %s holding it with no capture, as gatherer %s, given it before, crashed %s too, so "+
			"the gatherers made no progress on it", step, left.Ending, earlier, left.Crash,
	), nil
}

// endBriefNotCaptured ends the brief id as not captured with reason at at.
func endBriefNotCaptured(ctx context.Context, queries *sqlcgen.Queries, id, reason string, at time.Time) error {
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
	}
	if stored.Ended != 0 {
		gatherer.Ended = time.Unix(stored.Ended, 0)
	}
	return gatherer
}
