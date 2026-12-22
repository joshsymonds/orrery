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
	StepStageGate    = "gate"
	StepStageJudge   = "judge"
	StepStageHeld    = "held"
	StepStageLimited = "limited"
)

// StepCheck is one check a step's return ran, in the round it ran in. Cost is what a gate check's run measured, nil
// when it was not measured, and a stored check without the cost key reads as not measured.
type StepCheck struct {
	Round  int    `json:"round"`
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
	// Revision is the full Git HEAD at a successful head check. Detail is for display only.
	Revision string `json:"revision,omitempty"`
	Stdout   string `json:"stdout,omitempty"`
	Stderr   string `json:"stderr,omitempty"`
	// Log is the file a failed gate check's output was kept in, under the gate state directory. Any other check has none.
	Log  string    `json:"log,omitempty"`
	Cost *GateCost `json:"cost,omitempty"`
	// KeyLines are the key lines of a gate check's whole output, as keylines.Cap holds them, which its tails may have cut.
	// A check stored before they were kept has none.
	KeyLines []string `json:"keyLines,omitempty"`
}

// StepLoopFailure is one round a step's loop sent back for its failed checks: the round's number, its repeat key, which
// each later failed round is compared with, and the lines the key was made of, which the step's monitor is shown.
type StepLoopFailure struct {
	Round int      `json:"round"`
	Key   string   `json:"key"`
	Lines []string `json:"lines,omitempty"`
}

// StepVerdict is one Haiku verdict on a step: a monitor call on a trip, or a judge call on a done return. Verdict is
// empty when the call failed, and Error then says why. At is the unix second the verdict was recorded.
type StepVerdict struct {
	At      int64  `json:"at"`
	Kind    string `json:"kind"`
	Trip    string `json:"trip"`
	Round   int    `json:"round"`
	Verdict string `json:"verdict"`
	Detail  string `json:"detail"`
	Error   string `json:"error"`
	Action  string `json:"action"`
}

// StepNeed is one pool hold a gate needs: Count members of Pool.
type StepNeed struct {
	Pool  string `json:"pool"`
	Count int    `json:"count"`
}

// PromptSection is one section of a step's prompt and the bytes it takes up.
type PromptSection struct {
	Name  string `json:"name"`
	Bytes int64  `json:"bytes"`
}

// StepAdd inserts a step row, started now. The row is never pruned. Epic and Task are optional labels; a step with
// an empty Epic is never listed by LabelledSteps. Gate and GateLimit are the resolved argv and limit of the gate the
// step runs; GateName, GateSource and GateNeeds say which named gate that was, where it was declared and what it held.
// Agents is the JSON object of the inline agent definitions the step is started with, empty when it has none. Caller is
// the session or pane that started the step. It resolves to its sessions row in the same write as the step's row, and
// the row stores that row's id, or "" when no row resolves. Purpose is what the step is for, stored as given; empty
// until SetStepPurpose stores one. Unjudged is whether the step's done return ends done with no judge call. TriageGate is
// whether each failed gate of the step's done returns is asked of the triage before its round is sent back. Role is the
// role the step's prompt was built for, PromptBytes the bytes of the prompt Claude was sent, and PromptSections the
// sections of that prompt that were largest, as given.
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
	Unjudged     bool
	TriageGate   bool
	Gate         []string
	GateName     string
	GateSource   string
	GateNeeds    []StepNeed
	GateLimit    time.Duration
	ModelLimit   time.Duration
	Epic         string
	Task         string
	Purpose      string
	Caller       EpicCaller
	// Delegated keeps the host on which the Engineer commissioned the
	// contribution. Its inherited Change label controls admission.
	Delegated bool
	// Host is the host the step's work lives on.
	Host           string
	Role           string
	PromptBytes    int64
	PromptSections []PromptSection
}

