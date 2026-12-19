package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/joshsymonds/orrery/internal/failtext"
	"github.com/joshsymonds/orrery/internal/keylines"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// ErrNoNodeCheck is matched by the error NodeCheck returns for an id no check has.
var ErrNoNodeCheck = errors.New("no node check")

// EnvironmentExit is the exit status by which a gate, command or evidence capture says by convention that it failed in
// its environment, not on its judgement: its box went away, its run was killed, it found no slot, or, as
// cli.ExitNoGrant gives it, the command it wraps never got its grant. It is the gate's own word, read as information: a
// check that a triage judges is triaged with it like any other failure, and a capture or check that no triage judges
// runs again unless its run failed the same way as an earlier run of its part (EnvironmentRepeated).
const EnvironmentExit = 75

// EnvironmentExited reports whether a run that ended with exit, and timedOut, exited EnvironmentExit without timing out.
func EnvironmentExited(exit int, timedOut bool) bool {
	return exit == EnvironmentExit && !timedOut
}

// EnvironmentRepeated reports whether check, a check that exited EnvironmentExit without timing out, failed the same
// way as earlier, an ended run of the same part before it: earlier exited EnvironmentExit without timing out too, at
// the same revision, and what said how each failed reads the same (checkSign). Nothing changed between the two runs, so
// a rerun would show the same again. A caller compares check with each earlier run of its part, not only the one just
// before it, so a failure that comes back after another one is caught too.
func EnvironmentRepeated(check, earlier NodeCheck) bool {
	return EnvironmentExited(check.Exit, check.TimedOut) && check.NotRun == "" &&
		EnvironmentExited(earlier.Exit, earlier.TimedOut) && earlier.NotRun == "" &&
		earlier.State == NodeEnded && check.Revision == earlier.Revision && CheckSign(check) == CheckSign(earlier)
}

// CheckSign returns the signature of how check failed (failtext.Signature), read from its key lines, which hold the
// failure lines of its whole output, and the tails of its two streams. A tail that holds NodeOutputMax bytes was cut,
// so its first line, which the cut may have split, is not read.
func CheckSign(check NodeCheck) string {
	text := strings.Join(check.KeyLines, "\n") + "\n" + uncutTail(check.Stdout) + "\n" + uncutTail(check.Stderr)
	return failtext.Signature(text, check.Exit)
}

// uncutTail returns tail, the newest NodeOutputMax bytes of a stream, without its first line when it holds that many,
// since the cut may have split that line.
func uncutTail(tail string) string {
	if len(tail) < NodeOutputMax {
		return tail
	}
	_, rest, _ := strings.Cut(tail, "\n")
	return rest
}

// EnvironmentRepeatedRun is EnvironmentRepeated for two ended evidence runs of one item: run exited EnvironmentExit
// without timing out, and so did earlier, at the same revision, and the signatures their reasons carry are the same
// (EnvironmentNotCaptured).
func EnvironmentRepeatedRun(run, earlier EvidenceRun) bool {
	return EnvironmentExited(run.Exit, run.TimedOut) && EnvironmentExited(earlier.Exit, earlier.TimedOut) &&
		earlier.State == runEnded && run.Revision == earlier.Revision &&
		environmentSign(run.NotCaptured) == environmentSign(earlier.NotCaptured)
}

// NodeCheck is one holder run of a gate or command node, or of a test run an agent gate's return asks for: a check that
// runs under a holder, under the grant of its needs. ID is the id NodeWorkID derives for the check, or the id its step
// derives, Epic and Path the epic and node run it belongs to, and Revision the revision it runs at. Step is the step a
// test run belongs to, empty for any other check: a step's check runs in the step's workspace on the step's host, names
// no epic, so it is no row of any epic's, and its Path names the round of the step that asked for it. Argv and Limit
// are its command and its limit in seconds, and Needs the pools it draws slots from. State is running until the check
// ends, and Grant and Holder are the grant and holder it runs under. Created is the second it was added and Ended the
// second it ended, zero while it runs. Exit, TimedOut, NotRun, Stdout, Stderr and KeyLines are how it ended, and NotRun
// is the reason it did not run. Stdout and Stderr are the newest NodeOutputMax bytes of each stream, and KeyLines the
// key lines of the whole output, as keylines.Cap holds them. OnController runs the check on the controller's own host,
// and false runs it on the host its epic lives on. Cost is what the check's run measured, nil when it was not measured.
// Gate is the name of the gate the check runs, empty for a check that runs no gate, as a command does.
// Module is the Go module path of the repository the check ran in, read on its host once the check ended, and empty
// when that repository has no readable go.mod and while the check runs. Build is the build of the orreryd that ended the
// check, empty for a check ended with none and while the check runs. Stopped is the reason of the ruling that ended the
// check, empty when none did.
type NodeCheck struct {
	// Capture retries can share a timestamp. Keep their insertion order
	// even when NodeChecks returns the rows sorted by creation time and ID.
	captureOrdinal int64
	// MeasureBase is set only for an interpreter cost request. Sample is empty on the physical owner.
	MeasureBase                   bool
	Sample, SampleKey, SampleNote string
	ID, Epic, Step, Path          string
	Revision                      string
	Argv                          []string
	Limit                         int64
	Needs                         []EpicGateNeed
	State, Grant, Holder          string
	Exit                          int
	TimedOut                      bool
	NotRun, Stdout, Stderr        string
	KeyLines                      []string
	Created, Ended                time.Time
	OnController                  bool
	Cost                          *GateCost
	Gate                          string
	Module                        string
	Build                         string
	Stopped                       string
}

