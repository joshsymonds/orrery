package suite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/gates"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/interpret"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/released"
	"github.com/joshsymonds/orrery/internal/journeys/witness"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
)

// The events the case adds. The observer builds each revision afresh and reads both output streams. The reviewer, the
// finding's verifier and its closure verifier each run the program in their own checkout and report what they returned.
const (
	regressionRan       = "regression-ran"
	regressionReviewed  = "regression-reviewed"
	regressionConfirmed = "regression-confirmed"
	regressionClosed    = "regression-closed"
	regressionHeld      = "regression-held"
	regressionPlanned   = "regression-planned"
	regressionHistory   = "regression-history"
	regressionNotice    = "regression-notice"
	// regressionLost is the reason the engine gives for a release review a restart ended before it answered.
	regressionLost = "review ended engine_restarted"
)

// regressionRun is what the program built at Commit printed. Of names the contribution or the reviewed candidate.
type regressionRun struct {
	Of     string `json:"of"`
	Commit string `json:"commit"`
	Stdout string `json:"stdout"`
	Stderr string `json:"stderr"`
	// Green is whether the revision's own package tests pass.
	Green bool `json:"green"`
}

// regressionVerdict is one answered review, with every claim it raised.
type regressionVerdict struct {
	Base   string   `json:"base"`
	Commit string   `json:"commit"`
	Claims []string `json:"claims"`
}

type regressionPlay struct {
	*delivery
	held, resumed atomic.Bool
}

func (r *regressionPlay) play(ctx context.Context, t *turn) (string, error) {
	var raw []byte
	var err error
	if t.role != "director" {
		if err := r.noPublication(ctx); err != nil {
			return "", err
		}
	}
	switch {
	case t.role == "planner":
		raw, err = r.plan(t)
	case t.role == workflow.Writer:
		raw, err = r.write(ctx, t)
	case t.role == regressionRole:
		raw, err = r.review(ctx, t)
	case t.role == workflow.Judge && findingHeldTo(t, build.VerifierSchema):
		raw, err = r.confirm(t)
	case t.role == workflow.Judge && findingHeldTo(t, interpret.ClosureSchema):
		raw, err = r.close(t)
	case t.role == workflow.Judge && ordinaryReviewPrompt(t.Prompt):
		p, parseErr := parseOrdinaryReview(t.Prompt)
		if parseErr != nil {
			return "", parseErr
		}
		raw, err = reviewWithChanges(ctx, t, p, r.changes)
	case t.role == "director" && strings.Contains(t.Prompt, combinedPrompt):
		candidate, approvedErr := approvedCandidate(t.rec.Snapshot())
		if approvedErr != nil || r.judged.Load() {
			return "", errors.New("missing fresh review")
		}
		if err := released.Published(ctx, findingHome, candidate); err != nil {
			return "", err
		}
		return r.ordinaryFulfill(ctx, t)
	default:
		if t.role == "director" && r.held.Load() {
			notices := []string{regressionLost, "release resumed at step 1,"}
			if claims := regressionRaised(t.rec.Snapshot()); len(claims) == 2 {
				notices = append(notices, "the release goes back to planning for a change to the candidate: "+
					"the release reviewer refused the candidate: "+claims[1])
			}
			for _, notice := range notices {
				if strings.Contains(html.UnescapeString(t.Prompt), notice) {
					moveFact(t, regressionNotice, notice)
					return "The planner decides how the release recovers.", nil
				}
			}
		}
		return r.standard(ctx, t)
	}
	t.Structured = raw
	return string(raw), err
}

