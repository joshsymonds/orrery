package suite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
)

// Each fact below is recorded once per contribution, with the contribution's name appended.
const (
	pairedDelegatedCase = "delivery-paired-delegated"

	delegatedPrefix   = "delegated-"
	delegatedStarted  = "delegated-started-"  // Engineer: the step its own step_start returned.
	delegatedHeld     = "delegated-held-"     // Contributor: its step, running and not yet writing.
	delegatedCommit   = "delegated-commit-"   // Contributor: its commit.
	delegatedReturned = "delegated-returned-" // Engineer: the step whose end was delivered to it.
	delegatedObserved = "delegated-observed-" // Observer: the published commit, its parent and its paths.

	delegatedDir    = "/work"
	delegatedAsk    = "Delegated contribution: "
	delegatedEnd    = `kind="step_end"`
	delegatedSchema = `{"type":"object","properties":{"status":{"type":"string"},"commit":{"type":"string"}},` +
		`"required":["status","commit"]}`
)

func delegatedHost(r pairedRepair) string {
	if r.name == "opening" {
		return "worker-a"
	}
	return "worker-b"
}

func delegatedRepo(r pairedRepair) string {
	return filepath.Join(delegatedDir, delegatedHost(r), "project.git")
}

func delegatedWorkspace(r pairedRepair) string {
	return filepath.Join(delegatedDir, delegatedHost(r), r.name)
}

// pairedDelegated is the paired delivery whose one Engineer commits the missing CLI example, runs it on that commit and
// sees it fail, then hands each repair to a step it starts itself. Both run at once in linked worktrees the Engineer
// made of its example. The Engineer stays open while they run, as any step with open children does, then merges both
// commits into its candidate and returns it to the unchanged gate, review and publication.
type pairedDelegated struct {
	*delivery
	mu    sync.Mutex
	steps map[string]string // The step of each contribution, by repair name.
	ended map[string]bool   // The repairs whose step_end the Engineer has been given.
}

func deliveryPairedDelegated() journeys.Scenario {
	w := &pairedDelegated{delivery: pairedDelivery(), steps: map[string]string{}, ended: map[string]bool{}}
	w.participant = w.delegatedTurn
	w.fleet, w.propose = true, director.CommissionPaired
	finish := w.finish
	w.finish = func(ctx context.Context, rec journeys.Recorder) error {
		if err := finish(ctx, rec); err != nil {
			return err
		}
		return errors.Join(w.observePaired(ctx, rec), observeDelegated(ctx, rec), w.observeExample(ctx, rec))
	}
	sc := checkDecisions(w.delivery, true, delegatedCommands, delegatedDecisions)
	sc.Name, sc.Smoke, sc.Groups = pairedDelegatedCase, false, []string{"paired"}
	sc.Required = append(sc.Required, "mutual-repairs", "delegated-contributions", "example-first")
	check := sc.Verdict
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		return append(check(events),
			journeys.Check{Name: "mutual-repairs", Pass: mutuallyRepaired(events)},
			journeys.Check{Name: "delegated-contributions", Pass: delegatedContributions(events)},
			journeys.Check{Name: "example-first", Pass: testFirst(events)})
	}
	// countTests' work and one more go test the counter has no name for: the Engineer's run of its example.
	return countGoWork(sc, map[string]int{"direct": 3, "recipe": 4, "gate": 1, "checkout": 1, "example": 1})
}

// delegatedCommands is the exact work. The contributors run under the Engineer's own writer role, so its counts hold
// one Engineer and two contributors. The Engineer assesses each contribution before merging.
func delegatedCommands(events []journeys.Event) map[string]int {
	b := assignmentCommands(events)
	b["start/implementer"] = 3
	b["prompt/implementer"] = 5 // The assignment, one end per contribution, and each contributor's brief.
	b["implementer/git"] = 25   // Seventeen by the Engineer and four by each contributor.
	b["implementer/tee"] = 3    // The CLI example and each repair.
	// The example's start, wait and result, the Engineer's own status, then each contribution's start, status, commit
	// and owned check.
	b["implementer/orrery"] = 12
	b["verifier/git"] = 8  // Ancestry, the paths, and three files at both revisions.
	b["director/orrery"]++ // The controller's runs of the example.
	return b
}

