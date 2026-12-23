package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// ErrNoStep reports that no step has the id asked for.
var ErrNoStep = errors.New("no step")

// The stages a step's loop is in. StepAdd starts a step in StepStageTurn, and StepLoop stores the stage it names.
const (
	StepStageTurn    = "turn"
	StepStageChecks  = "checks"
	StepStageHeld    = "held"
	StepStageLimited = "limited"
)

// StepCheck is one check a step's return ran, in the round it ran in.
type StepCheck struct {
	Round  int    `json:"round"`
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
	// Revision is the full Git HEAD at a successful head check. Detail is for display only.
	Revision string `json:"revision,omitempty"`
	Stdout   string `json:"stdout,omitempty"`
	Stderr   string `json:"stderr,omitempty"`
}

// StepLoopFailure is one round a step's loop sent back for its failed checks: the round's number, its repeat key, which
// each later failed round is compared with, and the lines the key was made of.
type StepLoopFailure struct {
	Round int      `json:"round"`
	Key   string   `json:"key"`
	Lines []string `json:"lines,omitempty"`
}

// PromptSection is one section of a step's prompt and the bytes it takes up.
type PromptSection struct {
	Name  string `json:"name"`
	Bytes int64  `json:"bytes"`
}

// StepAdd inserts a step row, started now. The row is never pruned. Agents is the JSON object of the inline agent
// definitions the step is started with, empty when it has none. Caller is the session or pane that started the step. It
// resolves to its sessions row in the same write as the step's row, and the row stores that row's id, or "" when no row
// resolves. Purpose is what the step is for, stored as given; empty until SetStepPurpose stores one. Role is the role the
// step's prompt was built for, PromptBytes the bytes of the prompt the provider was sent, and PromptSections the sections
// of that prompt that were largest, as given.
type StepAdd struct {
	ID           string
	Agent        string
	Agents       string
	Prompt       string
	Schema       string
	Workspace    string
	Revision     string
	Worktree     string
	CheckoutHead string
	CheckoutHash string
	DoneValue    string
	ReadOnly     bool
	Scratch      bool
	Owned        []string
	Unowned      bool
	Purpose      string
	Caller       Caller
	// Host is the host the step's work lives on.
	Host           string
	Role           string
	PromptBytes    int64
	PromptSections []PromptSection
}

// StepLines is a step's line counts: whether a done return of an owned writing step was counted, and that count's
// files, added and removed lines. An uncounted step holds zeros.
type StepLines struct {
	Counted bool
	Files   int64
	Added   int64
	Removed int64
}

// StepReturn sets a step's latest result and appends its checks to the ones already recorded. It also sets its loop
// seq to the newest event seq of its session, in the same write. A non-nil Lines sets the step's line counts in that
// write too, and a nil Lines leaves them as they are. An uncounted Lines stores zeros.
type StepReturn struct {
	ID     string
	Result string
	Checks []StepCheck
	Lines  *StepLines
}

// StepEnd sets a step's end, status, reason and fault, and its ended time now. Fault is one of the StepFault values for
// a failed end the engine knows the cause of, and "" for any other end.
type StepEnd struct {
	ID     string
	End    string
	Status string
	Reason string
	Fault  string
}

// The faults a step that ended failed names when the engine knows what kept it from its work, which is no failure of
// the work: StepFaultStart for a step whose session did not start once its row was stored, StepFaultContinue for one
// whose next prompt could not be sent, StepFaultTree for a writing step whose failed round could not be compared with the
// rounds before it, because the tree its checkout's HEAD holds could not be read, and StepFaultPrompt for a step whose
// prompt the provider refused as too long. A failed end with any other cause names none.
const (
	StepFaultStart    = "start"
	StepFaultContinue = "continue"
	StepFaultTree     = "tree"
	StepFaultPrompt   = "prompt"
)

// StepLoop sets a step's loop state: its round, the rounds its loop sent back for failed checks since the last round
// that passed its checks or the owner's last words to the step, each with its repeat key (Failures, oldest first, none
// when no such round stands), the owner's text the next turn end is continued with, whether the owner holds it, and its
// usage-limit hold: whether it is limited, the kind of limit and the time it resets, zero when the reset is unknown. It
// also sets the stage the step's loop is in and the time that stage started, zero when the start is unknown. It sets
// every loop column, so a field left at its zero value is stored as zero. A limit with a known reset also stores
// the step's due row in the same write, unless the step has ended or already has a due row for that reset or a later
// one.
type StepLoop struct {
	ID          string
	Round       int
	Failures    []StepLoopFailure
	OwnerNudge  string
	Held        bool
	Limited     bool
	LimitKind   string
	LimitResets time.Time
	Stage       string
	StageFrom   time.Time
}

