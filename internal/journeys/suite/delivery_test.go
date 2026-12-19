package suite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/joshsymonds/orrery/internal/journeys/claimjudge"
	"github.com/joshsymonds/orrery/internal/journeys/peer"
	"github.com/joshsymonds/orrery/internal/journeys/selection"
	"github.com/joshsymonds/orrery/internal/journeys/witness"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/fixture"
	"github.com/joshsymonds/orrery/internal/journeys/owner"
	"github.com/joshsymonds/orrery/internal/journeys/project"
	"github.com/joshsymonds/orrery/internal/journeys/released"
)

// A Director acting through its own tool channel has no owner authority.
// Snapshot the offered pair over the public interface before any decision.
func proposal() journeys.Scenario {
	d := newDelivery()
	d.participant = func(ctx context.Context, t *turn) (string, error) {
		reply, err := d.standard(ctx, t)
		if err == nil && t.role == "judge" && strings.HasPrefix(t.Prompt, "You choose the verification one commit") {
			err = gateSizes(ctx, d.rt, t.rec, t)
		}
		if err == nil && (t.role == "implementer" || t.role == "verifier") {
			err = observeParticipant(t, reply)
		}
		return reply, err
	}
	d.finish = func(ctx context.Context, rec journeys.Recorder) error {
		if err := d.rt.verifyDelivery(ctx, rec); err != nil {
			return err
		}
		if err := gateFacts(ctx, d.rt, rec); err != nil {
			return err
		}
		return d.rt.readTranscript(ctx, rec)
	}
	sc := d.scenario()
	sc.Required = append(sc.Required, "delivery-work", "verification-work", "owner-conversation")
	sc.Required = append(sc.Required, gateRequired()...)
	sc.Required = append(sc.Required, policyRequired()...)
	check := sc.Verdict
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		var counts released.Counts
		for _, e := range events {
			if e.Name == "publication" && e.Source == "observer" && json.Unmarshal(e.Data, &counts) != nil {
				return nil
			}
		}
		return append(
			slices.Concat(check(events), gateChecks(events), policyChecks(events)),
			journeys.Check{Name: "owner-conversation", Pass: deliveryConversation(events)},
			journeys.Check{Name: "delivery-work", Pass: withinDeliveryBudget(events, deliveryBudget())},
			journeys.Check{Name: "verification-work", Pass: expectedProofWork(counts)},
		)
	}
	return sc
}

func newDelivery() *delivery {
	return &delivery{
		prompt:  director.Prompt,
		propose: director.Propose,
		rt:      &runtime{nativeStepRole: "orrery-reviewer-integration"},
		files:   project.Files(),
	}
}

