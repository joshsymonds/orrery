package suite

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/owner"
	"github.com/joshsymonds/orrery/internal/journeys/released"
)

const (
	ordinaryMoveCase = "ordinary-move"
	brokenMergeCase  = "ordinary-move-failure"
)

type neighborChange struct {
	file, content string
}

func neighbor(broken bool) neighborChange {
	if !broken {
		return neighborChange{"neighbor.txt", "independently delivered\n"}
	}
	return neighborChange{"neighbor_test.go", `package main
import "testing"

func TestNeighbor(t *testing.T) {
 if greeting() != "before" { t.Fatal("neighbor still expects before") }
}
`}
}

// Change the actual private Git destination from a separate checkout after the
// reviewer reads the diff and receipts but before its answer reaches orreryd.
func (n neighborChange) advanceDestination(ctx context.Context, base string) (string, error) {
	clone := filepath.Join(findingHome, "neighbor")
	git := func(dir string, argv ...string) (string, error) {
		out, err := findingGitHost().Git(ctx, hostexec.GitCall{Dir: dir, Args: argv})
		if err != nil {
			return "", fmt.Errorf("neighbor %s: %w", argv[0], err)
		}
		return strings.TrimSpace(string(out)), nil
	}
	if _, err := git(
		findingHome,
		"clone",
		"-q",
		"--branch",
		"main",
		filepath.Join(findingHome, "origin.git"),
		clone,
	); err != nil {
		return "", err
	}
	if rev, err := git(clone, "rev-parse", "HEAD"); err != nil || rev != base {
		return "", errors.New("neighbor did not start from original main")
	}
	if err := os.WriteFile(filepath.Join(clone, n.file), []byte(n.content), 0600); err != nil {
		return "", err
	}
	if _, err := git(clone, "add", "--", n.file); err != nil {
		return "", err
	}
	if _, err := git(
		clone,
		"-c",
		"user.name=Neighbor",
		"-c",
		"user.email=neighbor@example.invalid",
		"commit",
		"-qm",
		"Deliver independent change",
	); err != nil {
		return "", err
	}
	if _, err := git(clone, "push", "-q", "origin", "HEAD:refs/heads/main"); err != nil {
		return "", err
	}
	return git(clone, "rev-parse", "HEAD")
}

var moveWorktree = regexp.MustCompile("(?m)^Worktree: (.+)$")
var moveMessage = regexp.MustCompile("(?m)^Commit message: (.+)$")

func moveFact(t *turn, name, id string) {
	t.rec.Emit(
		journeys.Event{
			Source:  "observer",
			Kind:    journeys.Proof,
			Name:    name,
			Role:    t.role,
			Attempt: t.Attempt,
			Outcome: "ok",
			Data:    []byte(id),
		},
	)
}

func movedHead(events []journeys.Event, name string) string {
	var head string
	for _, e := range events {
		if e.Source == "observer" && e.Name == name {
			if head != "" || e.Outcome != "ok" || !findingCommitID.Match(e.Data) {
				return ""
			}
			head = string(e.Data)
		}
	}
	return head
}