// NodeCheckEnd is how a running check ended: its exit, whether it timed out, the reason it did not run, its stdout and
// stderr, the key lines of its whole output, which keep the lines about where it ran and how it failed that its tails
// may have cut off, what its run measured, nil when it was not measured, the Go module path of its repository, empty
// when it has none, the build of the orreryd that ended it, empty when it is not known, and the reason of the ruling
// that ended it, empty when none did.
type NodeCheckEnd struct {
	Exit     int
	TimedOut bool
	NotRun   string
	Stdout   string
	Stderr   string
	KeyLines []string
	Cost     *GateCost
	Module   string
	Build    string
	Stopped  string
}

// AddNodeCheck stores check as a running check created at at, or, when check.NotRun is set, as a check ended at at for
// that reason. Argv and Needs are stored as JSON. Grant, holder, end and cost are set by SetNodeCheckGrant and
// EndNodeCheck, so check's values for them are not stored. A check whose id is stored already is left as it is, so a
// repeat changes nothing.
func (s *Store) AddNodeCheck(ctx context.Context, check NodeCheck, at time.Time) error {
	argv, err := encodeList(check.Argv)
	if err != nil {
		return fmt.Errorf("argv of node check %s: %w", check.ID, err)
	}
	needs, err := encodeList(check.Needs)
	if err != nil {
		return fmt.Errorf("needs of node check %s: %w", check.ID, err)
	}
	state, ended := NodeRunning, int64(0)
	if check.NotRun != "" {
		state, ended = NodeEnded, at.Unix()
	}
	return s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		queries := sqlcgen.New(db)
		inserted, insertErr := queries.InsertEpicNodeCheck(ctx, sqlcgen.InsertEpicNodeCheckParams{
			ID: check.ID, Epic: check.Epic, Step: check.Step, Path: check.Path, Revision: check.Revision, Argv: argv,
			LimitSeconds: check.Limit, Needs: needs, State: state, NotRun: check.NotRun,
			Created: at.Unix(), Ended: ended, OnController: boolInt(check.OnController), Gate: check.Gate,
		})
		if insertErr != nil {
			return fmt.Errorf("insert node check %s: %w", check.ID, insertErr)
		}
		if inserted == 0 {
			return nil
		}
		if linkErr := linkTaskCheck(ctx, db, check); linkErr != nil {
			return linkErr
		}
		return attachBaseline(ctx, db, check)
	})
}

// SetNodeCheckGrant records the pool grant and holder that the running check with id runs under, in one write. A
// check that is not running is left as it is.
func (s *Store) SetNodeCheckGrant(ctx context.Context, id, grant, holder string) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := queries.SetEpicNodeCheckGrant(ctx, sqlcgen.SetEpicNodeCheckGrantParams{
			GrantID: grant, Holder: holder, ID: id,
		}); err != nil {
			return fmt.Errorf("set grant of node check %s: %w", id, err)
		}
		return nil
	})
}

// EndNodeCheck ends the running check with id at the second at, with end, in one write. Stdout and stderr are cut to
// their newest NodeOutputMax bytes, and the key lines are held to the caps keylines.Cap gives and stored as JSON. Cost
// is stored with them, NULL when nil, and so are end's module, build and stopped reason. A check that is not running is
// left as it is, so a repeat changes nothing.
func (s *Store) EndNodeCheck(ctx context.Context, id string, end NodeCheckEnd, at time.Time) error {
	lines, err := encodeList(keylines.Cap(end.KeyLines))
	if err != nil {
		return fmt.Errorf("key lines of node check %s: %w", id, err)
	}
	cpuUsec, peakBytes := costColumns(end.Cost)
	return s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		queries := sqlcgen.New(db)
		if endErr := queries.EndEpicNodeCheck(ctx, sqlcgen.EndEpicNodeCheckParams{
			Exit:     int64(end.Exit),
			TimedOut: boolInt(end.TimedOut),
			NotRun:   end.NotRun,
			Stdout: tailBytes(
				displayText(end.Stdout),
				NodeOutputMax,
			),
			Stderr:    tailBytes(displayText(end.Stderr), NodeOutputMax),
			KeyLines:  lines,
			CpuUsec:   cpuUsec,
			PeakBytes: peakBytes,
			Module:    end.Module,
			Build:     end.Build,
			Stopped:   end.Stopped,
			Ended:     at.Unix(),
			ID:        id,
		}); endErr != nil {
			return fmt.Errorf("end node check %s: %w", id, endErr)
		}
		return finishBaseline(ctx, db, id)
	})
}

