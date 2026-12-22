package suite

import (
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

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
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
	return n.pushFrom(ctx, base, filepath.Join(findingHome, "neighbor"))
}

func (n neighborChange) pushFrom(ctx context.Context, base, clone string) (string, error) {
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
	candidate, err := approvedCandidate(t.rec.Snapshot())
	if err != nil {
		return "", err
	}
	return n.mergeInto(t, candidate, origin, candidate+" 0")
}

func (n neighborChange) mergeInto(t *turn, candidate, origin string, priorGates ...string) (string, error) {
	wt := moveWorktree.FindStringSubmatch(t.Prompt)
	msg := moveMessage.FindStringSubmatch(t.Prompt)
	if wt == nil || msg == nil || !fanoutSchema(t, "Release integrator return") {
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
	if !observedGateResults(mergeGateDir, priorGates...) {
		return "", errors.New("missing successful gate on original contribution or premature merge gate")
	}
	moveFact(t, "merge-commit", head)
	// The integrator asks for the check. Only the controller should run it.
	raw, err := json.Marshal(map[string]any{
		"status":        "done",
		"resolutions":   []string{},
		"other_changes": []string{},
		"reviews":       []string{},
		"gates": []map[string]any{
			{"gate": "check", "run": true, "reason": "Mandatory on the combined candidate."},
		},
		"evidence": "The merge only adds " + n.file + " to the reviewed greeting. Run the package gate on this merge.",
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
			answer, err := d.standard(ctx, t)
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
			if broken || !observeMergeGate(t, events, false) {
				return "", errors.New("review requested without a passing gate on this merge")
			}
			return d.reviewMerge(ctx, t, moved, t.rec.Snapshot())
		case "director":
			if broken {
				return d.failureHandoff(t, events)
			}
			return d.settleMerge(ctx, t, events)
		}
		return "", errors.New("unexpected participant after movement")
	}
}

func (d *delivery) reviewMerge(ctx context.Context, t *turn, moved string, events []journeys.Event) (string, error) {
	previous, err := approvedCandidate(events)
	if err != nil {
		return "", err
	}
	return d.reviewNeighbor(ctx, t, previous, moved, movedHead(events, "merge-checked"), neighbor(false))
}

func (d *delivery) reviewNeighbor(
	ctx context.Context,
	t *turn,
	previous, moved, checked string,
	n neighborChange,
) (string, error) {
	refs, err := originHeads(ctx)
	if err != nil || !untouchedOrigin(moved, refs) || noPublishScript() != nil {
		return "", errors.New("target changed again before review")
	}
	p, err := parseOrdinaryReview(t.Prompt)
	if err != nil || p.brief.Origin != moved || p.brief.Candidate != checked ||
		p.brief.AgreementBase != *d.initial.Load() {
		return "", errors.New("missing merged candidate")
	}
	// Verify both sides before judging the greeting against the new parent.
	if !strings.Contains(p.brief.BeforeAfter, "Original integration at "+previous) ||
		!strings.Contains(p.brief.BeforeAfter, "Admitted Done gate check passed on "+p.brief.Candidate) {
		return "", errors.New("the review did not distinguish the original and merged evidence")
	}
	added, err := fanoutGit(t, "diff", "--name-only", previous, p.brief.Candidate, "--")
	if err != nil || added != n.file {
		return "", errors.New("merge changed the original contribution")
	}
	note, err := fanoutGit(t, "show", p.brief.Candidate+":"+n.file)
	if err != nil || note != strings.TrimSpace(n.content) {
		return "", errors.New("neighbor missing from merged tree")
	}
	raw, err := reviewAtOrigin(ctx, t, p)
	if err != nil {
		return "", err
	}
	t.Structured = raw
	return string(raw), observeParticipant(t, string(raw))
}

const (
	failureReply   = "The merged behavior violates TestNeighbor. Resolve the conflict before publication."
	proposalReply  = "Review the proposed agreement and plan."
	combinedPrompt = "verify the combined delivered result."
)

func failureNotice(prompt string) bool {
	return strings.Contains(prompt, `kind="tell" id="epic:`+director.ChangeID+`:tell:`) &&
		!strings.Contains(prompt, `kind="release"`) && !strings.Contains(prompt, combinedPrompt)
}

// failureHandoff answers the Director's single handoff for the failed merge.
// The whole handoff is validated before merge-failed is recorded, so a
// repeated or malformed wake fails its turn and leaves no fact behind.
func (d *delivery) failureHandoff(t *turn, events []journeys.Event) (string, error) {
	if slices.ContainsFunc(events, func(e journeys.Event) bool { return e.Name == "merge-failed" }) {
		return "", errors.New("repeated release failure handoff")
	}
	if !failureNotice(t.Prompt) || !strings.Contains(t.Prompt, "TestNeighbor") ||
		!strings.Contains(t.Prompt, "stopped") {
		return "", errors.New("expected one detailed release failure handoff")
	}
	if err := d.checkMetrics(t); err != nil {
		return "", err
	}
	if !observeMergeGate(t, events, true) {
		return "", errors.New("recovery requested without a failed gate on this merge")
	}
	return failureReply, nil
}

func (d *delivery) settleMerge(ctx context.Context, t *turn, events []journeys.Event) (string, error) {
	if !strings.Contains(t.Prompt, combinedPrompt) || !independentMerge(events) {
		return "", errors.New("missing fresh review for fulfillment")
	}
	if err := d.checkMetrics(t); err != nil {
		return "", err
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
	d := newDelivery()
	d.participant = d.movingParticipant(neighbor(broken), broken)
	if broken {
		d.finish = d.failedMerge
	}
	sc := d.scenario()
	setup := sc.Setup
	sc.Setup = func(ctx context.Context, rec journeys.Recorder) error {
		if err := os.Mkdir(mergeGateDir, 0700); err != nil {
			return err
		}
		return setup(ctx, rec)
	}
	sc.Name = ordinaryMoveCase
	if broken {
		sc.Name = brokenMergeCase
		// The failure stops at a handoff. The daemon can still owe worktree
		// cleanup on its node. Keep that node available through shutdown.
		sc.Cleanup = func(ctx context.Context) error {
			if d.rt.World == nil {
				return d.rt.close(ctx)
			}
			return errors.Join(d.rt.Stop(ctx, "serve"), d.rt.Stop(ctx, "daemon"), d.rt.close(ctx))
		}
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
			journeys.Check{Name: "move-work", Pass: withinDeliveryBudget(events, moveCommands(events, broken, 1))},
			journeys.Check{Name: "move-proof", Pass: movementProof(events, broken, 1)})
	}
	want := map[string]int{"direct": 3, "recipe": 6, "gate": 2, "checkout": 1}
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
	if err := d.rt.settleDirector(ctx, rec); err != nil {
		return err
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

// settleDirector follows the Director's conversation from its start until it
// settles, then records what the owner can read there. The end of the
// handoff turn alone would let a notice delivered behind it go unobserved.
func (rt *runtime) settleDirector(ctx context.Context, rec journeys.Recorder) (err error) {
	barrier := journeys.Event{Source: "owner", Kind: journeys.Barrier, Name: "director-settled", Phase: "wait"}
	rec.Emit(barrier)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := rt.client.Sessions.WatchConversation(
		ctx,
		connect.NewRequest(&v1.SessionsWatchConversationRequest{Id: sessionID, Limit: partitionLimit}),
	)
	if err != nil {
		return fmt.Errorf("watch the Director after the handoff: %w", err)
	}
	defer func() { err = errors.Join(err, stream.Close()) }()
	items, err := directorSettled(stream)
	if err != nil {
		return err
	}
	for _, it := range items {
		body, encodeErr := proto.Marshal(it)
		if encodeErr != nil {
			return encodeErr
		}
		rec.Emit(journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: "conversation-item", Data: body})
	}
	barrier.Phase = "met"
	rec.Emit(barrier)
	return nil
}

// directorSettled returns the conversation once no turn runs, no owner prompt
// waits to start and no caller event is owed to the session. A failed or
// interrupted session, or a watch that ends first, is an error naming the
// last state seen.
func directorSettled(stream interface {
	Receive() bool
	Msg() *v1.SessionsWatchConversationResponse
	Err() error
}) ([]*v1.ConversationItem, error) {
	var items []*v1.ConversationItem
	var state *v1.ConversationState
	var waiting int
	for stream.Receive() {
		msg := stream.Msg()
		if msg.GetReset_() {
			items = nil
		}
		items = append(items, msg.GetItems()...)
		if msg.GetState() != nil {
			state = msg.GetState()
		}
		// Every delta carries the whole queued set.
		waiting = 0
		for _, q := range msg.GetQueued() {
			if q.GetState() == "queued" {
				waiting++
			}
		}
		switch session := state.GetSession().GetState(); session {
		case "failed", "interrupted":
			return nil, fmt.Errorf("the Director is %s after the handoff", session)
		case "", "working":
			continue
		}
		if waiting == 0 && len(state.GetPending()) == 0 {
			return items, nil
		}
	}
	owed := make([]string, 0, len(state.GetPending()))
	for _, p := range state.GetPending() {
		owed = append(owed, p.GetId())
	}
	return nil, errors.Join(
		fmt.Errorf("the Director never settled: state %q, %d queued, owed %v",
			state.GetSession().GetState(), waiting, owed),
		stream.Err(),
	)
}

// oneDirectorWake reports whether the Director had exactly one prompt after
// the push: the failure handoff or the combined judgment.
func oneDirectorWake(events []journeys.Event) bool {
	moved := slices.IndexFunc(events, func(e journeys.Event) bool {
		return e.Source == "observer" && e.Name == "target-advanced"
	})
	if moved < 0 {
		return false
	}
	wakes := 0
	for _, e := range events[moved:] {
		if e.Source == "peer" && e.Kind == journeys.Prompt && e.Name == "turn" && e.Phase == "start" &&
			e.Role == "director" {
			wakes++
		}
	}
	return wakes == 1
}

// conversationTexts returns the owner's recorded prompts and replies in order.
func conversationTexts(events []journeys.Event) (prompts, replies []string, ok bool) {
	for _, e := range events {
		if e.Source != "owner" || e.Name != "conversation-item" {
			continue
		}
		item := new(v1.ConversationItem)
		if proto.Unmarshal(e.Data, item) != nil {
			return nil, nil, false
		}
		switch item.GetKind() {
		case "prompt":
			prompts = append(prompts, item.GetText())
		case "reply":
			replies = append(replies, item.GetText())
		}
	}
	return prompts, replies, true
}

// failedConversation reports whether the settled Director conversation holds
// the owner's request and exactly one failure notice, each answered once.
func failedConversation(events []journeys.Event) bool {
	prompts, replies, ok := conversationTexts(events)
	return ok && len(prompts) == 2 && prompts[0] == director.Prompt && failureNotice(prompts[1]) &&
		slices.Equal(replies, []string{proposalReply, failureReply})
}

// The old approval is evidence about one head. Both claims on the new
// head must cite new observations and come from a fresh reviewer.
func independentMerge(events []journeys.Event) bool {
	return independentApprovals(events, movedHead(events, "merge-checked"))
}

// Check each approved merge against its gate in order. No two reviews
// may share a candidate, reviewer process or observation.
func independentApprovals(events []journeys.Event, merges ...string) bool {
	var reviews []journeys.Event
	for _, e := range events {
		if e.Name == ordinaryReviewEvent {
			reviews = append(reviews, e)
		}
	}
	if len(reviews) != len(merges)+1 {
		return false
	}
	observed, attempts, heads := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for i, e := range reviews {
		head, err := approvedCandidate(reviews[i : i+1])
		if err != nil || heads[head] || i > 0 && head != merges[i-1] || e.Attempt == "" || attempts[e.Attempt] {
			return false
		}
		heads[head], attempts[e.Attempt] = true, true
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
	if head == "" || head == movedHead(events, "target-advanced") || !oneDirectorWake(events) {
		return false
	}
	want := []string{ordinaryReviewEvent, "target-advanced", "merge-commit"}
	if broken {
		_, err := approvedCandidate(events)
		return err == nil && movedHead(events, "merge-failed") == head && failedConversation(events) &&
			slices.Equal(order, append(want, "merge-failed", "merge-blocked"))
	}
	return movedHead(events, "merge-checked") == head && independentMerge(events) && ordinaryAssessmentWork(events) &&
		ordinaryConversation(events) &&
		slices.Equal(order, append(want, "merge-checked", ordinaryReviewEvent, "combined", "publication"))
}

func moveCommands(events []journeys.Event, broken bool, merges int) map[string]int {
	b := ordinaryCommands(events)
	b["start/integrator"] = merges
	b["prompt/integrator"] = merges
	b["integrator/git"] = 4 * merges
	if broken {
		delete(b, "event/director/combined")
		b["director/orrery"] = 6 // Proposal and both admission reads, without fulfillment.
	} else {
		b["start/verifier"] += merges
		b["prompt/verifier"] += merges
		b["verifier/git"] += 8 * merges
		b["verifier/orrery"] += 17 * merges
	}
	return b
}

// countGo observes each admitted package check in its actual checkout. Read
// once before the integrator returns and again before review or recovery.
// A stale receipt, duplicate, extra attempt or interrupted gate cannot pass.
const mergeGateDir = "/work/gate-results"

func observedGateResults(dir string, want ...string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != len(want) {
		return false
	}
	got := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			return false
		}
		raw, readErr := os.ReadFile(filepath.Join(dir, entry.Name()))
		if readErr != nil {
			return false
		}
		got = append(got, string(raw))
	}
	slices.Sort(got)
	slices.Sort(want)
	return slices.Equal(got, want)
}

func observeMergeGate(t *turn, events []journeys.Event, broken bool) bool {
	original, err := approvedCandidate(events)
	head := movedHead(events, "merge-commit")
	if err != nil || head == "" || head == original {
		return false
	}
	name, exit := "merge-checked", " 0"
	if broken {
		name, exit = "merge-failed", " 1"
	}
	if !observedGateResults(mergeGateDir, original+" 0", head+exit) {
		return false
	}
	moveFact(t, name, head)
	return true
}

// Each reviewed merge adds two recipe runs. Each run has discovery at
// inventory, launch and on both sides of judgment. A failed package gate
// stops before either release recipe starts for that merge.
func movementProof(events []journeys.Event, broken bool, merges int) bool {
	var launches []gateLaunch
	if !gateRead(events, gateFactsEvent, &launches) {
		return false
	}
	if broken {
		return len(gateEvery(launches, gateProofScript, gateRun)) == 2 &&
			len(gateEvery(launches, gateProofScript, gateDiscover)) == 8
	}
	for _, e := range events {
		if e.Name == "publication" {
			var got released.Counts
			return json.Unmarshal(e.Data, &got) == nil &&
				got == (released.Counts{Gates: 1 + merges, Run: 4 + 2*merges, Discover: 20 + 8*merges, Published: 1, Checked: 2})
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
	merge := check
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
	launches := append([]gateLaunch{check, merge, run, run}, slices.Repeat([]gateLaunch{discover}, 8)...)
	accept := func() bool {
		events := gateFactEvents(t, gateMoved(gateEdit{launches: func([]gateLaunch) []gateLaunch { return launches }}))
		return len(gateFailed(t, movementGateChecks(events))) == 0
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

func TestIntegratorReportCannotReplaceMergeCheck(t *testing.T) {
	t.Parallel()
	old, merged := strings.Repeat("a", 40)+" 0", strings.Repeat("b", 40)
	dir := t.TempDir()
	write := func(name, result string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(result), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("first", old)
	if !observedGateResults(dir, old) || observedGateResults(dir, old, merged+" 0") {
		t.Fatal("incorrect initial gate coverage")
	}
	for _, bad := range []string{old, "", merged + " 1", "All Go tests passed on " + merged, strings.Repeat("c", 40) + " 0"} {
		write("second", bad)
		if observedGateResults(dir, old, merged+" 0") {
			t.Fatalf("accepted invalid merge result %q", bad)
		}
	}
	for _, exit := range []string{" 0", " 1"} {
		write("second", merged+exit)
		if observedGateResults(dir, old) || !observedGateResults(dir, old, merged+exit) {
			t.Fatal("missing or premature merge result")
		}
	}
	write("third", merged+" 0")
	if observedGateResults(dir, old, merged+" 1") {
		t.Fatal("accepted duplicate gate")
	}
}