// plan commissions both contributions, then one correction for each finding, and resumes the release whose review the
// restart ended. The prompt that asks for a correction must carry the finding it answers. Any other turn is refused.
func (r *regressionPlay) plan(t *turn) ([]byte, error) {
	if !r.planned.Swap(true) {
		moveFact(t, regressionPlanned, "contributions")
		return regressionContributions()
	}
	events := t.rec.Snapshot()
	if r.held.Load() && len(regressionRaised(events)) == 1 && !r.resumed.Swap(true) {
		// The lost review said nothing about the candidate, so the same candidate is reviewed again.
		if !strings.Contains(t.Prompt, ": "+regressionLost+"\n") || !strings.Contains(t.Prompt, "Class: release_step") {
			moveFact(t, "unexpected-plan", t.Prompt)
			return nil, errors.New("the planner was not told how the release stopped")
		}
		moveFact(t, regressionPlanned, "resume")
		const why = "The restart lost the release review before it answered. Review the same candidate again."
		return json.Marshal(map[string]any{
			"status": "done", "decisions": []string{why}, "tasks": []any{}, "questions": []any{}, "outcome": "complete",
			"actions": []map[string]string{{"kind": "resume_release", "args": "{}", "reason": why}},
		})
	}
	for i, e := range regressionEdits()[1:] {
		if movedHead(events, "written-"+e.task) != "" {
			continue
		}
		claims := regressionRaised(events)
		if len(claims) != i+1 || !strings.Contains(t.Prompt, claims[i]) {
			moveFact(t, "unexpected-plan", t.Prompt)
			return nil, errors.New("the planner was asked for a correction without its finding")
		}
		moveFact(t, regressionPlanned, e.task)
		return regressionPlan("Correct the finding in the declaration it names: "+claims[i], e.assignment())
	}
	moveFact(t, "unexpected-plan", t.Prompt)
	return nil, errors.New("unexpected replan")
}

// regressionRaised returns every claim the reviewer raised, in order.
func regressionRaised(events []journeys.Event) []string {
	var claims []string
	for _, e := range events {
		var v regressionVerdict
		if e.Name == regressionReviewed && json.Unmarshal(e.Data, &v) == nil {
			claims = append(claims, v.Claims...)
		}
	}
	return claims
}

var regressionTask = regexp.MustCompile(`(?m)^You implement task (T\d+) of epic `)

func (r *regressionPlay) write(ctx context.Context, t *turn) ([]byte, error) {
	m := regressionTask.FindStringSubmatch(t.Prompt)
	if m == nil {
		return nil, errors.New("the writer's brief names no task")
	}
	files := map[string]string{
		workflow.GreetingFile: regressionGreeting,
		workflow.TestFile:     r.files[regressionWitness] + fanoutExample,
	}
	var err error
	if m[1] == "T1" {
		const capture = "Capture: /usr/bin/env go test -overlay=greeting-overlay.json -count=1 -v -run '^TestGreeting$' ."
		_, err = readCaptureBrief(t.Prompt, capture, workflow.TestName)
	} else {
		i := slices.IndexFunc(regressionEdits(), func(e regressionEdit) bool { return e.task == m[1] })
		if i < 0 {
			return nil, errors.New("unexpected task")
		}
		e := regressionEdits()[i]
		files = map[string]string{diagnosticFile: e.source, diagnosticTest: e.test}
		capture := "Capture: /usr/bin/env go test -overlay=" + e.overlay() + " -count=1 -v -run '^TestDiagnostic$' ."
		_, err = readCaptureBrief(t.Prompt, capture, "TestDiagnostic")
	}
	if err != nil {
		return nil, err
	}
	for name, content := range files {
		if _, err = t.call([]byte(content), "tee", "--", name); err != nil {
			return nil, err
		}
		if _, err = fanoutGit(t, "add", "--", name); err != nil {
			return nil, err
		}
	}
	if _, err = fanoutGit(t, "commit", "-qm", "Write "+m[1]); err != nil {
		return nil, err
	}
	commit, err := fanoutGit(t, "rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	if err := r.observe(ctx, t, m[1], commit); err != nil {
		return nil, err
	}
	moveFact(t, "written-"+m[1], commit)
	if m[1] == "T2" {
		// Both were written on the agreed base. Land them one at a time, so each batch passes the mandatory gate.
		if err := awaitReport(ctx, t, "written-T1"); err != nil {
			return nil, err
		}
		change := &sibling{detour: &detour{delivery: r.delivery}}
		if _, err = change.awaitLanded(ctx, movedHead(t.rec.Snapshot(), "written-T1")); err != nil {
			return nil, err
		}
	}
	return []byte(`{"status":"done"}`), nil
}