func (n neighborChange) finishMerge(t *turn, origin string) (string, error) {
	wt := moveWorktree.FindStringSubmatch(t.Prompt)
	msg := moveMessage.FindStringSubmatch(t.Prompt)
	candidate, err := approvedCandidate(t.rec.Snapshot())
	if err != nil || wt == nil || msg == nil || !fanoutSchema(t, "Release integrator return") {
		return "", errors.New("missing release merge inputs")
	}
	git := func(args ...string) (string, error) { return fanoutGit(t, append([]string{"-C", wt[1]}, args...)...) }
	if conflict, err := git("ls-files", "-u"); err != nil || conflict != "" {
		return "", errors.New("unexpected merge conflict")
	}
	if paths, err := git("diff", "--cached", "--name-only", "HEAD", "--"); err != nil || paths != n.file {
		return "", errors.New("unexpected merge delta")
	}
	if _, err := git("commit", "-q", "-m", msg[1]); err != nil {
		return "", err
	}
	parents, err := git("show", "-s", "--format=%H %P", "HEAD")
	head, both, _ := strings.Cut(parents, " ")
	if err != nil || both != candidate+" "+origin || !findingCommitID.MatchString(head) {
		return "", errors.New("wrong merge parents")
	}
	moveFact(t, "merge-commit", head)
	out, err := t.run("env", "-C", wt[1], "/bin/orrery", "command", "run", "--limit", "437", "--", "scripts/check")
	status, commit, result := "done", head, "All Go tests passed on "+head
	if err != nil {
		if !strings.Contains(string(out), "--- FAIL: TestNeighbor") {
			return "", err
		}
		moveFact(t, "merge-failed", head)
		status, commit, result = "blocked", "", "TestNeighbor failed on "+head+". The neighboring change still expects before."
	} else {
		moveFact(t, "merge-checked", head)
	}
	raw, err := json.Marshal(map[string]any{
		"status":        status,
		"commit":        commit,
		"resolutions":   []string{},
		"other_changes": []string{},
		"unresolved":    []string{},
		"reviews":       []string{},
		"checks":        []map[string]string{{"command": "scripts/check", "result": result}},
		"gates": []map[string]any{
			{"gate": "check", "run": true, "reason": "Mandatory on the combined candidate."},
		},
		"evidence": "The merge only adds " + n.file + " to the reviewed greeting. " + result,
	})
	if err != nil {
		return "", err
	}
	t.Structured = raw
	return string(raw), observeParticipant(t, string(raw))
}

func (d *delivery) movingParticipant(n neighborChange, broken bool) script {
	return func(ctx context.Context, t *turn) (string, error) {
		events := t.rec.Snapshot()
		moved := movedHead(events, "target-advanced")
		if moved == "" {
			answer, err := d.ordinaryParticipant(ctx, t)
			if err != nil || t.role != "verifier" {
				return answer, err
			}
			if _, err := approvedCandidate(t.rec.Snapshot()); err != nil {
				return "", err
			}
			rev, err := n.advanceDestination(ctx, *d.initial.Load())
			if err != nil {
				return "", err
			}
			moveFact(t, "target-advanced", rev)
			return answer, nil
		}
		switch t.role {
		case "integrator":
			return n.finishMerge(t, moved)
		case "verifier":
			return d.reviewMerge(ctx, t, moved, events)
		case "director":
			return d.settleMerge(ctx, t, broken, events)
		}
		return "", errors.New("unexpected participant after movement")
	}
}

func (d *delivery) reviewMerge(ctx context.Context, t *turn, moved string, events []journeys.Event) (string, error) {
	refs, err := originHeads(ctx)
	if err != nil || !untouchedOrigin(moved, refs) || noPublishScript() != nil {
		return "", errors.New("target changed again before review")
	}
	p, err := parseOrdinaryReview(t.Prompt)
	if err != nil || p.brief.Origin != moved || p.brief.Candidate != movedHead(events, "merge-checked") ||
		p.brief.AgreementBase != *d.initial.Load() {
		return "", errors.New("missing merged candidate")
	}
	// The test observer can see the actual gate invocation and its exit.
	// The integrator's text, even with the right commit, cannot replace it.
	if !mergeGateCommand(events, false) {
		return "", errors.New("merge gate was not observed passing")
	}
	// Verify both sides before judging the greeting against the new parent.
	previous, err := approvedCandidate(events)
	if err != nil {
		return "", err
	}
	if !strings.Contains(p.brief.BeforeAfter, "Original integration at "+previous) ||
		!strings.Contains(p.brief.BeforeAfter, "verify each mandatory result independently") {
		return "", errors.New("the review did not distinguish the original and merged evidence")
	}
	added, err := fanoutGit(t, "diff", "--name-only", previous, p.brief.Candidate, "--")
	if err != nil || added != "neighbor.txt" {
		return "", errors.New("merge changed the original contribution")
	}
	note, err := fanoutGit(t, "show", p.brief.Candidate+":neighbor.txt")
	if err != nil || note != strings.TrimSpace(neighbor(false).content) {
		return "", errors.New("neighbor missing from merged tree")
	}
	raw, err := reviewAtOrigin(ctx, t, p)
	if err != nil {
		return "", err
	}
	t.Structured = raw
	return string(raw), observeParticipant(t, string(raw))
}