// StepTurnEnd is the turn a step's session last ended after its last prompt. Seq is the turn end's event seq, IsError
// whether the turn ended in error, Output the session's turn output, and Returned whether the turn ended at or before
// the step's latest return. Awaited is set while the session's awaited flag is: a background task that runs a model was
// listed when the session was last recorded, so the turn end is a return only when its output is the step's done value.
// TerminalReason is the terminal reason the turn end stored and Result the result text it stored, each "" when the turn
// end stored none.
type StepTurnEnd struct {
	Seq            int64
	IsError        bool
	Output         string
	Returned       bool
	Awaited        bool
	TerminalReason string
	Result         string
}

// StepRow is a step row. Ended is zero while End is empty, LoopLimitResets is zero when the limit's reset is unknown,
// and LoopStageFrom is zero when the stage was stored with no start. Caller is the id of the sessions row that started
// the step, "" when none resolved. Lines is the step's line counts, zero when no count was taken. Fault is the StepFault
// value its failed end names, "" for none. Role, PromptBytes and PromptSections are as StepAdd stored them. Harness and
// Model come from the step's session, empty when it has none.
type StepRow struct {
	Harness         string
	Model           string
	ID              string
	Agent           string
	Agents          string
	Prompt          string
	Schema          string
	Workspace       string
	Revision        string
	Worktree        string
	CheckoutHead    string
	CheckoutHash    string
	DoneValue       string
	ReadOnly        bool
	Scratch         bool
	Owned           []string
	Unowned         bool
	Started         time.Time
	Checks          []StepCheck
	Result          string
	Status          string
	End             string
	Reason          string
	Fault           string
	Ended           time.Time
	Purpose         string
	LoopRound       int
	LoopFailures    []StepLoopFailure
	LoopOwnerNudge  string
	LoopHeld        bool
	LoopSeq         int64
	LoopLimited     bool
	LoopLimitKind   string
	LoopLimitResets time.Time
	LoopStage       string
	LoopStageFrom   time.Time
	Caller          string
	Lines           StepLines
	Host            string
	Role            string
	PromptBytes     int64
	PromptSections  []PromptSection
}

// CheckedHead returns the revision the head check of the latest round verified, or "" when that round has no single
// successful head check or any failed one. A read-only step has none.
func (row StepRow) CheckedHead() string {
	if row.ReadOnly || row.LoopRound < 1 {
		return ""
	}
	var revision string
	for _, check := range row.Checks {
		if check.Round != row.LoopRound {
			continue
		}
		if !check.OK {
			return ""
		}
		if check.Name == "head" {
			if revision != "" || check.Revision == "" {
				return ""
			}
			revision = check.Revision
		}
	}
	return revision
}

// ReadOnlyFilesystem reports whether the harness must prevent writes. Scratch
// steps publish no changes but run commands that write in a disposable checkout.
func (row StepRow) ReadOnlyFilesystem() bool {
	return row.ReadOnly && !row.Scratch
}

func (op StepAdd) applyEngine(ctx context.Context, queries *sqlcgen.Queries, now time.Time) error {
	owned, err := json.Marshal(op.Owned)
	if err != nil {
		return fmt.Errorf("encode owned paths of step %s: %w", op.ID, err)
	}
	promptSections, err := encodePromptSections(op.PromptSections)
	if err != nil {
		return fmt.Errorf("encode prompt sections of step %s: %w", op.ID, err)
	}
	caller, err := resolveCaller(ctx, queries, op.Caller)
	if err != nil {
		return fmt.Errorf("resolve caller of step %s: %w", op.ID, err)
	}
	if err = queries.InsertStep(ctx, sqlcgen.InsertStepParams{
		ID: op.ID, Agent: op.Agent, Prompt: op.Prompt, OutputSchema: op.Schema, Workspace: op.Workspace,
		Revision: op.Revision, Worktree: op.Worktree, CheckoutHead: op.CheckoutHead, CheckoutHash: op.CheckoutHash,
		DoneValue: op.DoneValue, ReadOnly: op.ReadOnly, Scratch: op.Scratch,
		Owned: string(owned), Unowned: boolInt(op.Unowned), Started: now.Unix(),
		LoopStage: StepStageTurn, LoopStageFrom: now.Unix(), Agents: op.Agents, Caller: caller, Host: op.Host,
		Purpose: op.Purpose, Role: op.Role, PromptBytes: op.PromptBytes, PromptSections: promptSections,
	}); err != nil {
		return fmt.Errorf("insert step %s: %w", op.ID, err)
	}
	// A step whose caller resolves to a sessions row is work that row's session waits on. Its pending row is written in
	// this write, so the step's row and its pending row commit or roll back together.
	if caller != "" {
		return BeginWork(ctx, queries, PendingWork{
			Session: caller, Kind: stepWorkKind, Work: op.ID, Event: stepEventPrefix + op.ID, Started: now,
		})
	}
	return nil
}

