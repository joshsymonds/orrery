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
	"sync/atomic"

	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/encoding/prototext"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/inotify"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/released"
)

// The claim reporter needs a reference output from the candidate checkout.
// It can run the usual test only once that input arrives on the private target.
// The independent named-test recipe still measures the original candidate.
const (
	blockedReporter  = "scripts/proofreport/main.go"
	blockedMissing   = "missing greeting reference"
	blockedReference = "greeting.want"
	// blockedAsk starts the instruction ProofModel.Decide gives a recovery judgment.
	blockedAsk = "Choose one action. resume observes the same attempt again."
	// blockedCause is the interruption runDriver.settle names when members stay unresolved.
	blockedCause = "unresolved members"
	// blockedUnavailable is how a recovery request's history shows a member the reporter did not measure.
	blockedUnavailable = "accepted-claim=OUTCOME_UNAVAILABLE"
	// blockedNodeName is the controller's node, stopped and started around the daemon as the restart journey does.
	blockedNodeName = "node"
)

// blockedTrigger is a planner prompt's line for a proof handback (store handBack, planner triggerLines), with the
// retired attempt.
var blockedTrigger = regexp.MustCompile(
	`(?m)^- proof-recovery/\S+: Proof attempt (\S+) retired with unresolved members`,
)

// Use the project's normal unavailable result. Discovery and the real command
// still run through the reviewed reporter, with the reference in the Git tree.
func blockedProject(files map[string]string) error {
	const capture = `if problem := untrusted(c.Argv); problem != "" {`
	src := files[blockedReporter]
	if strings.Count(src, capture) != 1 {
		return errors.New("blockedproof: expected one claim capture")
	}
	guard := fmt.Sprintf(`if ref, err := os.ReadFile(filepath.Join(req.Root, %q)); err != nil || string(ref) != %q {
        detail = %q
    } else `, blockedReference, "hello\n", blockedMissing)
	// Record the execution checkout before running. Its removal follows
	// durable retention, even when assessment needs no further discovery.
	const marker = `if [[ $1 == run && $2 == greeting && ! -L /work/home/greeting-run ]]; then
    ln -s "$PWD" /work/home/greeting-run
fi
`
	files["scripts/proof"] = strings.Replace(files["scripts/proof"], "exec go run", marker+"exec go run", 1)
	files[blockedReporter] = strings.Replace(src, capture, guard+capture, 1)
	return nil
}

type blockedRun struct {
	d                            *delivery
	restarted                    chan struct{}
	recovered                    atomic.Bool
	blockedNotice, resumedNotice atomic.Bool
	handed                       atomic.Pointer[string]
	candidate                    atomic.Pointer[string]
}

func (b *blockedRun) play(ctx context.Context, t *turn) (string, error) {
	switch {
	case t.role == "verifier" && strings.Contains(t.Prompt, blockedAsk):
		return b.judge(ctx, t)
	case t.role == "planner" && b.d.planned.Load():
		return b.replan(ctx, t)
	case t.role == "director" && failureNotice(t.Prompt) && strings.Contains(t.Prompt, "release proof"):
		if b.blockedNotice.Swap(true) {
			return "", errors.New("blockedproof: repeated failure notice")
		}
		return "Publication is blocked. The planner must restore the missing reference and recheck the candidate.", nil
	case t.role == "director" && failureNotice(t.Prompt) && b.recovered.Load() && strings.Contains(t.Prompt, "release resumed at step 1,"):
		if b.resumedNotice.Swap(true) {
			return "", errors.New("blockedproof: repeated resume notice")
		}
		return "The release has resumed. I will check the combined delivery after publication.", nil
	case t.role == "integrator":
		events := t.rec.Snapshot()
		prior := b.candidate.Load()
		moved := movedHead(events, "target-advanced")
		if prior == nil || moved == "" || !b.recovered.Load() {
			return "", errors.New("blockedproof: merge without recovery")
		}
		return blockedNeighbor().mergeInto(t, *prior, moved, *prior+" 0")
	case t.role == "verifier" && b.recovered.Load():
		events := t.rec.Snapshot()
		prior := b.candidate.Load()
		merged := movedHead(events, "merge-commit")
		if prior == nil || merged == "" || merged == *prior ||
			!observedGateResults(mergeGateDir, *prior+" 0", merged+" 0") {
			return "", errors.New("blockedproof: missing independent gate on corrected merge")
		}
		moveFact(t, "merge-checked", merged)
		return b.d.reviewNeighbor(ctx, t, *prior, movedHead(events, "target-advanced"), merged, blockedNeighbor())
	case t.role == "director" && strings.Contains(t.Prompt, combinedPrompt):
		events := t.rec.Snapshot()
		head, err := blockedApproval(events)
		if err != nil {
			return "", err
		}
		if err := released.Published(ctx, findingHome, head); err != nil {
			return "", err
		}
		if err := b.d.checkMetrics(t); err != nil {
			return "", err
		}
		return b.d.ordinaryFulfill(ctx, t)
	}
	return b.d.standard(ctx, t)
}

