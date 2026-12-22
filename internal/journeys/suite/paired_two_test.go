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

	"golang.org/x/sys/unix"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/witness"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/planner"
)

const (
	pairedTwoCase    = "delivery-paired-two"
	pairedRepairCase = "delivery-paired-repair"

	pairPipe      = "/work/pair-runs"
	pairHandedOff = "pair-handed-off" // Observer: the first author's passing proof at its commit.
	pairReleased  = "pair-released"   // Second author: free to edit after that handoff.
	pairCheck     = "pair-check"      // Observer: one package gate, its candidate and the work it holds.
	pairPremature = "pair-premature"  // Observer: that candidate lacked an author's work.
	pairTriaged   = "pair-triaged"    // Judge: a candidate whose failure it attributed to the change.
	pairNeedless  = "pair-needless"   // Planner: a turn spent on a candidate that could not have passed.
	pairDecision  = "pair-decision"   // Planner: the failed combination it sent the second author back over.
	pairStopped   = "pair-stopped"    // Observer: it could not account for a run.

	// brokenClosing passes the closing part's own check. Only the whole greeting shows its extra letter.
	brokenClosing = "llo"
	pairSendBack  = "closing() repeats the l that opening() already ends with, so greeting() is helllo. T1 is right and stays. Return only lo."
)

// pairedPart is one author's helper. Its test checks what the helper alone can show, so it accepts brokenClosing.
type pairedPart struct {
	pairedRepair
	task, test, holds string
}

func pairedParts() []pairedPart {
	r := pairedRepairs()
	return []pairedPart{
		{r[0], "T1", "TestOpening", `strings.HasPrefix(opening(), "he")`},
		{r[1], "T2", "TestClosing", `strings.HasSuffix(closing(), "lo")`},
	}
}

func (p pairedPart) testFile() string { return p.name + "_test.go" }

func (p pairedPart) testSource() string {
	return fmt.Sprintf("package main\n\nimport (\n\t\"strings\"\n\t\"testing\"\n)\n\nfunc %s(t *testing.T) {\n"+
		"\tif !%s {\n\t\tt.Errorf(\"%s() = %%q\", %s())\n\t}\n}\n", p.test, p.holds, p.name, p.name)
}

func (p pairedPart) capture() []string {
	return []string{"/usr/bin/env", "go", "test", "-count=1", "-v", "-run", "^" + p.test + "$", "."}
}

func (p pairedPart) gate() string {
	return fmt.Sprintf(`
[gates.%[1]s]
cores = 1
memory = "512M"
argv = ["/usr/bin/env", "go", "test", "-count=1", "-run", "^%[2]s$", "."]
limit = 211
note = "Only %[2]s, which checks %[1]s() alone. The check gate judges the whole greeting."
`, p.name, p.test)
}

// pairedTwo gives each repair to its own author. The second waits for the first author's handoff, so a controller that
// integrates whatever is done composes the first alone. With broken, the second author's first commit passes its own
// part and breaks the greeting.
type pairedTwo struct {
	*delivery
	broken bool
}

func deliveryPairedTwo(broken bool) journeys.Scenario {
	w := &pairedTwo{delivery: pairedDelivery(), broken: broken}
	for _, p := range pairedParts() {
		w.files[p.testFile()] = p.testSource()
		w.files[".orrery/project.toml"] += p.gate()
	}
	w.configure = func() error {
		if err := os.Mkdir(mergeGateDir, 0o700); err != nil {
			return err
		}
		if err := unix.Mkfifo(pairPipe, 0o600); err != nil {
			return err
		}
		return os.WriteFile("/work/bin/go", []byte(pairCounter()), 0o700)
	}
	w.participant = w.pairTurn
	deliver := w.finish
	w.finish = func(ctx context.Context, rec journeys.Recorder) error { return w.finishPair(ctx, rec, deliver) }
	return w.checkPair(w.scenario())
}

// pairCounter extends the go observer. Each run of a part reports its candidate and exit, as does each package gate,
// before the controller learns the result. Every other go test is still classified and counted by countGo.
func pairCounter() string {
	const classified, measured = `    printf '%s' "$kind"`, `        printf '%s %d' "$head" "$code"`
	const part = `    for part in opening closing; do
        name="^Test${part^}$"
        ran=
        if is test -count=1 -v -run "$name" . && [[ -n ${ORRERY_RUN_INFO-} && ! -v ORRERY_GATE_HOLDER_ID ]]; then
            ran=capture
        elif is test -count=1 -run "$name" .; then
            ran=gate
        fi
        if [[ -n $ran ]]; then
            head=$(git rev-parse --verify HEAD)
            code=0
            /work/bin/real-go "$@" || code=$?
            printf '%s-%s %s %d\n' "$ran" "$part" "$head" "$code" >` + pairPipe + `
            exit "$code"
        fi
    done
`
	const check = `        printf 'check %s %d\n' "$head" "$code" >` + pairPipe + "\n"
	return strings.Replace(strings.Replace(countGo, classified, part+classified, 1), measured, check+measured, 1)
}

