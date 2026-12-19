package suite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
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

func newDelivery() *delivery {
	d := &delivery{
		prompt:  director.Prompt,
		propose: director.Propose,
		rt:      &runtime{nativeStepRole: "orrery-reviewer-integration"},
		files:   project.Files(),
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
	return d
}

// Variants share the same entry, authorization and release checks. They can
// change the project inputs or supply a different scripted participant.
func (d *delivery) scenario() journeys.Scenario {
	rt := d.rt
	const notice = "ordinary-acceptance"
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
				return fixture.StartProject(ctx, rec, d.files)
			})
		},
		Actor: func(ctx context.Context, rec journeys.Recorder) error {
			if err := d.rememberOrigin(ctx); err != nil {
				return err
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
			accepted, readErr := owner.Read(ctx, rt.client, director.DesignID)
			if readErr != nil || accepted.GetAcceptedPlan() != 1 || accepted.GetOwnerVersion() != 1 {
				return errors.New("owner acceptance missing")
			}
			rec.Emit(journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: notice})
			return d.finish(ctx, rec)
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
							Pass: e.Source == "owner" && e.Kind == journeys.Protocol,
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
		if e.Name == "combined" && e.Source == "director" {
			judged = true
		}
		return e.Name == "turn" && e.Phase == "end" && (e.Outcome != "ok" || e.Role == "director" && judged)
	})
	if err != nil || event.Outcome != "ok" {
		return errors.New("delivery participant failed")
	}
	if err := rt.ordinaryIdle(ctx, rec); err != nil {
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
	// Inspect the first independent release review, including held reviews and custom peers.
	if t.role == "verifier" && ordinaryReviewPrompt(t.Prompt) && !d.inspected.Swap(true) {
		if err := inspect(ctx, d.rt, t.rec, t); err != nil {
			return "", err
		}
	}
	if d.participant != nil {
		return d.participant(ctx, t)
	}
	return d.standard(ctx, t)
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
func (d *delivery) direct(ctx context.Context, t *turn) (string, error) {
	if t.Caller != sessionID || !strings.Contains(t.Prompt, d.prompt) {
		return "", errors.New("unexpected Director request")
	}
	if err := d.propose(ctx, t.call, d.rt.Repo, "controller", time.Now()); err != nil {
		return "", err
	}
	return "Review the proposed agreement and plan.", nil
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