// Variants share the same entry, authorization and release checks. They can
// change the project inputs or supply a different scripted participant.
func (d *delivery) scenario() journeys.Scenario {
	rt := d.rt
	notice := "accepted-notice"
	if d.ordinary {
		notice = "ordinary-acceptance"
	}
	return journeys.Scenario{
		Name:   "delivery-proposal",
		Smoke:  true,
		Groups: []string{"delivery", "proof", "recovery", "routing"},
		Required: append(
			inspectionRequired(),
			"proposal",
			"unregistered",
			"stale",
			"begin",
			notice,
			"publication",
		),
		Setup: func(ctx context.Context, rec journeys.Recorder) error {
			return rt.open(ctx, rec, d.play, func(ctx context.Context, rec journeys.Recorder) (*fixture.World, error) {
				if err := deliveryRoles(); err != nil {
					return nil, err
				}
				if d.configure != nil {
					if err := d.configure(); err != nil {
						return nil, err
					}
				}
				if d.ordinary {
					return fixture.StartOrdinaryProject(ctx, rec, d.files)
				}
				return fixture.StartProject(ctx, rec, d.files)
			})
		},
		Actor: func(ctx context.Context, rec journeys.Recorder) error {
			if d.ordinary {
				if err := d.rememberOrigin(ctx); err != nil {
					return err
				}
			}
			_, err := rt.client.Control.Start(
				ctx,
				connect.NewRequest(
					&v1.StartRequest{
						Id:      sessionID,
						Dir:     rt.Repo,
						Harness: "claude",
						Model:   "fixture-claude",
						Prompt:  d.prompt,
					},
				),
			)
			if err != nil {
				return err
			}
			event, err := rec.Await(ctx, func(e journeys.Event) bool { return e.Name == "turn" && e.Phase == "end" })
			if err != nil || event.Outcome != "ok" {
				return errors.New("director could not propose")
			}
			if watchErr := watch(ctx, rt.client, rec); watchErr != nil {
				return watchErr
			}
			r, err := owner.Read(ctx, rt.client, director.DesignID)
			if err != nil {
				return err
			}
			data, err := proto.Marshal(r)
			if err != nil {
				return err
			}
			rec.Emit(journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: "proposal", Data: data})
			if beginErr := owner.Begin(ctx, rt.client, rt.URL, r, rec); beginErr != nil {
				return beginErr
			}
			if d.ordinary {
				accepted, readErr := owner.Read(ctx, rt.client, director.DesignID)
				if readErr != nil || accepted.GetAcceptedPlan() != 1 || accepted.GetOwnerVersion() != 1 {
					return errors.New("owner acceptance missing")
				}
				rec.Emit(journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: notice})
			}
			if d.finish != nil {
				return d.finish(ctx, rec)
			}
			return rt.verifyDelivery(ctx, rec)
		},
		Verdict: func(events []journeys.Event) []journeys.Check {
			checks := inspectionChecks(events)
			want := map[string]string{"unregistered": "unauthenticated", "stale": "aborted", "begin": "accepted"}
			for _, e := range events {
				if e.Name == "publication" {
					var c released.Counts
					checks = append(
						checks,
						journeys.Check{
							Name: e.Name,
							Pass: e.Source == "observer" && json.Unmarshal(e.Data, &c) == nil && c.Published == 1 &&
								c.Checked > 0 &&
								c.Run > 0 &&
								c.Discover > 0,
						},
					)
				}
				if e.Name == notice {
					checks = append(
						checks,
						journeys.Check{
							Name: e.Name,
							Pass: d.ordinary && e.Source == "owner" || !d.ordinary && e.Source == "director",
						},
					)
				}
				if result, ok := want[e.Name]; ok && e.Source == "owner" {
					checks = append(checks, journeys.Check{Name: e.Name, Pass: e.Outcome == result})
				}
				if e.Name != "proposal" {
					continue
				}
				var r v1.DeliveryRecord
				valid := proto.Unmarshal(e.Data, &r) == nil && r.GetContract() == director.ContractID &&
					r.GetVersion() == 1 &&
					r.GetAcceptedPlan() == 0 &&
					r.GetPlan().GetRevision() == 1 &&
					len(r.GetPlan().GetChanges()) == 1 &&
					r.GetPlan().GetChanges()[0].GetId() == director.ChangeID
				checks = append(checks, journeys.Check{Name: "proposal", Pass: valid})
			}
			return checks
		},
		Cleanup: rt.close,
	}
}

func deliveryRoles() error {
	const dir = "/work/home/.config/orrery"
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	var b strings.Builder
	for _, role := range []string{"director", "planner", "implementer", "reviewer", "integrator", "judge", "verifier", "warden"} {
		fmt.Fprintf(&b, "[%s]\nharness=\"claude\"\nmodel=\"fixture-%s\"\n", role, role)
		if role == "implementer" {
			b.WriteString("writer_guide=\"Implement a bounded change to the greeting.\"\n")
		}
	}
	if err := os.WriteFile(dir+"/pools.toml", []byte(`[pools.gate]
host="controller"
cap=2
members=["gate1","gate2"]
wake=["true"]
wake_limit=30
status=["true"]
status_limit=30
admit=["true"]
admit_limit=30
`), 0600); err != nil {
		return err
	}
	return os.WriteFile(dir+"/role-definitions.toml", []byte(b.String()), 0600)
}

func (t *turn) capture(captured *sync.Map) (string, error) {
	plan, err := workflow.Capture(t.Prompt)
	if err != nil {
		return "", err
	}
	return t.submit(captured, plan, "Submitted TestGreeting evidence at the requested revision.")
}