func blockedNeighbor() neighborChange {
	return neighborChange{file: blockedReference, content: "hello\n"}
}

// Cancellation releases the named test from the review group. Its verdict
// on the original candidate cannot stand in for either merged obligation.
func blockedApproval(events []journeys.Event) (string, error) {
	var reviews []journeys.Event
	var order []string
	for _, e := range events {
		switch e.Name {
		case ordinaryReviewEvent:
			reviews = append(reviews, e)
			order = append(order, e.Name)
		case "blocked-candidate", "merge-checked":
			order = append(order, e.Name)
		}
	}
	if !slices.Equal(order, []string{"blocked-candidate", ordinaryReviewEvent, "merge-checked", ordinaryReviewEvent}) {
		return "", errors.New("blockedproof: expected one initial review and a fresh review after the merge gate")
	}
	first, last := reviews[0], reviews[1]
	var before, after ordinaryReviewed
	prior := movedHead(events, "blocked-candidate")
	if first.Source != "reviewer" || first.Role != "verifier" || first.Kind != journeys.Proof ||
		first.Outcome != ordinaryApproved || first.Attempt == "" || prior == "" ||
		json.Unmarshal(first.Data, &before) != nil || before.Candidate != prior || len(before.Blocking) != 0 ||
		!slices.Equal(
			before.Claims,
			[]string{"greeting-test"},
		) || len(before.Observations) != 1 || before.Observations[0] == "" {
		return "", errors.New("blockedproof: expected only the named test to have evidence at the blocked release")
	}
	if last.Attempt == "" || first.Attempt == last.Attempt || json.Unmarshal(last.Data, &after) != nil ||
		len(after.Observations) != 2 || slices.Contains(after.Observations, before.Observations[0]) ||
		after.Observations[0] == after.Observations[1] || slices.Contains(after.Observations, "") {
		return "", errors.New("blockedproof: corrected release needs a fresh process and both observations")
	}
	head, err := approvedCandidate(reviews[1:])
	if err != nil || head == before.Candidate || head != movedHead(events, "merge-checked") {
		return "", errors.New("blockedproof: corrected merge lacks approval")
	}
	return head, nil
}