func (w *pairedTwo) pairTurn(ctx context.Context, t *turn) (string, error) {
	var err error
	switch {
	case t.role == "planner" && !w.planned.Swap(true):
		t.Structured, err = pairPlan()
	case t.role == "planner":
		t.Structured, err = w.pairRecovery(ctx, t)
	case t.role == "implementer":
		t.Structured, err = w.writePart(ctx, t)
	case t.role == "judge" && fanoutSchema(t, "Gate triage return"):
		t.Structured, err = pairTriage(t)
	case t.role == "verifier" && ordinaryReviewPrompt(t.Prompt):
		t.Structured, err = w.reviewPair(ctx, t)
	case t.role == "director":
		return w.standard(ctx, t)
	default:
		return "", errors.New("unexpected paired turn")
	}
	return string(t.Structured), err
}

// pairPlan's Tasks have no dependency on each other: neither needs the other's code, and only the greeting needs both.
func pairPlan() ([]byte, error) {
	const why = "Each helper is one bounded edit with its own test. TestGreeting needs both, so check judges them combined."
	tasks := make([]*planner.Task, 0, len(pairedParts()))
	for _, p := range pairedParts() {
		task := &planner.Task{
			IntegrationGroup: 1,
			Title:            "Correct " + p.name, Writer: workflow.Writer, WriterReason: why,
			Deliverable: fmt.Sprintf("%s() returns its part of hello in %s, so %s passes.", p.name, p.file(), p.test),
			Files:       []string{p.file()}, TestChanges: []string{},
			Requirements: []string{workflow.Requirement}, Contributes: []string{}, Gate: p.name,
			Evidence: evidence.Item{
				Kind: evidence.KindTest, Capture: p.capture(), Limit: 300, Artifacts: []string{}, Supplied: []string{},
				Tests: []string{p.testFile()}, Judge: ordinaryVerifier,
				Conclusion: "The capture exits 0 and its -v output shows --- PASS: " + p.test + ".",
			},
		}
		if p.task == "T1" {
			task.Deliverable += " Append an Example of main to greeting_test.go. It passes once both parts are in."
			task.Files, task.TestChanges = append(task.Files, workflow.TestFile), []string{workflow.TestFile}
		}
		tasks = append(tasks, task)
	}
	return json.Marshal(map[string]any{
		"status": "done", "outcome": "complete", "verification": detourVerification, "tasks": tasks,
		"actions": []any{}, "questions": []any{}, "decisions": []string{why},
	})
}

// writePart is one author's turn. A second author sent back starts again from the base with the planner's reason.
func (w *pairedTwo) writePart(ctx context.Context, t *turn) ([]byte, error) {
	i := slices.IndexFunc(pairedParts(), func(p pairedPart) bool {
		return strings.Contains(t.Prompt, "You implement task "+p.task+" ")
	})
	if i < 0 {
		return nil, errors.New("unexpected author")
	}
	p := pairedParts()[i]
	brief, err := readCaptureBrief(t.Prompt, "Capture: /usr/bin/env go test -count=1 -v -run '^"+p.test+"$' .", p.test)
	if err != nil {
		return nil, err
	}
	head, err := fanoutGit(t, "rev-parse", "HEAD")
	if err != nil || head != brief.base || head != *w.initial.Load() {
		return nil, errors.New("the author needs its failed part at the agreed base")
	}
	name, part := p.name, p.fixed
	switch {
	case movedHead(t.rec.Snapshot(), "pair-written-"+p.name) != "":
		if !w.broken || p.task != "T2" || !strings.Contains(t.Prompt, pairSendBack) {
			return nil, errors.New("an author was called back without the decision that asks for its correction")
		}
		name += "-again"
	case p.task == "T2":
		if err := awaitReport(ctx, t, pairHandedOff); err != nil {
			return nil, err
		}
		moveFact(t, pairReleased, head)
		if w.broken {
			part = brokenClosing
		}
	}
	moveFact(t, "pair-base-"+name, head)
	moveFact(t, "pair-red-"+name, brief.receipt)
	add := []string{"add", "--", p.file()}
	if _, err = t.call([]byte(p.source(part)), "tee", "--", p.file()); err != nil {
		return nil, err
	}
	if p.task == "T1" {
		if _, err = t.call([]byte(fanoutExample), "tee", "-a", "--", workflow.TestFile); err != nil {
			return nil, err
		}
		add = append(add, workflow.TestFile)
	}
	for _, args := range [][]string{add, {"commit", "-qm", "Correct " + p.name}} {
		if _, err = fanoutGit(t, args...); err != nil {
			return nil, err
		}
	}
	if head, err = fanoutGit(t, "rev-parse", "HEAD"); err != nil {
		return nil, err
	}
	moveFact(t, "pair-written-"+name, head)
	return []byte(`{"status":"done"}`), nil
}