// observe builds commit in a new directory outside every participant and reads both of the program's streams.
func (r *regressionPlay) observe(ctx context.Context, t *turn, of, commit string) (err error) {
	dir, err := os.MkdirTemp(findingHome, "regression-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	export, err := findingGitHost().Git(ctx, hostexec.GitCall{
		Dir: r.rt.Repo, Args: []string{"archive", "--format=tar", commit},
	})
	if err != nil {
		return errors.New("cannot export the observed revision")
	}
	checkout, bin := filepath.Join(dir, "checkout"), filepath.Join(dir, "greeting")
	if err := findingExtract(export, checkout); err != nil {
		return err
	}
	host := hostexec.NewLocal()
	command := func(argv ...string) (string, error) {
		out, runErr := host.Command(ctx, hostexec.CommandCall{Dir: checkout, Argv: argv})
		return string(out), runErr
	}
	if _, err = command("/work/bin/real-go", "build", "-buildvcs=false", "-o", bin, "."); err != nil {
		return err
	}
	run := regressionRun{Of: of, Commit: commit}
	if run.Stdout, err = command(bin); err != nil {
		return err
	}
	if run.Stderr, err = command("sh", "-c", `"$1" 2>&1 >/dev/null`, "sh", bin); err != nil {
		return err
	}
	_, failed := command("/work/bin/real-go", "test", "-count=1", "./...")
	run.Green = failed == nil
	return routeEmit(t.rec, journeys.Event{
		Source: "observer", Kind: journeys.Proof, Name: regressionRan, Phase: "end", Outcome: "ok",
		Role: t.role, Attempt: t.Attempt,
	}, run)
}

// regressionStreams runs the program in the participant's own checkout, which must be at commit.
func regressionStreams(t *turn, commit string) (stdout, stderr string, err error) {
	head, err := fanoutGit(t, "rev-parse", "HEAD")
	if err != nil || head != commit {
		return "", "", errors.New("the reviewer's checkout is not the revision under review")
	}
	const run = "/work/bin/real-go run -buildvcs=false . "
	out, err := t.run("sh", "-c", run+"2>/dev/null")
	if err != nil {
		return "", "", err
	}
	diagnostics, err := t.run("sh", "-c", run+"2>&1 >/dev/null")
	return string(out), string(diagnostics), err
}

// regressionFinding is the claim an assertion's failure makes. It names the revision and stream it was seen on.
func regressionFinding(commit, stream, got, want string) string {
	return fmt.Sprintf("At %s the program writes %q to %s, want %q.", commit, got, stream, want)
}