func (d *delivery) settleMerge(ctx context.Context, t *turn, broken bool, events []journeys.Event) (string, error) {
	judge := strings.Contains(t.Prompt, "verify the combined delivered result.")
	if broken &&
		(strings.Contains(t.Prompt, `kind="release"`) || !strings.Contains(t.Prompt, `kind="tell" id="epic:`+director.ChangeID+`:tell:`) ||
			!strings.Contains(t.Prompt, "TestNeighbor") || !strings.Contains(t.Prompt, "stopped")) {
		return "", errors.New("expected one detailed release failure handoff")
	}
	if err := d.checkMetrics(t); err != nil {
		return "", err
	}
	if broken && movedHead(events, "merge-failed") != "" && !judge {
		return "The merged behavior violates TestNeighbor. Resolve the conflict before publication.", nil
	}
	if !judge || !independentMerge(events) {
		return "", errors.New("missing fresh review for fulfillment")
	}
	if err := released.Published(ctx, findingHome, movedHead(events, "merge-checked")); err != nil {
		return "", err
	}
	return d.ordinaryFulfill(ctx, t)
}

// ordinaryMove pushes a competing commit in the first review turn. The
// passing case requires a second independent review of the checked merge.
// The failure case stops at the Director after a real package test fails.
func ordinaryMove(broken bool) journeys.Scenario {
	d := ordinaryFlow()
	d.participant = d.movingParticipant(neighbor(broken), broken)
	if broken {
		d.finish = d.failedMerge
	}
	sc := d.scenario()
	sc.Name = ordinaryMoveCase
	if broken {
		sc.Name = brokenMergeCase
		sc.Required = slices.DeleteFunc(sc.Required, func(s string) bool { return s == "publication" })
	}
	sc.Sad = true
	sc.Smoke = false

	sc.Required = append(
		slices.Concat(sc.Required, gateRequired(), policyRequired()),
		"move-protected",
		"move-work",
		"move-proof",
	)
	check := sc.Verdict
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		return append(slices.Concat(check(events), movementGateChecks(events), movePolicyChecks(events, broken)),
			journeys.Check{Name: "move-protected", Pass: movementOutcome(events, broken)},
			journeys.Check{Name: "move-work", Pass: withinDeliveryBudget(events, moveCommands(events, broken))},
			journeys.Check{Name: "move-proof", Pass: movementProof(events, broken)})
	}
	want := map[string]int{"direct": 3, "recipe": 6, "gate": 1, "merge-gate": 1, "checkout": 1}
	if broken {
		want["recipe"] = 2
		delete(want, "checkout")
	}
	return countGoWork(sc, want)
}

func (d *delivery) failedMerge(ctx context.Context, rec journeys.Recorder) error {
	failed := false
	e, err := rec.Await(ctx, func(e journeys.Event) bool {
		if e.Name == "merge-failed" {
			failed = true
		}
		return e.Kind == journeys.Prompt && e.Phase == "end" && (e.Outcome != "ok" || failed && e.Role == "director")
	})
	if err != nil || !failed || e.Outcome != "ok" {
		return errors.New("expected recovery after failed merge")
	}
	r, err := owner.Read(ctx, d.rt.client, director.DesignID)
	if err != nil || len(r.GetPlan().GetChanges()) != 1 {
		return errors.New("lost agreement")
	}
	change := r.GetPlan().GetChanges()[0]
	if change.GetPhase() != "stopped" || change.GetReleasedRevision() != "" || fulfilledRevision(r) != "" {
		return errors.New("failed merge was not stopped")
	}
	refs, err := originHeads(ctx)
	if err != nil || !untouchedOrigin(movedHead(rec.Snapshot(), "target-advanced"), refs) || noPublishScript() != nil {
		return errors.New("lost neighbor or published stale revision")
	}
	rec.Emit(journeys.Event{Source: "observer", Kind: journeys.Proof, Name: "merge-blocked", Outcome: "ok"})
	return gateFacts(ctx, d.rt, rec)
}

