package suite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"google.golang.org/protobuf/encoding/prototext"

	"github.com/joshsymonds/orrery/internal/evidence"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/peer"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
)

// How the case blocks a proof and replays its recovery. The first plan is workflow.Planner's with blockedFlag added to
// its task's capture: a real go test flag, so the gatherer's capture and every judge read ordinary -v output, but one
// the project's reviewed reporter refuses in a claim capture (proofreport's untrusted). The red claim run therefore
// reports its member UNAVAILABLE, which leaves it unresolved, and the run asks its verifier to recover. Until the actor
// has restarted the controller the verifier holds every recovery judgment; afterwards it answers cancel. The planner
// answers the proof-recovery trigger with change_approach on T1, restoring the capture workflow.Planner plans, and the
// delivery goes on as the standard one does.
const (
	// blockedFlag is a go test flag the greeting reporter refuses in a claim capture.
	blockedFlag = "-failfast"
	// blockedAsk starts the instruction ProofModel.Decide gives a recovery judgment.
	blockedAsk = "Choose one action. resume observes the same attempt again."
	// blockedCause is the interruption runDriver.settle names when members stay unresolved.
	blockedCause = "unresolved members"
	// blockedUnavailable is how a recovery request's history shows a member the reporter did not measure.
	blockedUnavailable = "=OUTCOME_UNAVAILABLE"
	// blockedNodeName is the controller's node, stopped and started around the daemon as the restart journey does.
	blockedNodeName = "node"
)

// blockedTrigger is a planner prompt's line for a proof handback (store handBack, planner triggerLines), with the
// retired attempt.
var blockedTrigger = regexp.MustCompile(
	`(?m)^- proof-recovery/\S+: Proof attempt (\S+) retired with unresolved members`,
)

// blockedRun is the case's participant and actor over one delivery. restarted is set once the first daemon has
// exited, handed holds the attempt of the one handoff, and recovered is set at the first gather of the corrected item.
type blockedRun struct {
	d                    *delivery
	restarted, recovered atomic.Bool
	handed               atomic.Pointer[string]
}

func (b *blockedRun) play(ctx context.Context, t *turn) (string, error) {
	switch {
	case t.role == "verifier" && strings.Contains(t.Prompt, blockedAsk):
		return b.judge(t)
	case t.role == "director" && strings.Contains(t.Prompt, "blocked since ") &&
		strings.Contains(t.Prompt, "(T1)") &&
		strings.Contains(t.Prompt, "task-baseline missing accepted-claim: proof progress missing"):
		// The planner has the capture handoff. Do not submit a second repair.
		return "", nil
	case t.role != "planner":
		return b.d.standard(ctx, t)
	case t.Policy != nil && strings.Contains(string(t.Policy.Schema), `"note"`) &&
		strings.Contains(t.Prompt, "evidence_capture"):
		return b.gather(ctx, t)
	case blockedTrigger.MatchString(t.Prompt):
		return b.replan(t)
	case !b.d.planned.Swap(true):
		design, err := blockedDesigned()
		if err != nil {
			return "", err
		}
		t.Structured = design.plan
		return string(design.plan), nil
	}
	return b.d.standard(ctx, t)
}