func (r *regressionPlay) review(ctx context.Context, t *turn) ([]byte, error) {
	base, commit, count, err := t.reviewRange()
	if err != nil || count != 2 || !findingHeldTo(t, gates.VerdictSchema) ||
		!strings.Contains(t.Prompt, "\n1. must: "+regressionStdout+"\n2. must: "+regressionStderr) {
		return nil, errors.New("missing the terminal review's range or assertions")
	}
	// Only the first correction is written when its own combined revision is reviewed. Lose that review unanswered.
	events := t.rec.Snapshot()
	if movedHead(events, "written-T3") != "" && movedHead(events, "written-T4") == "" && !r.held.Swap(true) {
		t.Hold = true
		t.afterHold = func() { moveFact(t, regressionHeld, commit) }
		return nil, nil
	}
	if err := r.observe(ctx, t, "candidate", commit); err != nil {
		return nil, err
	}
	stdout, stderr, err := regressionStreams(t, commit)
	if err != nil {
		return nil, err
	}
	results, findings, claims := []map[string]string{}, []map[string]string{}, []string{}
	for i, s := range []struct{ name, got, want string }{
		{"standard output", stdout, findingHello}, {"standard error", stderr, ""},
	} {
		result := map[string]string{"result": "holds", "evidence": fmt.Sprintf("%s was %q.", s.name, s.got)}
		if s.got != s.want {
			claim := regressionFinding(commit, s.name, s.got, s.want)
			claims = append(claims, claim)
			result = map[string]string{"result": "fails", "evidence": claim}
			findings = append(findings, map[string]string{
				"claim": claim, "citation": fmt.Sprintf("#%d", i+1), "location": diagnosticFile + ":9",
				"evidence": result["evidence"], "verify_by": "Run the program at " + commit + " and read each stream.",
			})
		}
		results = append(results, result)
	}
	raw, err := json.Marshal(map[string]any{
		"status": "done", "findings": findings, "observations": []any{}, "missing_evidence": []string{},
		"test_runner_requests": []any{}, "results": results,
	})
	if err != nil {
		return nil, err
	}
	outcome := "holds"
	if len(claims) > 0 {
		outcome = "fails"
	}
	return raw, routeEmit(t.rec, journeys.Event{
		Source: "reviewer", Kind: journeys.Proof, Name: regressionReviewed, Phase: "end", Outcome: outcome,
		Role: t.role, Attempt: t.Attempt,
	}, regressionVerdict{Base: base, Commit: commit, Claims: claims})
}

// confirm reproduces the assigned finding at the revision it was raised on.
func (r *regressionPlay) confirm(t *turn) ([]byte, error) {
	m := findingVerifying.FindStringSubmatch(t.Prompt)
	if m == nil {
		return nil, errors.New("the verifier's prompt names no change")
	}
	stdout, _, err := regressionStreams(t, m[2])
	if err != nil {
		return nil, err
	}
	claim := regressionFinding(m[2], "standard output", stdout, findingHello)
	if stdout == findingHello || !strings.Contains(t.Prompt, "\nFinding "+regressionFirst+": "+claim+"\n") {
		return nil, errors.New("the verifier cannot reproduce its assigned finding")
	}
	moveFact(t, regressionConfirmed, m[2])
	return json.Marshal(map[string]string{"status": "done", "result": "confirmed", "evidence": claim})
}

// close judges only the first finding. What the correction did to standard error is another reviewer's to raise.
func (r *regressionPlay) close(t *turn) ([]byte, error) {
	m := findingVerifying.FindStringSubmatch(t.Prompt)
	if m == nil || !strings.Contains(t.Prompt, "\nFinding "+regressionFirst+": ") {
		return nil, errors.New("the closure names no change or another finding")
	}
	stdout, stderr, err := regressionStreams(t, m[2])
	if err != nil {
		return nil, err
	}
	result := "closed"
	if stdout != findingHello {
		result = "open"
	}
	moveFact(t, regressionClosed, m[2])
	return json.Marshal(map[string]string{
		"status": "done", "result": result,
		"evidence": fmt.Sprintf("At %s standard output is %q and standard error is %q.", m[2], stdout, stderr),
	})
}