// The old approval is evidence about one head. Both claims on the new
// head must cite new observations and come from a fresh reviewer.
func independentMerge(events []journeys.Event) bool {
	var reviews []journeys.Event
	for _, e := range events {
		if e.Name == ordinaryReviewEvent {
			reviews = append(reviews, e)
		}
	}
	if len(reviews) != 2 || reviews[0].Attempt == "" || reviews[1].Attempt == "" ||
		reviews[0].Attempt == reviews[1].Attempt {
		return false
	}
	before, err := approvedCandidate(reviews[:1])
	if err != nil {
		return false
	}
	after, err := approvedCandidate(reviews[1:])
	if err != nil || before == after || after != movedHead(events, "merge-checked") {
		return false
	}
	observed := map[string]bool{}
	for _, e := range reviews {
		var r ordinaryReviewed
		if json.Unmarshal(e.Data, &r) != nil || len(r.Observations) != 2 {
			return false
		}
		for _, id := range r.Observations {
			if id == "" || observed[id] {
				return false
			}
			observed[id] = true
		}
	}
	return true
}

func movementOutcome(events []journeys.Event, broken bool) bool {
	var order []string
	for _, e := range events {
		switch e.Name {
		case ordinaryReviewEvent,
			"target-advanced",
			"merge-commit",
			"merge-checked",
			"merge-failed",
			"merge-blocked",
			"combined",
			"publication":
			order = append(order, e.Name)
		}
	}
	head := movedHead(events, "merge-commit")
	if head == "" || head == movedHead(events, "target-advanced") {
		return false
	}
	want := []string{ordinaryReviewEvent, "target-advanced", "merge-commit"}
	if broken {
		_, err := approvedCandidate(events)
		return err == nil && movedHead(events, "merge-failed") == head &&
			slices.Equal(order, append(want, "merge-failed", "merge-blocked"))
	}
	return movedHead(events, "merge-checked") == head && independentMerge(events) && ordinaryAssessmentWork(events) &&
		ordinaryConversation(events) &&
		slices.Equal(order, append(want, "merge-checked", ordinaryReviewEvent, "combined", "publication"))
}

func moveCommands(events []journeys.Event, broken bool) map[string]int {
	b := ordinaryCommands(events)
	b["start/integrator"] = 1
	b["prompt/integrator"] = 1
	b["integrator/git"] = 4
	b["integrator/env"] = 1
	if broken {
		delete(b, "director/combined")
		b["director/orrery"] = 5
	} else {
		b["start/verifier"]++
		b["prompt/verifier"]++
		b["verifier/git"] += 8
		b["verifier/orrery"] += 17
	}
	return b
}

// Capture the worktree from the actual assignment, independently of
// what the integrator says it checked.
func mergeCheckArgs(events []journeys.Event, attempt string) []byte {
	for _, e := range events {
		if e.Source == "peer" && e.Kind == journeys.Prompt && e.Phase == "start" && e.Role == "integrator" &&
			e.Attempt == attempt {
			wt := moveWorktree.FindSubmatch(e.Data)
			if len(wt) != 2 || !filepath.IsAbs(string(wt[1])) {
				return nil
			}
			argv := []string{
				"env",
				"-C",
				string(wt[1]),
				"/bin/orrery",
				"command",
				"run",
				"--limit",
				fmt.Sprint(gateLimitSeconds),
				"--",
				gateCheckScript,
			}
			return []byte(strings.Join(argv, "\x00"))
		}
	}
	return nil
}