// pairChecked is one package gate of the delivery: its candidate and the authors' commits that candidate holds.
type pairChecked struct {
	Candidate string   `json:"candidate"`
	Holds     []string `json:"holds"`
}

// both reports whether the candidate holds work of each author.
func (c pairChecked) both() bool {
	return slices.Contains(c.Holds, "opening") &&
		(slices.Contains(c.Holds, "closing") || slices.Contains(c.Holds, "closing-again"))
}

func pairChecks(events []journeys.Event) ([]pairChecked, error) {
	var checks []pairChecked
	for _, e := range events {
		if e.Name != pairCheck {
			continue
		}
		var c pairChecked
		if err := json.Unmarshal(e.Data, &c); err != nil {
			return nil, err
		}
		checks = append(checks, c)
	}
	return checks, nil
}

var (
	pairGreeting  = regexp.MustCompile(`greeting_test\.go:\d+: greeting\(\) = "([^"]*)", want "hello"`)
	pairCandidate = regexp.MustCompile(`, at commit ([0-9a-f]{40})\.\n`)
	pairShown     = regexp.MustCompile(`^candidate ([0-9a-f]{40}), stored base `)
)

// pairPrints is how the triage states a wrong greeting, which is all the recovery prompt says of the failed output.
func pairPrints(greeting string) string { return "The program prints " + greeting + "." }

// pairChange reads one part of the Change through the step's own tool.
func pairChange(t *turn, query map[string]string) (string, error) {
	query["id"] = director.ChangeID
	input, err := json.Marshal(query)
	if err != nil {
		return "", err
	}
	out, err := t.call(input, ordinaryOrrery, "tool", "change_get")
	return string(out), err
}

// pairTriage attributes a failed package gate to its candidate from the output it was given.
func pairTriage(t *turn) ([]byte, error) {
	line, commit := pairGreeting.FindStringSubmatch(t.Prompt), pairCandidate.FindStringSubmatch(t.Prompt)
	checks, err := pairChecks(t.rec.Snapshot())
	if err != nil || line == nil || commit == nil || len(checks) == 0 ||
		checks[len(checks)-1].Candidate != commit[1] {
		return nil, errors.New("triage lacks the failed greeting of the last candidate")
	}
	moveFact(t, pairTriaged, commit[1])
	return json.Marshal(map[string]string{
		"status": "done", "verdict": kinds.TriageChange, "citation": line[0],
		"reason": pairPrints(line[1]) + " A rerun of the same candidate prints it again.",
	})
}

// pairRecovery answers a failed combination. The planner must be shown both contributions, and reads both sources from
// the candidate itself, before it keeps the first and sends the second back. A lone contribution's failure leaves
// nothing to decide, because the other author is still working.
func (w *pairedTwo) pairRecovery(ctx context.Context, t *turn) ([]byte, error) {
	if err := w.noPublication(ctx); err != nil {
		return nil, err
	}
	events := t.rec.Snapshot()
	checks, err := pairChecks(events)
	if err != nil || len(checks) == 0 {
		return nil, errors.New("unexpected replan")
	}
	last := checks[len(checks)-1]
	ret := map[string]any{"status": "done", "outcome": "complete", "tasks": []any{}, "questions": []any{}}
	if !last.both() {
		moveFact(t, pairNeedless, last.Candidate)
		ret["actions"] = []any{}
		ret["decisions"] = []string{"The other author has not returned. Its work completes the greeting."}
		return json.Marshal(ret)
	}
	if !w.broken || movedHead(events, pairDecision) != "" {
		return nil, errors.New("unexpected recovery")
	}
	if !strings.Contains(t.Prompt, "Done gate check failed") || !strings.Contains(t.Prompt, pairPrints("helllo")) {
		return nil, errors.New("the recovery does not show the combined failure")
	}
	// The prompt names neither the candidate nor the commits in it. The planner's own tool does.
	page, err := pairChange(t, map[string]string{"part": "tasks"})
	if err != nil {
		return nil, err
	}
	shown := pairShown.FindStringSubmatch(page)
	if len(shown) < 2 || shown[1] != last.Candidate {
		return nil, errors.New("the Change does not name the failed candidate")
	}
	for i, part := range []string{pairedParts()[0].fixed, brokenClosing} {
		p := pairedParts()[i]
		task, readErr := pairChange(t, map[string]string{"part": "task", "task": p.task})
		if readErr != nil || !strings.Contains(task, movedHead(events, "pair-written-"+p.name)) {
			return nil, fmt.Errorf("the Change does not show %s's commit", p.task)
		}
		source, readErr := fanoutGit(t, "show", shown[1]+":"+p.file())
		if readErr != nil || source != strings.TrimSpace(p.source(part)) {
			return nil, errors.New("the failed candidate does not hold both contributions")
		}
	}
	moveFact(t, pairDecision, last.Candidate)
	ret["actions"] = []planner.EngineAction{{Kind: "send_back", Args: `{"task":2}`, Reason: pairSendBack}}
	ret["decisions"] = []string{pairSendBack}
	return json.Marshal(ret)
}