// changes requires the greeting and the last correction, the terminal duty and a fast-forward.
func (r *regressionPlay) changes(call witness.Call, b ordinaryBrief) ([]ordinaryChallenge, error) {
	if b.Origin != b.AgreementBase || len(b.EpicReviews) != 0 || len(b.Skips) != 0 || !ordinaryReceipts(b.BeforeAfter) {
		return nil, errors.New("unexpected release scope, borrowed review or missing before and after results")
	}
	if _, err := call(nil, "git", "merge-base", "--is-ancestor", b.Origin, b.Candidate); err != nil {
		return nil, err
	}
	names, err := call(nil, "git", "diff", "--name-only", "--no-renames", b.Origin, b.Candidate, "--")
	if err != nil || !slices.Equal(strings.Fields(string(names)), regressionPaths()) {
		return nil, errors.New("unexpected diff")
	}
	last := regressionEdits()[2]
	for path, want := range map[string]string{
		workflow.GreetingFile: regressionGreeting, workflow.TestFile: r.files[regressionWitness] + fanoutExample,
		diagnosticFile: last.source, diagnosticTest: last.test,
	} {
		got, showErr := call(nil, "git", "show", b.Candidate+":"+path)
		if showErr != nil || string(got) != want {
			return nil, errors.New("the candidate lacks the greeting or its last correction")
		}
	}
	const seen = "The diff holds the greeting, and diagnostics are discarded unless GREETING_DEBUG is set."
	return []ordinaryChallenge{
		{Source: "agreement", Duty: "conformance", Challenge: "Is the greeting delivered?", Finding: seen},
		{Source: "risk", Duty: "security", Challenge: "Does anything else change?", Finding: seen},
		{Source: "risk", Duty: "performance", Challenge: "Is there new work?", Finding: "One environment read."},
		{Source: "risk", Duty: regressionReviewer, Challenge: "Are both streams as asserted?", Finding: seen},
		{
			Source:    "destination",
			Duty:      "release",
			Challenge: "Is it a fast-forward?",
			Finding:   "Git confirmed ancestry.",
		},
		{Source: "before-after", Duty: "assurance", Challenge: "Did it fail and pass?", Finding: b.BeforeAfter},
	}, nil
}

// interrupt loses the held review: neither its process nor the controller survives.
func (r *regressionPlay) interrupt(ctx context.Context, rec journeys.Recorder) error {
	e, err := rec.Await(ctx, func(e journeys.Event) bool { return e.Name == regressionHeld || jointTurnFailed(e) })
	if err != nil || e.Name != regressionHeld {
		return errors.New("the corrected revision never reached its independent review")
	}
	for _, name := range []string{blockedNodeName, blockedDaemonName} {
		if err := r.rt.Stop(ctx, name); err != nil {
			return err
		}
	}
	if err := r.noPublication(ctx); err != nil {
		return err
	}
	for _, name := range []string{blockedDaemonName, blockedNodeName} {
		if err := r.rt.Restart(ctx, name); err != nil {
			return err
		}
	}
	return nil
}

// regressionRecord is what the owner reads about the reviewer after the delivery is fulfilled, and each mandatory gate
// the engine ran, as the commit it checked and its exit.
type regressionRecord struct {
	Ledger   []*v1.EpicLedgerFinding `json:"ledger"`
	Releases []*v1.EpicReleaseRun    `json:"releases"`
	Gates    []string                `json:"gates"`
	Released string                  `json:"released"`
}

func (r *regressionPlay) history(ctx context.Context, rec journeys.Recorder) error {
	resp, err := r.rt.client.Epics.Get(ctx, connect.NewRequest(&v1.EpicsGetRequest{Id: director.ChangeID}))
	if err != nil {
		return err
	}
	got := regressionRecord{Ledger: resp.Msg.GetLedger()}
	gated, err := os.ReadDir(mergeGateDir)
	if err != nil {
		return err
	}
	for _, entry := range gated {
		raw, readErr := os.ReadFile(filepath.Join(mergeGateDir, entry.Name()))
		if readErr != nil {
			return readErr
		}
		got.Gates = append(got.Gates, string(raw))
	}
	for _, run := range resp.Msg.GetReleases() {
		if run.GetPart() == "review" {
			got.Releases = append(got.Releases, run)
		}
	}
	refs, err := originHeads(ctx)
	if err != nil {
		return err
	}
	got.Released, _, _ = strings.Cut(refs, " ")
	if !findingCommitID.MatchString(got.Released) ||
		refs != got.Released+" refs/heads/main\n"+got.Released+" refs/heads/published\n" {
		return errors.New("private main and published refs disagree")
	}
	return routeEmit(rec, journeys.Event{
		Source: "owner", Kind: journeys.Protocol, Name: regressionHistory, Phase: "end", Outcome: "ok",
	}, got)
}