// judge rules on a recovery request from what it shows: a member the reporter did not measure, which no rerun of the
// same capture changes.
func (b *blockedRun) judge(t *turn) (string, error) {
	r, cause, err := blockedRequest(t.Prompt)
	if err != nil {
		return "", err
	}
	if cause != blockedCause || !strings.Contains(t.Prompt, blockedUnavailable) {
		return "", fmt.Errorf("blockedproof: recovery %s is for %q, not a member the reporter did not measure",
			r.Request, cause)
	}
	data, err := json.Marshal(r)
	if err != nil {
		return "", fmt.Errorf("blockedproof: encode the ruling: %w", err)
	}
	e := journeys.Event{
		Source: blockedSource, Kind: journeys.Ruling, Name: blockedJudgment, Phase: "end", Role: t.role,
		Attempt: t.Attempt, Outcome: blockedHeld, Data: data,
	}
	if !b.restarted.Load() {
		t.rec.Emit(e)
		t.Hold = true
		return "", nil
	}
	t.Structured, err = json.Marshal(map[string]any{
		"status":        "done",
		"action":        blockedCancel,
		"uncertainties": []string{},
		"reason": fmt.Sprintf(
			"Attempt %s left its claim member unavailable: the project's reporter refuses the task's "+
				"capture, so resume, lost or replace would measure the same refusal. Cancel and return the task to its "+
				"planner to correct the capture.",
			r.Attempt,
		),
	})
	if err != nil {
		return "", fmt.Errorf("blockedproof: encode the recovery: %w", err)
	}
	e.Outcome = blockedCancel
	t.rec.Emit(e)
	return string(t.Structured), nil
}

// blockedRequest reads the recovery request ProofModel.ask closes its prompt with, in protobuf text before its citations
// and evidence lines, and returns its record and attempt with the interruption it judges.
func blockedRequest(prompt string) (blockedRuling, string, error) {
	const tail = 3
	lines := strings.Split(strings.TrimRight(prompt, "\n"), "\n")
	if len(lines) < tail {
		return blockedRuling{}, "", errors.New("blockedproof: the recovery prompt has no request")
	}
	text, ok := strings.CutPrefix(lines[len(lines)-tail], "Request ")
	if !ok {
		return blockedRuling{}, "", errors.New("blockedproof: the recovery prompt has no request line")
	}
	rec := new(v1.ProofRecord)
	if err := prototext.Unmarshal([]byte(text), rec); err != nil {
		return blockedRuling{}, "", fmt.Errorf("blockedproof: read the recovery request: %w", err)
	}
	recovery := rec.GetRequest().GetRecovery()
	if recovery == nil {
		return blockedRuling{}, "", errors.New("blockedproof: the request is not a recovery")
	}
	return blockedRuling{Request: rec.GetId(), Attempt: recovery.GetAttemptId()}, recovery.GetInterruption(), nil
}

// gather captures a brief's evidence. A brief of the planned capture is the standard gatherer's, and the first one after
// the handoff is the planner's recovery carried out. A brief of the blocked capture is read as workflow.Capture reads
// the planned one and captured with its own argv.
func (b *blockedRun) gather(ctx context.Context, t *turn) (string, error) {
	if _, err := workflow.Capture(t.Prompt); err == nil {
		attempt := b.handed.Load()
		if attempt == nil || b.recovered.Swap(true) {
			return b.d.standard(ctx, t)
		}
		out, captureErr := t.capture(&b.d.captured)
		e := journeys.Event{
			Source: blockedSource, Kind: journeys.Protocol, Name: blockedRecovery, Phase: "end", Role: t.role,
			Attempt: t.Attempt, Outcome: "ok", Data: []byte(*attempt),
		}
		if captureErr != nil {
			e.Outcome = "failed"
		}
		t.rec.Emit(e)
		return out, captureErr
	}
	design, err := blockedDesigned()
	if err != nil {
		return "", err
	}
	plan, err := workflow.Capture(
		strings.ReplaceAll(t.Prompt, blockedArgvText(design.capture), blockedArgvText(design.item.Capture)),
	)
	if err != nil {
		return "", fmt.Errorf("blockedproof: %w", err)
	}
	plan.Argv = design.capture
	return t.captureAs(&b.d.captured, plan)
}

// blockedArgvText is an argv as the gatherer's prompt writes it (enginehost argvText).
func blockedArgvText(argv []string) string {
	quoted := make([]string, len(argv))
	for i, arg := range argv {
		quoted[i] = strconv.Quote(arg)
	}
	return "[" + strings.Join(quoted, ",") + "]"
}