// stepWorkKind is the kind of pending work a step is: the work of a step whose caller waits on it until the step ends.
const stepWorkKind = "step"

func (op StepReturn) applyEngine(ctx context.Context, queries *sqlcgen.Queries, _ time.Time) error {
	row, err := requireStep(ctx, queries, op.ID)
	if err != nil {
		return err
	}
	checks, err := decodeStepChecks(row.Checks)
	if err != nil {
		return fmt.Errorf("decode checks of step %s: %w", op.ID, err)
	}
	checks = append(checks, op.Checks...)
	encoded, err := json.Marshal(checks)
	if err != nil {
		return fmt.Errorf("encode checks of step %s: %w", op.ID, err)
	}
	if err = queries.UpdateStepReturn(ctx, sqlcgen.UpdateStepReturnParams{
		Result: op.Result, Checks: string(encoded), ID: op.ID,
	}); err != nil {
		return fmt.Errorf("update return of step %s: %w", op.ID, err)
	}
	if op.Lines == nil {
		return nil
	}
	lines := *op.Lines
	if !lines.Counted {
		lines = StepLines{}
	}
	if err = queries.UpdateStepLines(ctx, sqlcgen.UpdateStepLinesParams{
		LinesCounted: boolInt(lines.Counted), LinesFiles: lines.Files, LinesAdded: lines.Added,
		LinesRemoved: lines.Removed, ID: op.ID,
	}); err != nil {
		return fmt.Errorf("update lines of step %s: %w", op.ID, err)
	}
	return nil
}

func (op StepLoop) applyEngine(ctx context.Context, queries *sqlcgen.Queries, now time.Time) error {
	row, err := requireStep(ctx, queries, op.ID)
	if err != nil {
		return err
	}
	var resets, stageFrom int64
	if !op.LimitResets.IsZero() {
		resets = op.LimitResets.Unix()
	}
	if !op.StageFrom.IsZero() {
		stageFrom = op.StageFrom.Unix()
	}
	failures, err := encodeLoopFailures(op.Failures)
	if err != nil {
		return fmt.Errorf("encode loop failures of step %s: %w", op.ID, err)
	}
	if err = queries.UpdateStepLoop(ctx, sqlcgen.UpdateStepLoopParams{
		LoopRound: int64(op.Round), LoopFailures: failures, LoopOwnerNudge: op.OwnerNudge, LoopHeld: op.Held,
		LoopLimited: op.Limited, LoopLimitKind: op.LimitKind, LoopLimitResets: resets,
		LoopStage: op.Stage, LoopStageFrom: stageFrom, ID: op.ID,
	}); err != nil {
		return fmt.Errorf("update loop of step %s: %w", op.ID, err)
	}
	// A round past the stored one is a turn end the step made past its limit, so a blind resume of its probe rows made
	// progress, and the next limit starts a chain of its own.
	if op.Round > int(row.LoopRound) {
		if clearErr := clearProbeBlind(ctx, queries, dueKindStep, op.ID); clearErr != nil {
			return clearErr
		}
	}
	// StepEnd closed the due rows of an ended step, so a limit that arrives after the end stores none. A limit with no
	// known reset stores a probe row, which a limit reading or the backoff resumes.
	switch {
	case !op.Limited || row.EndValue != "":
		return nil
	case op.LimitResets.IsZero():
		return insertProbeDueResume(ctx, queries, dueKindStep, op.ID, now)
	}
	return insertDueResume(ctx, queries, dueKindStep, op.ID, op.LimitResets.Unix())
}