// StepWatch appends Verdict to a step's verdicts, stamped with the write time, and sets its doing line to Doing when
// Doing is not empty.
type StepWatch struct {
	ID      string
	Verdict StepVerdict
	Doing   string
	// WakeID and Wake, when Wake is set, add the trigger WakeID with the cause Wake to the step's epic in the same write,
	// once: a repeat of the write under the same WakeID adds nothing. A step with no epic and a caller stores the wake
	// for its caller instead, once in the same way (see CallerWakes). A step with neither stores none.
	WakeID string
	Wake   string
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
// seq to the newest event seq of its session and clears its gate, in the same write. A non-nil Lines sets the step's
// line counts in that write too, and a nil Lines leaves them as they are. An uncounted Lines stores zeros.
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
// whose next prompt could not be sent, StepFaultGrant for one whose gate's pool grant ended before or while the gate
// ran, and StepFaultTree for a writing step whose failed round could not be compared with the rounds before it, because
// the tree its checkout's HEAD holds could not be read, and StepFaultPrompt for a step whose prompt Claude refused as too
// long. A failed end with any other cause names none.
const (
	StepFaultStart    = "start"
	StepFaultContinue = "continue"
	StepFaultGrant    = "grant"
	StepFaultTree     = "tree"
	StepFaultPrompt   = "prompt"
)

// StepLoop sets a step's loop state: its round, the rounds its loop sent back for failed checks since the last round
// that passed its checks or the owner's last words to the step, each with its repeat key (Failures, oldest first, none
// when no such round stands), the nudge texts the next turn end is continued with, whether a watchdog nudge is open (it
// landed, and no monitor verdict since has carried the step on), whether it is held, the keys of the done returns its
// judge found unmet (Judged, oldest first: a writing step's trees, a gatherer's reason keys, an empty key for any other
// read-only step), and its usage-limit hold:
// whether it is limited, the kind of limit and the time it resets, zero when the reset is unknown, and the time an
// agent gate step's limit counts from after a resume from a usage limit or its test runs, zero when it counts from the
// step's start. It
// also sets the stage the step's loop is in and the time that stage started, zero when the start is unknown. Escalated
// is the watch evidence a step held by an escalation keeps, "" when the step is not held by one. It sets
// every loop column, so a field left at its zero value is stored as zero. A limit with a known reset also stores
// the step's due row in the same write, unless the step has ended or already has a due row for that reset or a later
// one.
type StepLoop struct {
	ID          string
	Round       int
	Failures    []StepLoopFailure
	Nudge       string
	OwnerNudge  string
	Nudged      bool
	Held        bool
	Judged      []string
	Limited     bool
	LimitKind   string
	LimitResets time.Time
	GateFrom    time.Time
	Stage       string
	StageFrom   time.Time
	Escalated   string
}

// StepGate sets a step's gate: the grant it holds, its holder and the round it holds in. An empty Holder clears all
// three.
type StepGate struct {
	ID     string
	Grant  string
	Holder string
	Round  int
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

// StepBlock is a finished block a step's session stored, with when it was stored. Block holds the block as it was
// stored, cut to EngineTextCap, and its ID is the step's id.
type StepBlock struct {
	At    time.Time
	Block EngineBlock
}

// ChangePauseReason identifies an already applied Change pause on a stopped
// step. Other stopped steps still require the build to pause the Change.
const ChangePauseReason = "stopped by Change pause"

// StepRow is a step row. Ended is zero while End is empty, LoopLimitResets is zero when the limit's reset is unknown,
// LoopGateFrom is zero unless an agent gate step was resumed from a usage limit or ran test runs, and LoopStageFrom is
// zero when the stage was stored with no start. Caller is the id of the sessions row that started the step, "" when
// none resolved. Lines is the step's line counts, zero when no count was taken. Unjudged is whether the step was started
// unjudged, TriageGate whether it was started with its failed gates asked of the triage, and Fault the StepFault value
// its failed end names, "" for none. Role, PromptBytes and PromptSections are as StepAdd stored them: a step stored before
// they were kept reads "", 0 and none. Harness and Model come from the step's session, empty when it has none.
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
	Unjudged        bool
	TriageGate      bool
	Gate            []string
	GateName        string
	GateSource      string
	GateNeeds       []StepNeed
	GateLimit       time.Duration
	ModelLimit      time.Duration
	Started         time.Time
	Checks          []StepCheck
	Doing           string
	Verdicts        []StepVerdict
	Result          string
	Status          string
	End             string
	Reason          string
	Fault           string
	Ended           time.Time
	Epic            string
	Task            string
	Purpose         string
	LoopRound       int
	LoopFailures    []StepLoopFailure
	LoopNudge       string
	LoopOwnerNudge  string
	LoopNudged      bool
	LoopHeld        bool
	LoopJudged      []string
	LoopSeq         int64
	GateGrant       string
	GateHolder      string
	GateRound       int
	LoopLimited     bool
	LoopLimitKind   string
	LoopLimitResets time.Time
	LoopGateFrom    time.Time
	LoopStage       string
	LoopStageFrom   time.Time
	LoopEscalated   string
	Caller          string
	Lines           StepLines
	Host            string
	Role            string
	PromptBytes     int64
	PromptSections  []PromptSection
}

// CheckedHead returns the revision verified with this return. An older row
// without a structured receipt cannot vouch for a new assignment.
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
	gate, err := json.Marshal(op.Gate)
	if err != nil {
		return fmt.Errorf("encode gate of step %s: %w", op.ID, err)
	}
	gateNeeds, err := json.Marshal(op.GateNeeds)
	if err != nil {
		return fmt.Errorf("encode gate needs of step %s: %w", op.ID, err)
	}
	promptSections, err := encodePromptSections(op.PromptSections)
	if err != nil {
		return fmt.Errorf("encode prompt sections of step %s: %w", op.ID, err)
	}
	caller, err := resolveEpicCaller(ctx, queries, op.Caller)
	if err != nil {
		return fmt.Errorf("resolve caller of step %s: %w", op.ID, err)
	}
	// A directly labelled step takes its epic's host. A step may name an epic no store holds, since steps carry no foreign key to epics, and
	// such a step keeps its own host.
	host := op.Host
	if op.Epic != "" && !op.Delegated {
		epicHost, hostErr := epicHostOf(ctx, queries, op.Epic)
		if hostErr != nil && !errors.Is(hostErr, ErrNoEpic) {
			return fmt.Errorf("read host of step %s: %w", op.ID, hostErr)
		}
		if hostErr == nil {
			host = epicHost
		}
	}
	if err = queries.InsertStep(ctx, sqlcgen.InsertStepParams{
		ID: op.ID, Agent: op.Agent, Prompt: op.Prompt, OutputSchema: op.Schema, Workspace: op.Workspace,
		Revision: op.Revision, Worktree: op.Worktree, CheckoutHead: op.CheckoutHead, CheckoutHash: op.CheckoutHash,
		DoneValue: op.DoneValue, ReadOnly: op.ReadOnly, Scratch: op.Scratch,
		Owned: string(owned), Unowned: boolInt(op.Unowned), Gate: string(gate), GateName: op.GateName,
		GateSource: op.GateSource, GateNeeds: string(gateNeeds), GateLimit: int64(op.GateLimit),
		ModelLimit: int64(op.ModelLimit), Started: now.Unix(), Epic: op.Epic, Task: op.Task,
		LoopStage: StepStageTurn, LoopStageFrom: now.Unix(), Agents: op.Agents, Caller: caller, Host: host,
		Purpose: op.Purpose, Unjudged: boolInt(op.Unjudged), TriageGate: boolInt(op.TriageGate),
		Role: op.Role, PromptBytes: op.PromptBytes, PromptSections: promptSections,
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
	var resets, gateFrom, stageFrom int64
	if !op.LimitResets.IsZero() {
		resets = op.LimitResets.Unix()
	}
	if !op.GateFrom.IsZero() {
		gateFrom = op.GateFrom.Unix()
	}
	if !op.StageFrom.IsZero() {
		stageFrom = op.StageFrom.Unix()
	}
	failures, err := encodeLoopFailures(op.Failures)
	if err != nil {
		return fmt.Errorf("encode loop failures of step %s: %w", op.ID, err)
	}
	judged, err := encodeJudged(op.Judged)
	if err != nil {
		return fmt.Errorf("encode judged keys of step %s: %w", op.ID, err)
	}
	if err = queries.UpdateStepLoop(ctx, sqlcgen.UpdateStepLoopParams{
		LoopRound: int64(op.Round), LoopFailures: failures, LoopNudge: op.Nudge,
		LoopOwnerNudge: op.OwnerNudge, LoopNudged: op.Nudged, LoopHeld: op.Held, LoopJudged: judged,
		LoopLimited: op.Limited, LoopLimitKind: op.LimitKind, LoopLimitResets: resets, LoopGateFrom: gateFrom,
		LoopStage: op.Stage, LoopStageFrom: stageFrom, LoopEscalated: op.Escalated, ID: op.ID,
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

func (op StepGate) applyEngine(ctx context.Context, queries *sqlcgen.Queries, _ time.Time) error {
	if _, err := requireStep(ctx, queries, op.ID); err != nil {
		return err
	}
	params := sqlcgen.UpdateStepGateParams{
		GateGrant: op.Grant, GateHolder: op.Holder, GateRound: int64(op.Round), ID: op.ID,
	}
	if op.Holder == "" {
		params.GateGrant, params.GateRound = "", 0
	}
	if err := queries.UpdateStepGate(ctx, params); err != nil {
		return fmt.Errorf("update gate of step %s: %w", op.ID, err)
	}
	return nil
}

func (op StepWatch) applyEngine(ctx context.Context, queries *sqlcgen.Queries, now time.Time) error {
	row, err := requireStep(ctx, queries, op.ID)
	if err != nil {
		return err
	}
	verdicts, err := decodeStepVerdicts(row.Verdicts)
	if err != nil {
		return fmt.Errorf("decode verdicts of step %s: %w", op.ID, err)
	}
	verdict := op.Verdict
	verdict.At = now.Unix()
	verdicts = append(verdicts, verdict)
	encoded, err := json.Marshal(verdicts)
	if err != nil {
		return fmt.Errorf("encode verdicts of step %s: %w", op.ID, err)
	}
	doing := row.Doing
	if op.Doing != "" {
		doing = op.Doing
	}
	if err = queries.UpdateStepWatch(ctx, sqlcgen.UpdateStepWatchParams{
		Verdicts: string(encoded), Doing: doing, ID: op.ID,
	}); err != nil {
		return fmt.Errorf("update watch of step %s: %w", op.ID, err)
	}
	if op.Wake == "" {
		return nil
	}
	if row.Epic != "" {
		return insertTriggerOnce(ctx, queries, row.Epic, op.WakeID, op.Wake, now)
	}
	if row.Caller == "" {
		return nil
	}
	return insertStepCallerWake(ctx, queries, op.ID, op.WakeID, op.Wake, now)
}

// insertStepCallerWake stores the wake id with cause for the caller of step, once: a repeat under the same id adds
// nothing. The insert runs with withEpicEvent, so the write calls the OnCallerEvent hook once it commits, which wakes
// the caller-event delivery to send the wake.
func insertStepCallerWake(
	ctx context.Context, queries *sqlcgen.Queries, step, id, cause string, at time.Time,
) error {
	if err := queries.InsertStepCallerWakeOnce(withEpicEvent(ctx), sqlcgen.InsertStepCallerWakeOnceParams{
		Step: step, WakeID: id, Cause: cause, Created: at.Unix(),
	}); err != nil {
		return fmt.Errorf("insert wake %s of step %s: %w", id, step, err)
	}
	return nil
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
	// A step's first end is logged to its design, when the step is a design step. A repeated end logs nothing.
	if row.EndValue == "" {
		err = appendStepEndLine(ctx, queries, op, row, now)
		if err != nil {
			return err
		}
	}
	return StepDueResumesClosed{ID: op.ID}.applyEngine(ctx, queries, now)
}

// DesignResult keeps rejected attempts in the step history without promoting
// their raw JSON to a report or a ledger entry. Earlier offers keep their
// original counting rules, even for steps that exhausted their checks.
func (row StepRow) DesignResult() string {
	checks := row.Checks
	for i := len(checks) - 1; i >= 0 && checks[i].Round == checks[len(checks)-1].Round; i-- {
		if checks[i].OK {
			continue
		}
		var offer struct {
			Title string `json:"title"`
		}
		if json.Unmarshal([]byte(row.Schema), &offer) == nil {
			switch offer.Title {
			case "Design research", "Design reproduction", "Steelman discovery", "Steelman closure":
				return ""
			}
		}
		break
	}
	return row.Result
}

// appendStepEndLine appends the design log line of a step's end, as StepEnd applies it: when the step has a
// design_steps row, it appends to that design's log, made by orreryd, one line at now. A step that kept a return logs
// "<kind> returned", with the pass's verdict as its words for a discovery or closure pass; a step that kept none logs
// "<kind> ended", with the end's reason as its words, or its end value when it has no reason. row is the step as it
// was before the end was stored. It appends nothing when the step has no design_steps row.
func appendStepEndLine(
	ctx context.Context, queries *sqlcgen.Queries, op StepEnd, row sqlcgen.StepDetail, now time.Time,
) error {
	designStep, err := queries.GetDesignStep(ctx, op.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read design step %s: %w", op.ID, err)
	}
	line := DesignLogLine{
		Design: designStep.Design, At: now.Unix(), Maker: LogMakerOrreryd, What: designStep.Kind + " ended",
		IDs: []string{op.ID}, Words: op.Reason,
	}
	if line.Words == "" {
		line.Words = op.End
	}
	checks, err := decodeStepChecks(row.Checks)
	if err != nil {
		return fmt.Errorf("read checks of design step %s: %w", op.ID, err)
	}
	step := StepRow{Schema: row.OutputSchema, Result: row.Result, Checks: checks}
	if result := step.DesignResult(); result != "" {
		line.What, line.Words = designStep.Kind+" returned", returnVerdict(designStep.Kind, result)
	}
	if err = appendDesignLogLine(ctx, queries, line); err != nil {
		return fmt.Errorf("log end of step %s: %w", op.ID, err)
	}
	return nil
}

// returnVerdict returns the verdict of a kept return of a design step of kind, read from the return's JSON verdict
// field. Only a discovery or closure pass has a verdict, so any other kind returns "" without reading result. A return
// that does not decode as a JSON object, or a verdict that is absent or not text, returns "": the end still stands, and
// its line names the return with no verdict.
func returnVerdict(kind, result string) string {
	if kind != StepDiscovery && kind != StepClosure {
		return ""
	}
	var ret struct {
		Verdict string `json:"verdict"`
	}
	if err := json.Unmarshal([]byte(result), &ret); err != nil {
		return ""
	}
	return ret.Verdict
}

// Step returns the step row with id. It returns an error matching ErrNoStep when no step has that id.
func (s *Store) Step(ctx context.Context, id string) (StepRow, error) {
	row, err := s.accessQueries(ctx).GetStep(ctx, id)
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

// StepBlocks returns the newest limit finished blocks the step id's session stored, oldest first. It returns none when
// the session stored no block, and an error when limit is below 1 or a stored block does not decode.
func (s *Store) StepBlocks(ctx context.Context, id string, limit int) ([]StepBlock, error) {
	if limit < 1 {
		return nil, fmt.Errorf("blocks of step %s: limit %d must be at least 1", id, limit)
	}
	rows, err := sqlcgen.New(s.read).ListStepBlocks(ctx, sqlcgen.ListStepBlocksParams{ID: id, Count: int64(limit)})
	if err != nil {
		return nil, fmt.Errorf("read blocks of step %s: %w", id, err)
	}
	blocks := make([]StepBlock, len(rows))
	for i, row := range rows {
		var payload engineBlockPayload
		if err = json.Unmarshal([]byte(row.Payload), &payload); err != nil {
			return nil, fmt.Errorf("decode block of step %s: %w", id, err)
		}
		blocks[len(rows)-1-i] = StepBlock{At: time.Unix(row.At, 0), Block: EngineBlock{
			ID: id, Kind: payload.Kind, Role: payload.Role, MessageID: payload.MessageID,
			ParentToolUseID: payload.ParentToolUseID, Text: payload.Text, ToolUseID: payload.ToolUseID,
			Name: payload.Name, Input: payload.Input, Content: payload.Content, IsError: payload.IsError,
		}}
	}
	return blocks, nil
}

// OpenSteps returns every step row with no end, ordered by id.
func (s *Store) OpenSteps(ctx context.Context) ([]StepRow, error) {
	rows, err := sqlcgen.New(s.read).ListOpenSteps(ctx)
	if err != nil {
		return nil, fmt.Errorf("list open steps: %w", err)
	}
	return toStepRows(rows)
}

// LimitedSteps returns the open step rows whose loop is limited, ordered by start time then id.
func (s *Store) LimitedSteps(ctx context.Context) ([]StepRow, error) {
	rows, err := sqlcgen.New(s.read).ListLimitedSteps(ctx)
	if err != nil {
		return nil, fmt.Errorf("list limited steps: %w", err)
	}
	return toStepRows(rows)
}

// LabelledSteps returns the step rows with a non-empty epic, narrowed to rows whose epic is epic when epic is not
// empty and to rows whose task is task when task is not empty, ordered by start time then id. A read narrowed to an
// epic searches the steps by their epic and task labels; only a read not narrowed to an epic reads the whole table.
func (s *Store) LabelledSteps(ctx context.Context, epic, task string) ([]StepRow, error) {
	queries := sqlcgen.New(s.read)
	var rows []sqlcgen.StepDetail
	var err error
	switch {
	case epic == "":
		rows, err = queries.ListLabelledSteps(ctx, task)
	case task == "":
		rows, err = queries.ListEpicSteps(ctx, epic)
	default:
		rows, err = queries.ListEpicTaskSteps(ctx, sqlcgen.ListEpicTaskStepsParams{Epic: epic, Tasks: []string{task}})
	}
	if err != nil {
		return nil, fmt.Errorf("list labeled steps: %w", err)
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
	gate, err := decodeStrings(row.Gate)
	if err != nil {
		return StepRow{}, fmt.Errorf("decode gate of step %s: %w", row.ID, err)
	}
	gateNeeds, err := decodeStepNeeds(row.GateNeeds)
	if err != nil {
		return StepRow{}, fmt.Errorf("decode gate needs of step %s: %w", row.ID, err)
	}
	checks, err := decodeStepChecks(row.Checks)
	if err != nil {
		return StepRow{}, fmt.Errorf("decode checks of step %s: %w", row.ID, err)
	}
	verdicts, err := decodeStepVerdicts(row.Verdicts)
	if err != nil {
		return StepRow{}, fmt.Errorf("decode verdicts of step %s: %w", row.ID, err)
	}
	failures, err := decodeLoopFailures(row.LoopFailures)
	if err != nil {
		return StepRow{}, fmt.Errorf("decode loop failures of step %s: %w", row.ID, err)
	}
	judged, err := decodeJudged(row.LoopJudged)
	if err != nil {
		return StepRow{}, fmt.Errorf("decode judged keys of step %s: %w", row.ID, err)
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
		Unjudged:        row.Unjudged != 0,
		Gate:            gate,
		GateName:        row.GateName,
		GateSource:      row.GateSource,
		GateNeeds:       gateNeeds,
		GateLimit:       time.Duration(row.GateLimit),
		ModelLimit:      time.Duration(row.ModelLimit),
		Started:         time.Unix(row.Started, 0),
		Checks:          checks,
		Doing:           row.Doing,
		Verdicts:        verdicts,
		Result:          row.Result,
		Status:          row.Status,
		End:             row.EndValue,
		Reason:          row.Reason,
		Fault:           row.Fault,
		Ended:           ended,
		Epic:            row.Epic,
		Task:            row.Task,
		Purpose:         row.Purpose,
		LoopRound:       int(row.LoopRound),
		LoopFailures:    failures,
		LoopNudge:       row.LoopNudge,
		LoopOwnerNudge:  row.LoopOwnerNudge,
		LoopNudged:      row.LoopNudged,
		LoopHeld:        row.LoopHeld,
		LoopJudged:      judged,
		LoopSeq:         row.LoopSeq,
		GateGrant:       row.GateGrant,
		GateHolder:      row.GateHolder,
		GateRound:       int(row.GateRound),
		LoopLimited:     row.LoopLimited,
		LoopLimitKind:   row.LoopLimitKind,
		LoopLimitResets: unixTime(row.LoopLimitResets),
		LoopGateFrom:    unixTime(row.LoopGateFrom),
		LoopStage:       row.LoopStage,
		LoopStageFrom:   unixTime(row.LoopStageFrom), LoopEscalated: row.LoopEscalated,
		Caller: row.Caller,
		Host:   row.Host, TriageGate: row.TriageGate != 0,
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

func decodeStepNeeds(raw string) ([]StepNeed, error) {
	var out []StepNeed
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, fmt.Errorf("decode step needs: %w", err)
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

// encodeJudged returns the judged keys as steps.loop_judged holds them: a JSON list, [] for none.
func encodeJudged(keys []string) (string, error) {
	if len(keys) == 0 {
		return "[]", nil
	}
	raw, err := json.Marshal(keys)
	if err != nil {
		return "", fmt.Errorf("encode judged keys: %w", err)
	}
	return string(raw), nil
}

// decodeJudged returns the judged keys steps.loop_judged holds, nil for none.
func decodeJudged(raw string) ([]string, error) {
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, fmt.Errorf("decode judged keys: %w", err)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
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

func decodeStepVerdicts(raw string) ([]StepVerdict, error) {
	var out []StepVerdict
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, fmt.Errorf("decode step verdicts: %w", err)
	}
	return out, nil
}