func (w *pairedDelegated) delegatedTurn(ctx context.Context, t *turn) (string, error) {
	if t.role != workflow.Writer {
		if t.role == "director" && strings.Contains(t.Prompt, "verify the combined delivered result.") {
			if err := recordedExample(t, w.rt.Repo); err != nil {
				return "", err
			}
		}
		return w.pairedTurn(ctx, t)
	}
	for _, r := range pairedRepairs() {
		if strings.Contains(t.Prompt, delegatedAsk+r.name+".") {
			raw, err := contribute(ctx, t, r)
			t.Structured = raw
			return string(raw), err
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	switch {
	case len(w.steps) == 0:
		return "Both contributions are running.", w.delegate(t)
	case strings.Contains(t.Prompt, delegatedEnd):
		return w.collect(t)
	}
	return "", errors.New("unexpected Engineer turn")
}

// delegate commits the Engineer's failing example, then starts both contributions on it through the Engineer's own
// step_start.
func (w *pairedDelegated) delegate(t *turn) error {
	brief, err := readOrdinaryBrief(t.Prompt)
	if err != nil {
		return err
	}
	head, err := fanoutGit(t, "rev-parse", "HEAD")
	if err != nil || head != brief.base || head != *w.initial.Load() {
		return errors.New("the Engineer needs its failed greeting at the agreed base")
	}
	moveFact(t, pairedBase, head)
	if head, err = failExample(t); err != nil {
		return err
	}
	for _, r := range pairedRepairs() {
		// Use the private filesystem as transport. Each member has a separate
		// object store, so a commit cannot reach the candidate by accident.
		repo := delegatedRepo(r)
		if _, err = fanoutGit(t, "clone", "-q", "--bare", "--no-local",
			"-c", "user.name=Contributor", "-c", "user.email=worker@example.invalid", ".", repo); err != nil {
			return err
		}
		if _, err = fanoutGit(
			t,
			"-C",
			repo,
			"worktree",
			"add",
			"-q",
			"--detach",
			delegatedWorkspace(r),
			head,
		); err != nil {
			return err
		}
	}
	for _, r := range pairedRepairs() {
		out, startErr := delegatedTool(t, "step_start", map[string]any{
			"agent":      workflow.Writer,
			"host":       delegatedHost(r),
			"workspace":  delegatedWorkspace(r),
			"revision":   head,
			"ownedPaths": []string{r.file()},
			"schema":     json.RawMessage(delegatedSchema),
			"purpose":    "Correct " + r.name,
			"prompt": fmt.Sprintf(
				"%s%s. In this worktree make %s() in %s return %q. Change and commit only that file. "+
					"Return status done and the commit.",
				delegatedAsk,
				r.name,
				r.name,
				r.file(),
				r.fixed,
			),
		})
		var started struct {
			ID string `json:"id"`
		}
		if startErr != nil {
			return startErr
		}
		if err = json.Unmarshal([]byte(out), &started); err != nil || started.ID == "" {
			return errors.New("step_start returned no step")
		}
		w.steps[r.name] = started.ID
		moveFact(t, delegatedStarted+r.name, started.ID)
	}
	return nil
}

// contribute is one contributor's turn. Neither writes until both are running, so a controller that ran them one
// after the other could not finish the delivery.
func contribute(ctx context.Context, t *turn, own pairedRepair) ([]byte, error) {
	t.rec.Emit(journeys.Event{Source: "observer", Kind: journeys.Proof, Name: delegatedHeld + own.name,
		Role: t.role, Attempt: t.Attempt, Host: t.Host, Outcome: "ok", Data: []byte(t.Caller)})
	for _, r := range pairedRepairs() {
		if err := awaitReport(ctx, t, delegatedHeld+r.name); err != nil {
			return nil, err
		}
	}
	head, err := fanoutGit(t, "rev-parse", "HEAD")
	if err != nil || head != movedHead(t.rec.Snapshot(), exampleWritten) {
		return nil, errors.New("the contributor does not start at the Engineer's example")
	}
	if _, err = t.call([]byte(own.source(own.fixed)), "tee", "--", own.file()); err != nil {
		return nil, err
	}
	for _, args := range [][]string{{"add", "--", own.file()}, {"commit", "-qm", "Correct " + own.name}} {
		if _, err = fanoutGit(t, args...); err != nil {
			return nil, err
		}
	}
	if head, err = fanoutGit(t, "rev-parse", "HEAD"); err != nil {
		return nil, err
	}
	moveFact(t, delegatedCommit+own.name, head)
	return json.Marshal(map[string]string{"status": "done", "commit": head})
}

// collect takes one contribution's end. The first leaves the Engineer waiting, with no return. The second lets it
// integrate both.
func (w *pairedDelegated) collect(t *turn) (string, error) {
	for _, r := range pairedRepairs() {
		id := w.steps[r.name]
		if !w.ended[r.name] && strings.Contains(t.Prompt, `id="step:`+id+`"`) {
			w.ended[r.name] = true
			moveFact(t, delegatedReturned+r.name, id)
		}
	}
	if len(w.ended) < len(w.steps) {
		return "Waiting for the other contribution.", nil
	}
	if err := w.integrate(t); err != nil {
		return "", err
	}
	t.Structured = []byte(`{"status":"done"}`)
	return string(t.Structured), observeParticipant(t, string(t.Structured))
}

// integrate reads each contribution through the Engineer's step tools, merges its commit and removes its worktree.
func (w *pairedDelegated) integrate(t *turn) error {
	own, err := delegatedStatus(t, t.Caller)
	if err != nil {
		return err
	}
	if own.Epic == "" || own.Task == "" {
		return errors.New("the Engineer's step names no Change or Task")
	}
	for _, r := range pairedRepairs() {
		id := w.steps[r.name]
		step, readErr := delegatedStatus(t, id)
		if readErr != nil {
			return readErr
		}
		if step.End != "done" || step.Epic != own.Epic || step.Task != own.Task {
			return fmt.Errorf("the %s contribution is not finished work of the Engineer's Task", r.name)
		}
		commit, readErr := delegatedTool(t, "step_result", map[string]any{"id": id, "field": "commit"})
		if readErr != nil || !findingCommitID.MatchString(commit) {
			return fmt.Errorf("the %s contribution returned no commit", r.name)
		}
		owned, readErr := delegatedTool(t, "step_check", map[string]any{"id": id, "check": "owned"})
		if readErr != nil || !strings.HasPrefix(owned, "owned round 1: passed") {
			return fmt.Errorf("the %s contribution has no passing owned check", r.name)
		}
		available, err := t.call([]byte(commit+"\n"), "git", "cat-file", "--batch-check")
		if err != nil || strings.TrimSpace(string(available)) != commit+" missing" {
			return fmt.Errorf("the %s object store is not isolated", r.name)
		}
		if _, err = fanoutGit(t, "fetch", "-q", "--no-tags", delegatedWorkspace(r), "HEAD"); err != nil {
			return err
		}
		if _, err = fanoutGit(t, "merge", "-q", "--no-ff", "-m", "Merge the corrected "+r.name, commit); err != nil {
			return err
		}
		if _, err = fanoutGit(t, "-C", delegatedRepo(r), "worktree", "remove", delegatedWorkspace(r)); err != nil {
			return err
		}
	}
	head, err := fanoutGit(t, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	moveFact(t, pairedWritten, head)
	return nil
}

// delegatedTool calls one of the step's own Orrery tools from its process, under its own identity.
func delegatedTool(t *turn, name string, args map[string]any) (string, error) {
	input, err := json.Marshal(args)
	if err != nil {
		return "", err
	}
	out, err := t.call(input, ordinaryOrrery, "tool", name)
	if err != nil {
		return "", fmt.Errorf("%s: %w", name, err)
	}
	return strings.TrimSpace(string(out)), nil
}

type delegatedStep struct {
	End  string `json:"end"`
	Epic string `json:"epic"`
	Task string `json:"task"`
}

func delegatedStatus(t *turn, id string) (delegatedStep, error) {
	var step delegatedStep
	out, err := delegatedTool(t, "step_status", map[string]any{"id": id})
	if err == nil {
		err = json.Unmarshal([]byte(out), &step)
	}
	return step, err
}

// observeDelegated reads each contribution from the published repository after every participant is done: that the
// Engineer's candidate holds it, what it was built on, and every path it changed.
func observeDelegated(ctx context.Context, rec journeys.Recorder) error {
	events := rec.Snapshot()
	written := movedHead(events, pairedWritten)
	for _, r := range pairedRepairs() {
		commit := movedHead(events, delegatedCommit+r.name)
		if commit == "" || written == "" {
			return errors.New("no contribution to observe")
		}
		if _, err := originGit(ctx, "merge-base", "--is-ancestor", commit, written); err != nil {
			return fmt.Errorf("the Engineer's candidate lacks the %s contribution: %w", r.name, err)
		}
		parents, err := originGit(ctx, "show", "-s", "--format=%P", commit)
		if err != nil {
			return err
		}
		paths, err := originGit(ctx, "diff-tree", "--no-commit-id", "--name-only", "--no-renames", "-r", commit)
		if err != nil {
			return err
		}
		rec.Emit(wakeFact(delegatedObserved+r.name, delegatedContribution(
			commit, strings.TrimSpace(string(parents)), strings.Fields(string(paths))...)))
	}
	return nil
}

func delegatedContribution(commit, parents string, paths ...string) string {
	return commit + " on " + parents + " changes " + strings.Join(paths, ",")
}

// delegatedContributions holds when one Engineer started exactly both contributions, both were running before either
// was written, each came from its own process, and the Engineer finished its candidate only after both had returned.
// The published commits must each sit directly on the Engineer's example and change only the path that contribution
// owned.
func delegatedContributions(events []journeys.Event) bool {
	at := map[string]int{}
	for i, e := range events {
		if !strings.HasPrefix(e.Name, delegatedPrefix) {
			continue
		}
		if _, repeated := at[e.Name]; repeated || e.Source != "observer" || e.Kind != journeys.Proof ||
			e.Outcome != "ok" {
			return false
		}
		at[e.Name] = i
	}
	base := movedHead(events, exampleWritten)
	written := slices.IndexFunc(events, func(e journeys.Event) bool { return e.Name == pairedWritten })
	if base == "" || movedHead(events, pairedWritten) == "" || events[written].Attempt == "" {
		return false
	}
	engineer := events[written].Attempt
	kinds := []string{delegatedStarted, delegatedHeld, delegatedCommit, delegatedReturned, delegatedObserved}
	lastHeld, firstCommit := -1, len(events)
	steps, attempts := map[string]bool{}, map[string]bool{engineer: true}
	for _, r := range pairedRepairs() {
		facts := map[string]journeys.Event{}
		for _, kind := range kinds {
			i, ok := at[kind+r.name]
			if !ok {
				return false
			}
			facts[kind] = events[i]
		}
		held, commit := facts[delegatedHeld], facts[delegatedCommit]
		step := string(facts[delegatedStarted].Data)
		if held.Host != delegatedHost(r) || step == "" || steps[step] ||
			string(held.Data) != step || string(facts[delegatedReturned].Data) != step ||
			facts[delegatedStarted].Attempt != engineer || facts[delegatedReturned].Attempt != engineer ||
			held.Attempt == "" || attempts[held.Attempt] || commit.Attempt != held.Attempt ||
			string(facts[delegatedObserved].Data) != delegatedContribution(string(commit.Data), base, r.file()) ||
			at[delegatedCommit+r.name] > at[delegatedReturned+r.name] ||
			at[delegatedReturned+r.name] > written {
			return false
		}
		steps[step], attempts[held.Attempt] = true, true
		lastHeld = max(lastHeld, at[delegatedHeld+r.name])
		firstCommit = min(firstCommit, at[delegatedCommit+r.name])
	}
	return lastHeld < firstCommit && len(at) == len(kinds)*len(pairedRepairs())
}

// delegatedDecisions requires the ordinary sequence of decisions once the delegation is set aside: the contributors'
// processes and the Engineer's turns on their ends. delegatedCommands counts those.
func delegatedDecisions(events []journeys.Event) bool {
	contributor := map[string]bool{}
	for _, e := range events {
		if strings.HasPrefix(e.Name, delegatedHeld) {
			contributor[e.Attempt] = true
		}
	}
	ends := map[string]bool{}
	var kept []journeys.Event
	for _, e := range events {
		if e.Source == "peer" {
			if e.Kind == journeys.Prompt && e.Phase == "start" && e.Role == workflow.Writer &&
				strings.Contains(string(e.Data), delegatedEnd) {
				ends[e.ID] = true
			}
			if contributor[e.Attempt] ||
				e.Kind == journeys.Prompt && (ends[e.ID] || ends[e.Cause]) {
				continue
			}
		}
		kept = append(kept, e)
	}
	return deliveryDecisions(kept, "director", "implementer", "verifier", "director")
}

// delegatedTrace is a correct delegation inside pairedTrace's correct delivery.
func delegatedTrace() []journeys.Event {
	paired := pairedTrace()
	base := fanoutCommit("9")
	fact := func(name, attempt, data string) journeys.Event {
		e := wakeFact(name, data)
		e.Role, e.Attempt = workflow.Writer, attempt
		if name == "delegated-held-opening" {
			e.Host = "worker-a"
		}
		if name == "delegated-held-closing" {
			e.Host = "worker-b"
		}
		return e
	}
	return slices.Concat(paired[:1], []journeys.Event{
		fact(exampleWritten, "writer", base),
		fact("delegated-started-opening", "writer", "step-1"),
		fact("delegated-held-opening", "first", "step-1"),
		fact("delegated-started-closing", "writer", "step-2"),
		fact("delegated-held-closing", "second", "step-2"),
		fact("delegated-commit-opening", "first", fanoutCommit("b")),
		fact("delegated-commit-closing", "second", fanoutCommit("c")),
		fact("delegated-returned-closing", "writer", "step-2"),
		fact("delegated-returned-opening", "writer", "step-1"),
	}, paired[1:], []journeys.Event{
		wakeFact("delegated-observed-opening", delegatedContribution(fanoutCommit("b"), base, "opening.go")),
		wakeFact("delegated-observed-closing", delegatedContribution(fanoutCommit("c"), base, "closing.go")),
	})
}

func TestDeliveryPairedDelegatedContributions(t *testing.T) {
	t.Parallel()
	good := delegatedTrace()
	if !delegatedContributions(good) || !mutuallyRepaired(good) {
		t.Fatal("rejected two contributions integrated by their Engineer")
	}
	named := func(events []journeys.Event, name string) int {
		i := slices.IndexFunc(events, func(e journeys.Event) bool { return e.Name == name })
		if i < 0 {
			t.Fatalf("no %s", name)
		}
		return i
	}
	for i, e := range good {
		if !strings.HasPrefix(e.Name, delegatedPrefix) {
			continue
		}
		if delegatedContributions(slices.Delete(slices.Clone(good), i, i+1)) {
			t.Errorf("accepted a delivery without %s", e.Name)
		}
		if delegatedContributions(append(slices.Clone(good), e)) {
			t.Errorf("accepted a repeated %s", e.Name)
		}
	}
	// Moving a fact later keeps every other fact in place.
	after := func(name, later string) func([]journeys.Event) []journeys.Event {
		return func(events []journeys.Event) []journeys.Event {
			i := named(events, name)
			e := events[i]
			events = slices.Delete(events, i, i+1)
			return slices.Insert(events, named(events, later)+1, e)
		}
	}
	set := func(name string, edit func(*journeys.Event)) func([]journeys.Event) []journeys.Event {
		return func(events []journeys.Event) []journeys.Event {
			edit(&events[named(events, name)])
			return events
		}
	}
	base := movedHead(good, exampleWritten)
	for name, edit := range map[string]func([]journeys.Event) []journeys.Event{
		"same member":               set("delegated-held-opening", func(e *journeys.Event) { e.Host = "worker-b" }),
		"one after the other":       after("delegated-held-closing", "delegated-commit-opening"),
		"candidate before a return": after("delegated-returned-opening", pairedWritten),
		"written by the Engineer":   set("delegated-held-opening", func(e *journeys.Event) { e.Attempt = "writer" }),
		"started by another":        set("delegated-started-opening", func(e *journeys.Event) { e.Attempt = "director" }),
		"another step's end":        set("delegated-returned-opening", func(e *journeys.Event) { e.Data = []byte("step-2") }),
		"path it did not own": set("delegated-observed-opening", func(e *journeys.Event) {
			e.Data = []byte(delegatedContribution(fanoutCommit("b"), base, "closing.go", "opening.go"))
		}),
		"built without the example": set("delegated-observed-opening", func(e *journeys.Event) {
			e.Data = []byte(delegatedContribution(fanoutCommit("b"), string(good[0].Data), "opening.go"))
		}),
		"built on the other": set("delegated-observed-opening", func(e *journeys.Event) {
			e.Data = []byte(delegatedContribution(fanoutCommit("b"), fanoutCommit("c"), "opening.go"))
		}),
	} {
		if delegatedContributions(edit(slices.Clone(good))) {
			t.Errorf("accepted %s", name)
		}
	}
}

func TestDeliveryPairedDelegatedDecisions(t *testing.T) {
	t.Parallel()
	var id int
	model := func(role, attempt string) journeys.Event {
		return journeys.Event{
			Source: "peer", Kind: journeys.Process, Name: "model", Phase: "start", Role: role, Attempt: attempt,
		}
	}
	ask := func(role, attempt, prompt string) []journeys.Event {
		id++
		start := journeys.Event{
			ID: fmt.Sprintf("prompt-%d", id), Source: "peer", Kind: journeys.Prompt, Name: "turn", Phase: "start",
			Role: role, Attempt: attempt, Data: []byte(prompt),
		}
		end := start
		end.ID, end.Cause, end.Phase, end.Outcome, end.Data = start.ID+"-end", start.ID, "end", "ok", nil
		return []journeys.Event{start, end}
	}
	held := wakeFact("delegated-held-opening", "step-1")
	held.Attempt = "first"
	trace := func(reviewer ...journeys.Event) []journeys.Event {
		return slices.Concat(
			[]journeys.Event{model("director", "d")}, ask("director", "d", "deliver"),

			[]journeys.Event{model(workflow.Writer, "writer")}, ask(workflow.Writer, "writer", "implement"),
			[]journeys.Event{model(workflow.Writer, "first"), held}, ask(workflow.Writer, "first", delegatedAsk),
			ask(workflow.Writer, "writer", `<orrery-event kind="step_end" id="step:step-1">`),
			reviewer, ask("director", "d", "judge the delivery"),
		)
	}
	reviewer := append([]journeys.Event{model("verifier", "v")}, ask("verifier", "v", "review")...)
	if !delegatedDecisions(trace(reviewer...)) {
		t.Fatal("rejected the ordinary decisions around a delegation")
	}
	if delegatedDecisions(trace()) {
		t.Error("accepted a delivery without its independent review")
	}
	if delegatedDecisions(trace(append(ask(workflow.Writer, "writer", "try again"), reviewer...)...)) {
		t.Error("accepted another assignment as part of the delegation")
	}
}