func (op StepEnd) applyEngine(ctx context.Context, queries *sqlcgen.Queries, now time.Time) error {
	row, err := requireStep(ctx, queries, op.ID)
	if err != nil {
		return err
	}
	if err = queries.UpdateStepEnd(ctx, sqlcgen.UpdateStepEndParams{
		EndValue: op.End, Status: op.Status, Reason: op.Reason, Fault: op.Fault, Ended: now.Unix(), ID: op.ID,
	}); err != nil {
		return fmt.Errorf("update end of step %s: %w", op.ID, err)
	}
	// A step with a caller has a pending row that ends with the step, in this write. EndWork keeps the first end.
	if row.Caller != "" {
		if workErr := EndWork(ctx, queries, stepWorkKind, op.ID, now); workErr != nil {
			return workErr
		}
	}
	return StepDueResumesClosed{ID: op.ID}.applyEngine(ctx, queries, now)
}

// Step returns the step row with id. It returns an error matching ErrNoStep when no step has that id.
func (s *Store) Step(ctx context.Context, id string) (StepRow, error) {
	row, err := sqlcgen.New(s.read).GetStep(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return StepRow{}, fmt.Errorf("step %s: %w", id, ErrNoStep)
	}
	if err != nil {
		return StepRow{}, fmt.Errorf("get step %s: %w", id, err)
	}
	return toStepRow(row)
}

// SetStepPurpose stores purpose as the purpose of step id when the stored purpose is empty, and leaves a stored purpose
// as it is, so a purpose is written once. An unknown step is ErrNoStep.
func (s *Store) SetStepPurpose(ctx context.Context, id, purpose string) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if _, err := requireStep(ctx, queries, id); err != nil {
			return err
		}
		if err := queries.SetStepPurpose(ctx, sqlcgen.SetStepPurposeParams{Purpose: purpose, ID: id}); err != nil {
			return fmt.Errorf("set purpose of step %s: %w", id, err)
		}
		return nil
	})
}

// StepTurn returns the last turn end of the step id's session that was stored after the session's last prompt, with
// its output, whether it is at or before the step's latest return, and whether the session's awaited flag is set.
// It returns false, and no error, when there is no such turn end, so the turn the last prompt started is still running.
func (s *Store) StepTurn(ctx context.Context, id string) (StepTurnEnd, bool, error) {
	row, err := sqlcgen.New(s.read).GetStepTurnEnd(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return StepTurnEnd{}, false, nil
	}
	if err != nil {
		return StepTurnEnd{}, false, fmt.Errorf("read turn end of step %s: %w", id, err)
	}
	return StepTurnEnd{
		Seq: row.Seq, IsError: row.IsError != 0, Output: row.TurnOutput, Returned: row.Seq <= row.LoopSeq,
		Awaited: row.Awaited, TerminalReason: row.TerminalReason, Result: row.TurnResult,
	}, true, nil
}

// OpenSteps returns every step row with no end, ordered by id.
func (s *Store) OpenSteps(ctx context.Context) ([]StepRow, error) {
	rows, err := sqlcgen.New(s.read).ListOpenSteps(ctx)
	if err != nil {
		return nil, fmt.Errorf("list open steps: %w", err)
	}
	return toStepRows(rows)
}

// requireStep returns the step row with id, or an error matching ErrNoStep when there is none.
func requireStep(ctx context.Context, queries *sqlcgen.Queries, id string) (sqlcgen.StepDetail, error) {
	row, err := queries.GetStep(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return sqlcgen.StepDetail{}, fmt.Errorf("step %s: %w", id, ErrNoStep)
	}
	if err != nil {
		return sqlcgen.StepDetail{}, fmt.Errorf("read step %s: %w", id, err)
	}
	return row, nil
}

func toStepRows(rows []sqlcgen.StepDetail) ([]StepRow, error) {
	out := make([]StepRow, 0, len(rows))
	for _, row := range rows {
		step, err := toStepRow(row)
		if err != nil {
			return nil, err
		}
		out = append(out, step)
	}
	return out, nil
}