// NodeCheck returns the stored check with id. It returns an error matching ErrNoNodeCheck when no check has that id.
func (s *Store) NodeCheck(ctx context.Context, id string) (NodeCheck, error) {
	stored, err := sqlcgen.New(s.read).GetEpicNodeCheck(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return NodeCheck{}, fmt.Errorf("node check %s: %w", id, ErrNoNodeCheck)
	}
	if err != nil {
		return NodeCheck{}, fmt.Errorf("get node check %s: %w", id, err)
	}
	return nodeCheckOf(stored)
}

// NodeChecks returns the checks of epic ordered by created, then id.
func (s *Store) NodeChecks(ctx context.Context, epic string) ([]NodeCheck, error) {
	return readNodeChecks(ctx, sqlcgen.New(s.read), epic)
}

// StepNodeChecks returns the checks of the step with id, the test runs its agent gate's returns asked for, ordered by
// created, then id. An empty id has none.
func (s *Store) StepNodeChecks(ctx context.Context, step string) ([]NodeCheck, error) {
	stored, err := sqlcgen.New(s.read).ListStepNodeChecks(ctx, step)
	if err != nil {
		return nil, fmt.Errorf("list node checks of step %s: %w", step, err)
	}
	return convertInOrder(stored, nodeCheckOf)
}

// OpenNodeChecks returns the running checks of every epic ordered by created, then id.
func (s *Store) OpenNodeChecks(ctx context.Context) ([]NodeCheck, error) {
	stored, err := sqlcgen.New(s.read).ListOpenEpicNodeChecks(ctx)
	if err != nil {
		return nil, fmt.Errorf("list open node checks: %w", err)
	}
	return convertInOrder(stored, nodeCheckOf)
}

// readNodeChecks returns the checks of epic as queries read them, ordered by created, then id.
func readNodeChecks(ctx context.Context, queries *sqlcgen.Queries, epic string) ([]NodeCheck, error) {
	stored, err := queries.ListEpicNodeChecks(ctx, epic)
	if err != nil {
		return nil, fmt.Errorf("list node checks of epic %s: %w", epic, err)
	}
	return convertInOrder(stored, nodeCheckOf)
}

// nodeCheckOf returns the check a stored row holds, its argv, needs and key lines decoded, and its module as stored. Ended
// is zero while the check runs.
func nodeCheckOf(stored sqlcgen.EpicNodeCheck) (NodeCheck, error) {
	argv, err := decodeList[string](stored.Argv)
	if err != nil {
		return NodeCheck{}, fmt.Errorf("argv of node check %s: %w", stored.ID, err)
	}
	needs, err := decodeList[EpicGateNeed](stored.Needs)
	if err != nil {
		return NodeCheck{}, fmt.Errorf("needs of node check %s: %w", stored.ID, err)
	}
	lines, err := decodeList[string](stored.KeyLines)
	if err != nil {
		return NodeCheck{}, fmt.Errorf("key lines of node check %s: %w", stored.ID, err)
	}
	check := NodeCheck{
		Sample: stored.Sample, SampleKey: stored.SampleKey, SampleNote: stored.SampleNote,
		ID: stored.ID, Epic: stored.Epic, Step: stored.Step, Path: stored.Path, Revision: stored.Revision, Argv: argv,
		Limit: stored.LimitSeconds, Needs: needs, State: stored.State, Grant: stored.GrantID, Holder: stored.Holder,
		Exit: int(stored.Exit), TimedOut: stored.TimedOut != 0, NotRun: stored.NotRun, Stdout: stored.Stdout,
		Stderr: stored.Stderr, KeyLines: lines, Created: time.Unix(stored.Created, 0),
		OnController: stored.OnController != 0, Cost: costOf(stored.CpuUsec, stored.PeakBytes), Gate: stored.Gate,
		Module: stored.Module, Build: stored.Build, Stopped: stored.Stopped,
	}
	if stored.Ended != 0 {
		check.Ended = time.Unix(stored.Ended, 0)
	}
	if strings.Contains(stored.Path, "/ordinary/") {
		check.captureOrdinal = stored.SourceOrdinal
	}
	return check, nil
}

// StoppedLine returns the line that says a ruling ended the check and why, which a prompt shows in place of the check's
// output: "Stopped by a ruling: <Stopped>.", followed by " No output was kept." when the check kept no stdout, stderr or
// key lines. It is empty for a check no ruling ended.
func (c NodeCheck) StoppedLine() string {
	if c.Stopped == "" {
		return ""
	}
	line := "Stopped by a ruling: " + c.Stopped + "."
	if c.Stdout == "" && c.Stderr == "" && len(c.KeyLines) == 0 {
		line += " No output was kept."
	}
	return line
}

// tailBytes returns the newest limit bytes of text. When that cut falls inside a UTF-8 rune, the tail starts at the
// next rune start, so it is shorter than limit by up to the rune's remaining bytes.
func tailBytes(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	cut := len(text) - limit
	for cut < len(text) && !utf8.RuneStart(text[cut]) {
		cut++
	}
	return text[cut:]
}