// captureAs submits plan as turn.capture submits the one workflow.Capture reads, for a capture it does not accept.
func (t *turn) captureAs(captured *sync.Map, plan workflow.CapturePlan) (string, error) {
	if _, duplicate := captured.LoadOrStore(plan.Brief, true); duplicate {
		return "", errors.New("repeated brief")
	}
	tool := "evidence_capture"
	input := map[string]any{
		"briefs": []string{plan.Brief}, "commit": plan.Commit, "argv": plan.Argv, "cores": 3, "memory": 800000000,
	}
	if plan.Previous != "" {
		tool = "evidence_attach"
		input = map[string]any{"briefs": []string{plan.Brief}, "capture": plan.Previous}
	}
	body, err := json.Marshal(input)
	if err != nil {
		return "", err
	}
	out, err := t.call(body, "/bin/orrery", "tool", tool)
	if err != nil {
		return "", err
	}
	t.Calls = []peer.ToolCall{{Name: "mcp__orrery__" + tool, Input: body, Output: string(out)}}
	t.rec.Emit(journeys.Event{Source: "gatherer", Kind: journeys.Proof, Name: tool, Outcome: "ok"})
	t.Structured = []byte(`{"status":"done","note":"Submitted TestGreeting evidence at the requested revision."}`)
	return string(t.Structured), nil
}

// replan is the planner's turn on the handoff: it records the handoff, then changes T1's approach back to the planned
// capture. A second handoff, or one naming no single attempt, fails the turn.
func (b *blockedRun) replan(t *turn) (string, error) {
	matches := blockedTrigger.FindAllStringSubmatch(t.Prompt, -1)
	attempts := make([]string, 0, len(matches))
	for _, m := range matches {
		attempts = append(attempts, m[1])
	}
	attempt := strings.Join(attempts, " ")
	t.rec.Emit(journeys.Event{
		Source: blockedSource, Kind: journeys.Protocol, Name: blockedHandoff, Phase: "end", Role: t.role,
		Attempt: t.Attempt, Outcome: "ok", Data: []byte(attempt),
	})
	if len(attempts) != 1 || !b.handed.CompareAndSwap(nil, &attempt) {
		return "", fmt.Errorf("blockedproof: an unexpected proof handoff of %q", attempt)
	}
	if !strings.Contains(t.Prompt, "T1 [") {
		return "", errors.New("blockedproof: the handoff shows no task T1")
	}
	design, err := blockedDesigned()
	if err != nil {
		return "", err
	}
	args, err := json.Marshal(map[string]any{"task": 1, "deliverable": design.deliverable, "item": design.item})
	if err != nil {
		return "", fmt.Errorf("blockedproof: encode the change of approach: %w", err)
	}
	why := fmt.Sprintf("Proof attempt %s was retired because the project's reporter refuses %s in a claim capture; "+
		"T1 keeps its deliverable and captures TestGreeting with the plain go test the reporter runs.", attempt,
		blockedFlag)
	t.Structured, err = json.Marshal(map[string]any{
		"status":    "done",
		"decisions": []string{why},
		"tasks":     []any{},
		"outline":   "T1 makes greeting() return hello, proven by TestGreeting under a capture the reporter runs.",
		"questions": []any{},
		"actions": []map[string]string{
			{"kind": "change_approach", "args": string(args), "reason": why},
		},
		"question_calls": "",
		"outcome":        "complete",
		"unresolvable":   "",
	})
	if err != nil {
		return "", fmt.Errorf("blockedproof: encode the replan: %w", err)
	}
	return string(t.Structured), nil
}

// blockedDesign is the first plan, workflow.Planner's with its task's capture blocked, beside the task's deliverable
// and evidence item as workflow.Planner plans them.
type blockedDesign struct {
	plan        []byte
	deliverable string
	item        evidence.Item
	capture     []string
}