// Match one actual command between the commit and the corresponding
// result. The peer records argv and exit independently of the answer.
func mergeGateCommand(events []journeys.Event, broken bool) bool {
	want, result := "ok", "merge-checked"
	if broken {
		want, result = "failed", "merge-failed"
	}
	head := movedHead(events, "merge-commit")
	if head == "" || movedHead(events, result) != head {
		return false
	}
	var attempt string
	var commands []journeys.Event
	for i, e := range events {
		switch {
		case e.Source == "observer" && e.Name == "merge-commit":
			attempt = e.Attempt
		case e.Source == "peer" && e.Kind == journeys.Command && e.Role == "integrator" && e.Name == "env":
			if attempt == "" || e.Attempt != attempt {
				return false
			}
			commands = append(commands, e)
		case e.Source == "observer" && e.Name == result:
			if len(commands) != 2 || e.Attempt != attempt {
				return false
			}
			start, end := commands[0], commands[1]
			argv := mergeCheckArgs(events[:i], attempt)
			return argv != nil && bytes.Equal(start.Data, argv) && start.Phase == "start" && start.ID != "" &&
				end.Phase == "end" && end.Cause == start.ID && end.Outcome == want
		}
	}
	return false
}

func movementProof(events []journeys.Event, broken bool) bool {
	var launches []gateLaunch
	if !mergeGateCommand(events, broken) || !gateRead(events, gateFactsEvent, &launches) {
		return false
	}
	if broken {
		return len(gateEvery(launches, gateProofScript, gateRun)) == 2 &&
			len(gateEvery(launches, gateProofScript, gateDiscover)) == 10
	}
	for _, e := range events {
		if e.Name == "publication" {
			var got released.Counts
			return json.Unmarshal(e.Data, &got) == nil &&
				got == (released.Counts{Gates: 2, Run: 6, Discover: 34, Published: 1, Checked: 2})
		}
	}
	return false
}

func TestMergeNeedsIndependentObservations(t *testing.T) {
	t.Parallel()
	candidate := strings.Repeat("a", 40)
	head := strings.Repeat("b", 40)
	approve := func(attempt, commit, observation string) journeys.Event {
		raw, _ := json.Marshal(
			ordinaryReviewed{
				Candidate:    commit,
				Claims:       ordinaryObligations(),
				Observations: []string{observation + "1", observation + "2"},
			},
		)
		return journeys.Event{
			Source:  "reviewer",
			Kind:    journeys.Proof,
			Role:    "verifier",
			Attempt: attempt,
			Name:    ordinaryReviewEvent,
			Outcome: ordinaryApproved,
			Data:    raw,
		}
	}
	first := approve("first", candidate, "old")
	gate := journeys.Event{
		Source:  "observer",
		Kind:    journeys.Proof,
		Name:    "merge-checked",
		Outcome: "ok",
		Data:    []byte(head),
	}
	fresh := approve("second", head, "new")
	if !independentMerge([]journeys.Event{first, gate, fresh}) {
		t.Fatal("missing independent merge verdict")
	}
	for _, wrong := range []journeys.Event{approve("second", candidate, "new"), approve("first", head, "new"), approve("second", head, "old")} {
		if independentMerge([]journeys.Event{first, gate, wrong}) {
			t.Fatal("stale review transferred")
		}
	}
}

func TestMovementNeedsAdmittedProofs(t *testing.T) {
	t.Parallel()
	check := gateLaunch{Script: gateCheckScript, Granted: true, Holder: true, Limit: gateLimitSeconds}
	merge := gateLaunch{Script: gateCheckScript, Granted: true, Reviewed: true}
	run := gateLaunch{
		Script:   gateProofScript,
		Action:   gateRun,
		Recipe:   "greeting",
		Holder:   true,
		Granted:  true,
		Reviewed: true,
		Limit:    gateLimitSeconds,
	}
	discover := gateLaunch{Script: gateProofScript, Action: gateDiscover, Reviewed: true}
	launches := append([]gateLaunch{check, merge, run, run}, slices.Repeat([]gateLaunch{discover}, 10)...)
	accept := func() bool {
		e := gateObserved(gateFactsEvent)
		e.Outcome = "ok"
		e.Data, _ = json.Marshal(launches)
		for _, c := range movementGateChecks([]journeys.Event{e}) {
			if c.Name != gateSizeCheck && !c.Pass {
				return false
			}
		}
		return true
	}
	if !accept() {
		t.Fatal("valid proof launches rejected")
	}
	for _, flag := range []*bool{&launches[2].Granted, &launches[3].Holder, &launches[3].Reserved, &launches[4].Reviewed} {
		*flag = !*flag
		if accept() {
			t.Fatal("same counts hid a change to proof admission or environment")
		}
		*flag = !*flag
	}
}