func toStepRow(row sqlcgen.StepDetail) (StepRow, error) {
	owned, err := decodeStrings(row.Owned)
	if err != nil {
		return StepRow{}, fmt.Errorf("decode owned paths of step %s: %w", row.ID, err)
	}
	checks, err := decodeStepChecks(row.Checks)
	if err != nil {
		return StepRow{}, fmt.Errorf("decode checks of step %s: %w", row.ID, err)
	}
	failures, err := decodeLoopFailures(row.LoopFailures)
	if err != nil {
		return StepRow{}, fmt.Errorf("decode loop failures of step %s: %w", row.ID, err)
	}
	promptSections, err := decodePromptSections(row.PromptSections)
	if err != nil {
		return StepRow{}, fmt.Errorf("decode prompt sections of step %s: %w", row.ID, err)
	}
	var ended time.Time
	if row.EndValue != "" {
		ended = time.Unix(row.Ended, 0)
	}
	return StepRow{
		Harness:         row.Harness,
		Model:           row.Model,
		ID:              row.ID,
		Agent:           row.Agent,
		Agents:          row.Agents,
		Prompt:          row.Prompt,
		Schema:          row.OutputSchema,
		Workspace:       row.Workspace,
		Revision:        row.Revision,
		Worktree:        row.Worktree,
		CheckoutHead:    row.CheckoutHead,
		CheckoutHash:    row.CheckoutHash,
		DoneValue:       row.DoneValue,
		ReadOnly:        row.ReadOnly,
		Scratch:         row.Scratch,
		Owned:           owned,
		Unowned:         row.Unowned != 0,
		Started:         time.Unix(row.Started, 0),
		Checks:          checks,
		Result:          row.Result,
		Status:          row.Status,
		End:             row.EndValue,
		Reason:          row.Reason,
		Fault:           row.Fault,
		Ended:           ended,
		Purpose:         row.Purpose,
		LoopRound:       int(row.LoopRound),
		LoopFailures:    failures,
		LoopOwnerNudge:  row.LoopOwnerNudge,
		LoopHeld:        row.LoopHeld,
		LoopSeq:         row.LoopSeq,
		LoopLimited:     row.LoopLimited,
		LoopLimitKind:   row.LoopLimitKind,
		LoopLimitResets: unixTime(row.LoopLimitResets),
		LoopStage:       row.LoopStage,
		LoopStageFrom:   unixTime(row.LoopStageFrom),
		Caller:          row.Caller,
		Host:            row.Host,
		Lines: StepLines{
			Counted: row.LinesCounted != 0, Files: row.LinesFiles, Added: row.LinesAdded, Removed: row.LinesRemoved,
		},
		Role: row.Role, PromptBytes: row.PromptBytes, PromptSections: promptSections,
	}, nil
}

// unixTime returns the time sec seconds after the Unix epoch, and the zero time when sec is 0, which a column stores for
// no time.
func unixTime(sec int64) time.Time {
	if sec == 0 {
		return time.Time{}
	}
	return time.Unix(sec, 0)
}

func decodeStrings(raw string) ([]string, error) {
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, fmt.Errorf("decode string list: %w", err)
	}
	return out, nil
}

func decodeStepChecks(raw string) ([]StepCheck, error) {
	var out []StepCheck
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, fmt.Errorf("decode step checks: %w", err)
	}
	return out, nil
}

// encodeLoopFailures returns failures as steps.loop_failures holds them: a JSON list, [] for none.
func encodeLoopFailures(failures []StepLoopFailure) (string, error) {
	if len(failures) == 0 {
		return "[]", nil
	}
	raw, err := json.Marshal(failures)
	if err != nil {
		return "", fmt.Errorf("encode loop failures: %w", err)
	}
	return string(raw), nil
}

// encodePromptSections returns sections as steps.prompt_sections holds them: a JSON list, [] for none.
func encodePromptSections(sections []PromptSection) (string, error) {
	if len(sections) == 0 {
		return "[]", nil
	}
	raw, err := json.Marshal(sections)
	if err != nil {
		return "", fmt.Errorf("encode prompt sections: %w", err)
	}
	return string(raw), nil
}

// decodePromptSections returns the sections steps.prompt_sections holds, nil for none.
func decodePromptSections(raw string) ([]PromptSection, error) {
	var out []PromptSection
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, fmt.Errorf("decode prompt sections: %w", err)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// decodeLoopFailures returns the rounds steps.loop_failures holds, nil for none.
func decodeLoopFailures(raw string) ([]StepLoopFailure, error) {
	var out []StepLoopFailure
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, fmt.Errorf("decode loop failures: %w", err)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}