func (w *pairedTwo) reviewPair(ctx context.Context, t *turn) ([]byte, error) {
	p, err := parseOrdinaryReview(t.Prompt)
	if err != nil {
		return nil, err
	}
	if err := w.noPublication(ctx); err != nil {
		return nil, err
	}
	if p.brief.Origin != p.brief.AgreementBase || p.brief.Origin != *w.initial.Load() {
		return nil, errors.New("the paired review expected a stable destination")
	}
	receipts := w.pairReceipts(p.brief.BeforeAfter, t.rec.Snapshot())
	return reviewWithChanges(ctx, t, p, func(call witness.Call, b ordinaryBrief) ([]ordinaryChallenge, error) {
		return w.pairedChanges(call, b, receipts)
	})
}

// finishPair reports every part and package gate from the go observer while the delivery runs.
func (w *pairedTwo) finishPair(
	ctx context.Context, rec journeys.Recorder, deliver func(context.Context, journeys.Recorder) error,
) error {
	pipe, err := os.OpenFile(pairPipe, os.O_RDWR|unix.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			var run, head string
			var code int
			_, readErr := fmt.Fscanln(pipe, &run, &head, &code)
			if errors.Is(readErr, os.ErrClosed) {
				return
			}
			if readErr == nil {
				readErr = w.observeRun(ctx, rec, run, head, code)
			}
			if readErr != nil {
				rec.Emit(journeys.Event{Source: "observer", Kind: journeys.Proof, Name: pairStopped, Outcome: "failed"})
				return
			}
		}
	}()
	err = errors.Join(deliver(ctx, rec), pipe.Close())
	<-done
	if err != nil {
		(&detour{delivery: w.delivery}).recordStop(ctx, rec)
		return err
	}
	candidate, err := approvedCandidate(rec.Snapshot())
	if err != nil {
		return err
	}
	return observeRepairs(ctx, rec, *w.initial.Load(), candidate)
}

func (w *pairedTwo) observeRun(ctx context.Context, rec journeys.Recorder, run, head string, code int) error {
	e := wakeFact("pair-"+run, head)
	if code != 0 {
		e.Outcome = "failed"
	}
	events := rec.Snapshot()
	if run != "check" {
		rec.Emit(e)
		if run == "capture-opening" && code == 0 && head == movedHead(events, "pair-written-opening") {
			rec.Emit(wakeFact(pairHandedOff, head))
		}
		return nil
	}
	// Git holds the candidate's ancestry whatever the controller says it composed.
	c := pairChecked{Candidate: head, Holds: []string{}}
	for _, name := range []string{"opening", "closing", "closing-again"} {
		commit := movedHead(events, "pair-written-"+name)
		if commit == "" {
			continue
		}
		missing, err := findingGitHost().Git(ctx, hostexec.GitCall{
			Dir: w.rt.Repo, Args: []string{"rev-list", "--count", commit, "^" + head},
		})
		if err != nil {
			return errors.New("cannot read the candidate's ancestry")
		}
		if strings.TrimSpace(string(missing)) == "0" {
			c.Holds = append(c.Holds, name)
		}
	}
	data, err := json.Marshal(c)
	if err != nil {
		return err
	}
	// Reports keep the phase and drop the data, so a failed run still shows whose work each gate judged.
	e.Data, e.Phase = data, strings.Join(c.Holds, "+")
	rec.Emit(e)
	if !c.both() {
		rec.Emit(wakeFact(pairPremature, head))
	}
	return nil
}