// judge rules on a recovery request from what it shows: a member the reporter did not measure, which no rerun of the
// same capture changes.
func (b *blockedRun) judge(ctx context.Context, t *turn) (string, error) {
	r, cause, err := blockedRequest(t.Prompt)
	if err != nil {
		return "", err
	}
	if cause != blockedCause || !strings.Contains(t.Prompt, blockedUnavailable) ||
		!strings.Contains(t.Prompt, blockedMissing) {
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
	if !b.candidate.CompareAndSwap(nil, &r.Candidate) {
		return "", errors.New("blockedproof: repeated recovery verifier")
	}
	moveFact(t, "blocked-candidate", r.Candidate)
	// The holder survives both restarts. Block the scripted reply until the
	// controller can adopt it. A second verifier must never be necessary.
	t.rec.Emit(e)
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-b.restarted:
	}
	t.Structured, err = json.Marshal(map[string]any{
		"status":        "done",
		"action":        blockedCancel,
		"uncertainties": []string{},
		"reason": fmt.Sprintf(
			"Attempt %s lacks the greeting reference. Cancel and return to planning to obtain greeting.want before retrying.",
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
	receiver := rec.GetRequest().GetReceiver()
	candidate := receiver.GetScope().GetCandidate()
	if receiver.GetPhase() != "claim" || receiver.GetObligation() != "accepted-claim" || receiver.GetTask() != "" ||
		!findingCommitID.MatchString(candidate) || rec.GetId() == "" || recovery.GetAttemptId() == "" {
		return blockedRuling{}, "", errors.New("blockedproof: expected an identified release claim")
	}
	return blockedRuling{
		Request:   rec.GetId(),
		Attempt:   recovery.GetAttemptId(),
		Candidate: candidate,
	}, recovery.GetInterruption(), nil
}

// Retirement and stopping the release are separate writes. If the handoff
// arrives first, acknowledge it and wait for the release park before resuming.
func (b *blockedRun) replan(ctx context.Context, t *turn) (string, error) {
	matches := blockedTrigger.FindAllStringSubmatch(t.Prompt, -1)
	if len(matches) > 0 {
		attempt := matches[0][1]
		if len(matches) != 1 || !b.handed.CompareAndSwap(nil, &attempt) {
			return "", errors.New("blockedproof: repeated handoff")
		}
		t.rec.Emit(
			journeys.Event{
				Source:  blockedSource,
				Kind:    journeys.Protocol,
				Name:    blockedHandoff,
				Phase:   "end",
				Role:    t.role,
				Attempt: t.Attempt,
				Outcome: "ok",
				Data:    []byte(attempt),
			},
		)
	}
	attempt := b.handed.Load()
	if attempt == nil || b.recovered.Load() {
		return "", errors.New("blockedproof: unexpected planner turn")
	}
	actions := []map[string]string{}
	why := "Claim attempt " + *attempt + " needs greeting.want before publication."
	if strings.Contains(t.Prompt, "Class: release_step") {
		if err := b.d.noPublication(ctx); err != nil {
			return "", err
		}
		rev, pushErr := blockedNeighbor().advanceDestination(ctx, *b.d.initial.Load())
		if pushErr != nil {
			return "", pushErr
		}
		moveFact(t, "target-advanced", rev)
		why += " The reference arrived on main at " + rev + ". Resume with the checked merge."
		actions = append(actions, map[string]string{"kind": "resume_release", "args": "{}", "reason": why})
		b.d.inspected.Store(false)
		b.recovered.Store(true)
		t.rec.Emit(
			journeys.Event{
				Source:  blockedSource,
				Kind:    journeys.Protocol,
				Name:    blockedRecovery,
				Phase:   "end",
				Role:    t.role,
				Attempt: t.Attempt,
				Outcome: "ok",
				Data:    []byte(*attempt),
			},
		)
	}
	var err error
	t.Structured, err = json.Marshal(map[string]any{
		"status": "done", "decisions": []string{why}, "tasks": []any{},
		"questions": []any{}, "actions": actions, "outcome": "complete",
	})
	return string(t.Structured), err
}

// restart is the actor after the owner's Begin. It waits for the held recovery judgment, restarts the controller as
// the restart journey does, node around daemon, and then verifies the delivery and its publication.
func (b *blockedRun) restart(ctx context.Context, rec journeys.Recorder) error {
	e, err := rec.Await(ctx, func(e journeys.Event) bool {
		return e.Source == blockedSource && e.Name == blockedJudgment ||
			e.Source == "director" && e.Name == "combined" ||
			e.Name == "turn" && e.Phase == "end" && e.Outcome != "ok"
	})
	if err != nil {
		return err
	}
	if e.Name != blockedJudgment || e.Outcome != blockedHeld {
		return fmt.Errorf("blockedproof: %s %s %s came before a held recovery", e.Source, e.Name, e.Outcome)
	}
	if err := awaitGreetingReview(ctx); err != nil {
		return err
	}
	for _, name := range []string{blockedNodeName, blockedDaemonName} {
		if err := b.d.rt.Stop(ctx, name); err != nil {
			return err
		}
	}
	if err := b.d.noPublication(ctx); err != nil {
		return err
	}
	for _, name := range []string{blockedDaemonName, blockedNodeName} {
		if err := b.d.rt.Restart(ctx, name); err != nil {
			return err
		}
	}
	close(b.restarted)
	if err := b.d.rt.verifyDelivery(ctx, rec); err != nil {
		return err
	}
	return gateFacts(ctx, b.d.rt, rec)
}

// The unavailable claim and greeting run concurrently. Interrupt the
// pending judgment after the named test has left its execution checkout.
func awaitGreetingReview(ctx context.Context) error {
	watch, err := inotify.New()
	if err != nil {
		return err
	}
	defer watch.Close()
	stop := context.AfterFunc(ctx, func() { _ = watch.Close() })
	defer stop()
	const home = "/work/home"
	if _, err = watch.Add(home, unix.IN_CREATE); err != nil {
		return err
	}
	for {
		dir, readErr := os.Readlink(home + "/greeting-run")
		if readErr == nil {
			_, err = watch.Add(dir, unix.IN_DELETE_SELF)
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
		} else if !errors.Is(readErr, os.ErrNotExist) {
			return readErr
		}
		if _, err = watch.Read(); err != nil {
			return err
		}
	}
}