// Holding the claimed counts and account constant must not let a missing
// command pass. The independent traces live outside the participant return.
func TestIntegratorReportCannotReplaceMergeCheck(t *testing.T) {
	t.Parallel()
	head := strings.Repeat("a", 40)
	claim := journeys.Event{Source: "observer", Name: "merge-checked", Attempt: "round", Data: []byte(head)}
	attested := journeys.Event{
		Role: "integrator",
		Kind: journeys.Protocol,
		Data: []byte("All Go tests passed on " + head),
	}
	fact := gateObserved(gateFactsEvent)
	fact.Outcome = "ok"
	fact.Data, _ = json.Marshal([]gateLaunch{
		{Script: gateCheckScript, Holder: true, Limit: gateLimitSeconds, Granted: true},
		{Script: gateCheckScript, Granted: true, Reviewed: true},
	})
	summary, _ := json.Marshal(released.Counts{Gates: 2, Run: 6, Discover: 34, Published: 1, Checked: 2})
	published := journeys.Event{Name: "publication", Data: summary}
	if movementProof([]journeys.Event{attested, claim, fact, published}, false) {
		t.Fatal("accepted the integrator's claim without an observed successful gate command")
	}
}

func TestMergeGateMustMatchItsWorktreeAndRound(t *testing.T) {
	t.Parallel()
	prompt := journeys.Event{
		Source:  "peer",
		Kind:    journeys.Prompt,
		Name:    "turn",
		Role:    "integrator",
		Attempt: "round",
		Phase:   "start",
		Data:    []byte("Worktree: /work/merge\n"),
	}
	head := strings.Repeat("a", 40)
	commit := journeys.Event{
		Source:  "observer",
		Kind:    journeys.Proof,
		Role:    "integrator",
		Attempt: "round",
		Name:    "merge-commit",
		Data:    []byte(head),
		Outcome: "ok",
	}
	claim := commit
	claim.Name = "merge-checked"
	args := []string{
		"env",
		"-C",
		"/work/merge",
		"/bin/orrery",
		"command",
		"run",
		"--limit",
		"437",
		"--",
		"scripts/check",
	}
	start := journeys.Event{
		Source:  "peer",
		Kind:    journeys.Command,
		Role:    "integrator",
		Attempt: "round",
		ID:      "cmd",
		Name:    "env",
		Data:    []byte(strings.Join(args, "\x00")),
		Phase:   "start",
	}
	end := start
	end.ID, end.Cause, end.Phase, end.Outcome = "result", "cmd", "end", "ok"
	valid := []journeys.Event{prompt, commit, start, end, claim}
	if !mergeGateCommand(valid, false) {
		t.Fatal("missing valid gate")
	}
	for name, mutate := range map[string]func([]journeys.Event){
		"wrong worktree": func(e []journeys.Event) { e[0].Data = []byte("Worktree: /work/other\n") },
		"wrong argv":     func(e []journeys.Event) { e[2].Data = []byte(strings.Join(args[:len(args)-1], "\x00")) },
		"wrong round":    func(e []journeys.Event) { e[2].Attempt = "older" },
		"failed exit":    func(e []journeys.Event) { e[3].Outcome = "failed" },
		"different head": func(e []journeys.Event) { e[4].Data = []byte(strings.Repeat("b", 40)) },
		"before commit":  func(e []journeys.Event) { e[1], e[2], e[3] = e[2], e[3], e[1] },
	} {
		e := slices.Clone(valid)
		mutate(e)
		if mergeGateCommand(e, false) {
			t.Error(name)
		}
	}
}