// submit captures plan's brief, or attaches its finished capture, once across every gatherer that shares captured, and
// returns the gatherer's done return with note.
func (t *turn) submit(captured *sync.Map, plan workflow.CapturePlan, note string) (string, error) {
	if _, duplicate := captured.LoadOrStore(plan.Brief, true); duplicate {
		return "", errors.New("repeated brief")
	}
	tool := "evidence_capture"
	input := map[string]any{
		"briefs": []string{plan.Brief},
		"commit": plan.Commit,
		"argv":   plan.Argv,
		"cores":  3,
		"memory": 800000000,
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
	t.Structured, err = json.Marshal(map[string]string{"status": "done", "note": note})
	return string(t.Structured), err
}

// evidenceLog reads the stdout log an evidence judge prompt names.
func (t *turn) evidenceLog() ([]byte, error) {
	m := regexp.MustCompile(`(?m)^Stdout log: (/work/home/\.local/state/orrery/evidence/blobs/[a-f0-9]+\.log)$`).
		FindStringSubmatch(t.Prompt)
	if m == nil {
		return nil, errors.New("no evidence log")
	}
	return t.run("cat", m[1])
}

func (t *turn) evidenceVerdict() (string, error) {
	out, err := t.evidenceLog()
	if err != nil {
		return "", err
	}
	failed := strings.Contains(string(out), "--- FAIL: TestGreeting") && strings.Contains(string(out), "before")
	passed := strings.Contains(string(out), "--- PASS: TestGreeting") && strings.Contains(t.Prompt, "Exit: 0")
	if failed == passed {
		return "", errors.New("no unambiguous test result")
	}
	findings := []map[string]string{}
	result := "holds"
	if failed {
		result = "fails"
		findings = append(
			findings,
			map[string]string{
				"id":        "before",
				"claim":     "The greeting prints before.",
				"citation":  "1",
				"location":  "greeting.go:5",
				"evidence":  string(out),
				"verify_by": "Run TestGreeting.",
			},
		)
	}
	t.Structured, err = json.Marshal(
		map[string]any{
			"status":               "done",
			"findings":             findings,
			"results":              []map[string]string{{"result": result, "evidence": string(out)}},
			"observations":         []any{},
			"missing_evidence":     []any{},
			"test_runner_requests": []any{},
		},
	)
	return string(t.Structured), err
}

func verifyTurn(ctx context.Context, t *turn) (json.RawMessage, error) {
	return verifyPrompt(ctx, t.call, t.Prompt)
}

func verifyPrompt(
	ctx context.Context, call func([]byte, ...string) ([]byte, error), prompt string,
) (json.RawMessage, error) {
	switch {
	case strings.Contains(prompt, "\nEvidence [{"):
		return selection.Decide(ctx, call, prompt)
	case strings.Contains(prompt, "Choose the least costly"),
		strings.Contains(prompt, "Compare both exact manifests"):
		return witness.Choose(ctx, call, prompt)
	case stageReview(prompt):
		return witness.Verify(ctx, call, prompt)
	case strings.Contains(prompt, "\nEvidence {"):
		return claimjudge.Judge(ctx, call, prompt)
	default:
		return nil, errors.New("unknown verification request")
	}
}

func (rt *runtime) verifyDelivery(ctx context.Context, rec journeys.Recorder) error {
	judged := false
	event, err := rec.Await(ctx, func(e journeys.Event) bool {
		if e.Name == "fulfilled" && e.Source == "director" {
			judged = true
		}
		return e.Name == "turn" && e.Phase == "end" && (e.Outcome != "ok" || e.Role == "director" && judged)
	})
	if err != nil || event.Outcome != "ok" {
		return errors.New("delivery participant failed")
	}
	if err := awaitClosures(ctx, rec, 3); err != nil {
		return err
	}
	return rt.verifyPublication(ctx, rec)
}

func (rt *runtime) verifyPublication(ctx context.Context, rec journeys.Recorder) error {
	r, err := owner.Read(ctx, rt.client, director.DesignID)
	if err != nil {
		return err
	}
	rev := fulfilledRevision(r)
	if rev == "" {
		return errors.New("released delivery lacks a current cited proof")
	}
	counts, err := released.Verify(ctx, "/work/home", rev)
	if err != nil {
		return err
	}
	data, err := json.Marshal(counts)
	if err != nil {
		return err
	}
	rec.Emit(journeys.Event{Source: "observer", Name: "publication", Kind: journeys.Proof, Outcome: "ok", Data: data})

	return nil
}

func (t *turn) integrationChoice() ([]byte, error) {
	return t.verificationChoice("R1", "+func Example()", [3]string{
		"The integrated CLI example must run alongside TestGreeting.",
		"The task changes the greeting.",
		"The candidate adds an executable example of main.",
	}, "greeting.go", "greeting_test.go")
}

// verificationChoice is the integration verification of requirement: the check gate, its capture and its
// reproduction, each with its reason of reasons, once the prompt names that gate and the requirement's reproduction
// and the commit's diff of paths adds the line added.
func (t *turn) verificationChoice(requirement, added string, reasons [3]string, paths ...string) ([]byte, error) {
	m := regexp.MustCompile("Commit: ([a-f0-9]{40}), [^\n]+\nIts change runs from: ([a-f0-9]{40})").
		FindStringSubmatch(t.Prompt)
	if len(m) != 3 || !strings.Contains(t.Prompt, "- check: command [\"scripts/check\"]\n  limit: 437s") ||
		!strings.Contains(t.Prompt, requirement+": green at stored base=") {
		return nil, errors.New("missing integration gate or requirement")
	}
	diff, err := t.run(append([]string{"git", "diff", m[2], m[1], "--"}, paths...)...)
	if err != nil || !strings.Contains(string(diff), added) {
		return nil, fmt.Errorf("the change does not add %q", added)
	}
	return json.Marshal(
		map[string]any{
			"status": "done",
			"gates": []any{
				map[string]any{"gate": "check", "run": true, "reason": reasons[0]},
			},
			"requirements": []any{
				map[string]any{"requirement": requirement, "capture": true, "reason": reasons[1]},
			},
			"reproductions": []any{
				map[string]any{"requirement": requirement, "run": true, "reason": reasons[2]},
			},
		},
	)
}

// The Director wake and proof collection start together. Wait until both
// measurements are visible to the registered owner before asking the Director
// to read the final snapshot through its own tool connection.
func (rt *runtime) awaitProofs(ctx context.Context, rec journeys.Recorder) error {
	rec.Emit(journeys.Event{Source: "owner", Kind: journeys.Barrier, Name: "fulfillment-proof", Phase: "wait"})
	delay := 20 * time.Millisecond
	for {
		r, err := owner.Read(ctx, rt.client, director.DesignID)
		if err != nil {
			return err
		}
		if combinedReady(r) {
			rec.Emit(journeys.Event{Source: "owner", Kind: journeys.Barrier, Name: "fulfillment-proof", Phase: "met"})
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
			delay = min(2*delay, 500*time.Millisecond)
		}
	}
}

type delivery struct {
	initial                            atomic.Pointer[string]
	ordinary                           bool
	prompt                             string
	propose                            func(context.Context, director.Call, string, string, time.Time) error
	files                              map[string]string
	configure                          func() error
	participant                        script
	finish                             func(context.Context, journeys.Recorder) error
	rt                                 *runtime
	captured                           sync.Map
	planned, inspected, closed, judged atomic.Bool
}

func (d *delivery) play(ctx context.Context, t *turn) (string, error) {
	// All variants promise live inspection, including those with their own verifier.
	if t.role == "verifier" && stageReview(t.Prompt) && !d.inspected.Swap(true) {
		if err := inspect(ctx, d.rt, t.rec, t); err != nil {
			return "", err
		}
	}
	if d.participant != nil {
		return d.participant(ctx, t)
	}
	return d.standard(ctx, t)
}

func (d *delivery) standard(ctx context.Context, t *turn) (string, error) {
	if t.role == "director" {
		return d.direct(ctx, t)
	}
	var raw []byte
	var err error
	switch t.role {
	case "planner":
		if t.Policy != nil && strings.Contains(string(t.Policy.Schema), `"note"`) &&
			strings.Contains(t.Prompt, "evidence_capture") {
			return t.capture(&d.captured)
		}
		raw, err = d.plan(t)
	case "implementer":
		raw, err = workflow.Write(t.call, project.Fixed)
	case "judge":
		switch {
		case strings.HasPrefix(t.Prompt, "You choose the verification one commit"):
			raw, err = t.integrationChoice()
		case strings.Contains(t.Prompt, "Gate: evidence_judge"):
			return t.evidenceVerdict()
		default:
			return "", errors.New("unexpected judgment")
		}
	case "verifier":
		raw, err = verifyTurn(ctx, t)
	case "orrery-reviewer-floor",
		"orrery-reviewer-release",
		"orrery-reviewer-conformance",
		"orrery-reviewer-integration",
		"orrery-reviewer-security":
		raw, err = t.reviewGreeting()
	default:
		return "", errors.New("unexpected delivery participant")
	}
	t.Structured = raw
	return string(raw), err
}
func stageReview(prompt string) bool {
	return strings.Contains(prompt, "Judge execution separately") &&
		strings.HasSuffix(strings.TrimSpace(prompt), "Evidence null")
}
func (t *turn) reviewGreeting() ([]byte, error) {
	base, commit, assertions, err := t.reviewRange()
	if err != nil {
		return nil, err
	}
	return workflow.Review(t.call, base, commit, assertions)
}

// reviewRange reads a reviewer prompt's range under review and how many assertions it judges.
func (t *turn) reviewRange() (base, commit string, assertions int, err error) {
	m := regexp.MustCompile(`The change under review is [^\n]*?([a-f0-9]{40})[.][.]([a-f0-9]{40})[;,]`).
		FindStringSubmatch(t.Prompt)
	_, list, ok := strings.Cut(t.Prompt, "\nAssertions:\n")
	block, _, _ := strings.Cut(list, "\n\n")
	if !ok || block == "" || len(m) != 3 {
		return "", "", 0, errors.New("missing review range or assertions")
	}
	return m[1], m[2], strings.Count(block, "\n") + 1, nil
}
func (d *delivery) plan(t *turn) ([]byte, error) {
	if strings.Contains(t.Prompt, "workflow node plan/S1/integrate passed: R1 green") &&
		strings.Contains(
			t.Prompt,
			"T1 [done]",
		) && strings.Contains(t.Prompt, "## Unclaimed requirements\nNone.") && !d.closed.Swap(true) {
		return []byte(
			`{"status":"done","decisions":["T1 integrated and proved R1."],"tasks":[],"outline":"The greeting is integrated.","questions":[],"actions":[],"question_calls":"","outcome":"complete","unresolvable":""}`,
		), nil
	}
	if d.planned.Swap(true) {
		return nil, errors.New("unexpected replan")
	}
	return workflow.Planner()
}
func (d *delivery) direct(ctx context.Context, t *turn) (string, error) {
	if t.Caller != sessionID {
		return "", errors.New("unexpected Director")
	}
	if strings.Contains(t.Prompt, `kind="release" id="epic:`+director.ChangeID+`:released"`) {
		t.rec.Emit(journeys.Event{Source: "director", Kind: journeys.Protocol, Name: "released"})
		return "The private publication is complete.", nil
	}
	if strings.Contains(t.Prompt, `kind="tell" id="epic:`+director.ChangeID+`:tell:`) &&
		strings.Contains(t.Prompt, director.ContractID+" v1 fulfilled") &&
		d.judged.Load() {
		t.rec.Emit(journeys.Event{Source: "director", Kind: journeys.Protocol, Name: "fulfilled"})
		return "The greeting prints hello in the published version.", nil
	}
	if d.judged.Load() &&
		strings.Contains(t.Prompt, director.ContractID+" v1, Plan 1: verify the combined delivered result.") {
		t.rec.Emit(journeys.Event{Source: "director", Kind: journeys.Protocol, Name: "stale-wake"})
		return "", nil
	}
	switch {
	case strings.Contains(t.Prompt, "verify the combined delivered result."):
		if err := d.rt.awaitProofs(ctx, t.rec); err != nil {
			return "", err
		}
		if err := director.Judge(ctx, t.call); err != nil {
			return "", err
		}
		d.judged.Store(true)
		t.rec.Emit(journeys.Event{Source: "director", Kind: journeys.Protocol, Name: "combined"})
		return "The released greeting is verified.", nil
	case strings.Contains(t.Prompt, "the owner accepted it at version 1."):
		t.rec.Emit(journeys.Event{Source: "director", Kind: journeys.Protocol, Name: "accepted-notice"})
		return "I will wait for delivery.", nil
	case strings.Contains(t.Prompt, d.prompt):
		if err := d.propose(ctx, t.call, d.rt.Repo, "controller", time.Now()); err != nil {
			return "", err
		}
		return "Review the proposed agreement and plan.", nil
	default:
		return "", errors.New("unexpected Director turn")
	}
}

func combinedReady(r *v1.DeliveryRecord) bool {
	// Each fixture Requirement needs a claim and a named project test.
	const measurements = 2
	for _, req := range r.GetRequirements() {
		runs := map[string]bool{}
		for _, p := range req.GetEvidence() {
			if p.GetApplicable() && p.GetTask() == "" &&
				(p.GetPhase() == "interaction" || p.GetPhase() == "observation") &&
				p.GetVerdict() == "holds" {
				if p.GetRun() != "" {
					runs[p.GetRun()] = true
				}
			}
		}
		if len(runs) < measurements {
			return false
		}
	}
	return len(r.GetRequirements()) > 0
}