// blockedDesigned derives the blocked plan from workflow.Planner's return, changing only its task's primary capture.
func blockedDesigned() (blockedDesign, error) {
	var d blockedDesign
	raw, err := workflow.Planner()
	if err != nil {
		return d, err
	}
	var plan, slice map[string]json.RawMessage
	var tasks []map[string]json.RawMessage
	var text string
	if err = json.Unmarshal(raw, &plan); err != nil {
		return d, fmt.Errorf("blockedproof: read the plan: %w", err)
	}
	if err = json.Unmarshal(plan["tasks"], &tasks); err != nil {
		return d, fmt.Errorf("blockedproof: read the tasks: %w", err)
	}
	if len(tasks) != 1 {
		return d, fmt.Errorf("blockedproof: the plan has %d tasks, want 1", len(tasks))
	}
	if err = json.Unmarshal(tasks[0]["deliverable"], &d.deliverable); err != nil {
		return d, fmt.Errorf("blockedproof: read the deliverable: %w", err)
	}
	if err = json.Unmarshal(tasks[0]["evidence"], &text); err != nil {
		return d, fmt.Errorf("blockedproof: read the evidence: %w", err)
	}
	if err = json.Unmarshal([]byte(text), &slice); err != nil {
		return d, fmt.Errorf("blockedproof: read the evidence slice: %w", err)
	}
	if err = json.Unmarshal(slice["primary"], &d.item); err != nil {
		return d, fmt.Errorf("blockedproof: read the primary item: %w", err)
	}
	verbose := slices.Index(d.item.Capture, "-v")
	if verbose < 0 {
		return d, errors.New("blockedproof: the planned capture is not verbose")
	}
	d.capture = slices.Insert(slices.Clone(d.item.Capture), verbose+1, blockedFlag)
	blocked := d.item
	blocked.Capture = d.capture
	if slice["primary"], err = json.Marshal(blocked); err != nil {
		return d, fmt.Errorf("blockedproof: encode the blocked item: %w", err)
	}
	encoded, err := json.Marshal(slice)
	if err != nil {
		return d, fmt.Errorf("blockedproof: encode the evidence slice: %w", err)
	}
	if tasks[0]["evidence"], err = json.Marshal(string(encoded)); err != nil {
		return d, fmt.Errorf("blockedproof: encode the evidence: %w", err)
	}
	if plan["tasks"], err = json.Marshal(tasks); err != nil {
		return d, fmt.Errorf("blockedproof: encode the task: %w", err)
	}
	if d.plan, err = json.Marshal(plan); err != nil {
		return d, fmt.Errorf("blockedproof: encode the plan: %w", err)
	}
	return d, nil
}

// restart is the actor after the owner's Begin. It waits for the held recovery judgment, restarts the controller as
// the restart journey does, node around daemon, and then verifies the delivery and its publication.
func (b *blockedRun) restart(ctx context.Context, rec journeys.Recorder) error {
	e, err := rec.Await(ctx, func(e journeys.Event) bool {
		return e.Source == blockedSource && e.Name == blockedJudgment ||
			e.Source == "director" && e.Name == "fulfilled" ||
			e.Name == "turn" && e.Phase == "end" && e.Outcome != "ok"
	})
	if err != nil {
		return err
	}
	if e.Name != blockedJudgment || e.Outcome != blockedHeld {
		return fmt.Errorf("blockedproof: %s %s %s came before a held recovery", e.Source, e.Name, e.Outcome)
	}
	for _, name := range []string{blockedNodeName, blockedDaemonName} {
		if err := b.d.rt.Stop(ctx, name); err != nil {
			return err
		}
	}
	b.restarted.Store(true)
	for _, name := range []string{blockedDaemonName, blockedNodeName} {
		if err := b.d.rt.Restart(ctx, name); err != nil {
			return err
		}
	}
	return b.d.rt.verifyDelivery(ctx, rec)
}
