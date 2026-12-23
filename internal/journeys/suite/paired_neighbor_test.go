package suite

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"connectrpc.com/connect"
	"golang.org/x/sys/unix"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/witness"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
	"github.com/joshsymonds/orrery/internal/planner"
)

const (
	pairedNeighborCase = "delivery-paired-neighbor"
	pairNeighbor       = "neighbor"
	pairLanded         = "pair-landed"  // Observer: the Change branch once it holds the neighbor's commit.
	pairWaiting        = "pair-waiting" // Owner: every task while the second author is still held.
	// pairWaits is the opening accepted but not integrated, its peer unwritten and the neighbor accepted. The branch
	// moves before the store records the integration, so the neighbor's place is left to Git and the package gate.
	pairWaits = "T1 done/integrate, T2 open/implement, T3 done"
)

// pairedNeighbor adds a task outside the group to the two authors. It is written once the opening's proof has passed,
// and the closing is written only after it lands, so it can land only while the closing is held.
type pairedNeighbor struct{ *pairedTwo }

func neighborParts() []pairedPart {
	return append(pairedParts(), pairedPart{
		pairedRepair{pairNeighbor, "alone", "beside"}, "T3", "TestNeighbor", `strings.HasPrefix(neighbor(), "be")`,
	})
}

// deliveryPairedNeighbor's base passes its package gate, as the neighbor needs. Each part's test is overlaid there and
// committed by its author, and the opening's author commits the greeting's real expectation.
func deliveryPairedNeighbor() journeys.Scenario {
	w := &pairedNeighbor{&pairedTwo{delivery: pairedDelivery()}}
	w.files[regressionWitness] = w.files[workflow.TestFile]
	w.files[workflow.TestFile] = regressionDelivery().files[workflow.TestFile]
	for _, p := range neighborParts() {
		w.files[p.file()] = p.source(p.broken)
		w.files["testdata/"+p.testFile()] = p.testSource()
		w.files[p.name+"-overlay.json"] = fmt.Sprintf(`{"Replace":{%q:"testdata/%s"}}`, p.testFile(), p.testFile())
		if p.name != pairNeighbor {
			w.files[".orrery/project.toml"] += p.gate()
		}
	}
	w.configure = func() error {
		if err := recordGates(); err != nil {
			return err
		}
		if err := unix.Mkfifo(pairPipe, 0o600); err != nil {
			return err
		}
		return os.WriteFile("/work/bin/go", []byte(neighborCounter()), 0o700)
	}
	w.participant = w.play
	deliver := w.finish
	w.finish = func(ctx context.Context, rec journeys.Recorder) error { return w.finishPair(ctx, rec, deliver) }
	sc := w.scenario()
	setup := sc.Setup
	sc.Setup = func(ctx context.Context, rec journeys.Recorder) error {
		if err := setup(ctx, rec); err != nil {
			return err
		}
		return installRefHook(w.rt.Repo, siblingHook)
	}
	return w.check(sc)
}

// neighborCounter is pairCounter for three parts whose captures overlay their test.
func neighborCounter() string {
	return strings.NewReplacer(
		"for part in opening closing;", "for part in opening closing "+pairNeighbor+";",
		`is test -count=1 -v -run "$name" .`, `is test "-overlay=$part-overlay.json" -count=1 -v -run "$name" .`,
	).Replace(pairCounter())
}

func (w *pairedNeighbor) play(ctx context.Context, t *turn) (string, error) {
	var err error
	switch {
	case t.role == "planner" && !w.planned.Swap(true):
		t.Structured, err = regressionPlan(pairWhy, neighborTasks()...)
	case t.role == workflow.Writer:
		t.Structured, err = w.write(ctx, t)
	case t.role == "verifier" && ordinaryReviewPrompt(t.Prompt):
		t.Structured, err = w.review(ctx, t)
	case t.role == "director":
		return w.standard(ctx, t)
	default:
		return "", errors.New("unexpected neighbor turn")
	}
	return string(t.Structured), err
}

func neighborTasks() []*planner.Task {
	parts := neighborParts()
	tasks := pairTasks(parts)
	for i, task := range tasks {
		file := parts[i].testFile()
		task.Files, task.TestChanges = append(task.Files, file), append(task.TestChanges, file)
		task.Evidence.Capture = slices.Insert(task.Evidence.Capture, 3, "-overlay="+parts[i].name+"-overlay.json")
	}
	neighbor := tasks[2]
	neighbor.IntegrationGroup, neighbor.Requirements, neighbor.Gate = 0, []string{}, workflow.Gate
	neighbor.Deliverable = "neighbor() returns beside in neighbor.go, so TestNeighbor passes. The greeting does not use it."
	return tasks
}

// changed is every file an author writes, by path.
func (w *pairedNeighbor) changed(p pairedPart) map[string]string {
	files := map[string]string{p.file(): p.source(p.fixed), p.testFile(): p.testSource()}
	if p.task == "T1" {
		files[workflow.TestFile] = w.files[regressionWitness] + fanoutExample
	}
	return files
}

func (w *pairedNeighbor) write(ctx context.Context, t *turn) ([]byte, error) {
	m := regressionTask.FindStringSubmatch(t.Prompt)
	i := slices.IndexFunc(neighborParts(), func(p pairedPart) bool { return len(m) > 1 && p.task == m[1] })
	if i < 0 {
		return nil, errors.New("unexpected author")
	}
	p := neighborParts()[i]
	capture := "Capture: /usr/bin/env go test -overlay=" + p.name + "-overlay.json -count=1 -v -run '^" + p.test + "$' ."
	brief, err := readCaptureBrief(t.Prompt, capture, p.test)
	if err != nil {
		return nil, err
	}
	head, err := fanoutGit(t, "rev-parse", "HEAD")
	if err != nil || head != brief.base || head != *w.initial.Load() {
		return nil, errors.New("the author needs its failed part at the agreed base")
	}
	moveFact(t, "pair-base-"+p.name, head)
	switch p.task {
	case "T2":
		err = w.holdClosing(ctx, t)
	case "T3":
		err = awaitReport(ctx, t, pairHandedOff)
	}
	if err != nil {
		return nil, err
	}
	for name, content := range w.changed(p) {
		if _, err = t.call([]byte(content), "tee", "--", name); err != nil {
			return nil, err
		}
		if _, err = fanoutGit(t, "add", "--", name); err != nil {
			return nil, err
		}
	}
	if _, err = fanoutGit(t, "commit", "-qm", "Correct "+p.name); err != nil {
		return nil, err
	}
	if head, err = fanoutGit(t, "rev-parse", "HEAD"); err != nil {
		return nil, err
	}
	moveFact(t, "pair-written-"+p.name, head)
	return []byte(`{"status":"done"}`), nil
}

// holdClosing returns once the neighbor has landed, and records what the owner sees then. A half candidate or a failed
// turn ends the wait.
func (w *pairedNeighbor) holdClosing(ctx context.Context, t *turn) error {
	if err := awaitReport(ctx, t, "pair-written-"+pairNeighbor); err != nil {
		return err
	}
	wait, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	go func() {
		e, err := t.rec.Await(
			wait,
			func(e journeys.Event) bool { return e.Name == pairPremature || jointTurnFailed(e) },
		)
		if err == nil {
			stop(fmt.Errorf("%s came first", e.Name))
		}
	}()
	change := &sibling{detour: &detour{delivery: w.delivery}}
	landed, err := change.awaitLanded(wait, movedHead(t.rec.Snapshot(), "pair-written-"+pairNeighbor))
	if err != nil {
		return fmt.Errorf("the neighbor did not land alone: %w", errors.Join(err, context.Cause(wait)))
	}
	moveFact(t, pairLanded, landed)
	resp, err := w.rt.client.Epics.Get(ctx, connect.NewRequest(&v1.EpicsGetRequest{Id: director.ChangeID}))
	if err != nil {
		return err
	}
	states := make([]string, 0, len(neighborParts()))
	for _, task := range resp.Msg.GetBuildTasks() {
		state := task.GetId() + " " + task.GetStatus()
		if task.GetId() != "T3" {
			state += "/" + task.GetPlace()
		}
		states = append(states, state)
	}
	seen := strings.Join(states, ", ")
	t.rec.Emit(journeys.Event{
		Source: "owner", Kind: journeys.Protocol, Name: pairWaiting, Phase: seen, Outcome: "ok", Data: []byte(seen),
	})
	if seen != pairWaits {
		return fmt.Errorf("the opening is not waiting for its peer: %s", seen)
	}
	return nil
}

func (w *pairedNeighbor) review(ctx context.Context, t *turn) ([]byte, error) {
	p, err := parseOrdinaryReview(t.Prompt)
	if err != nil {
		return nil, err
	}
	if err := w.noPublication(ctx); err != nil {
		return nil, err
	}
	return reviewWithChanges(ctx, t, p, w.changes)
}

// changes requires all three contributions, nothing else, and each part's own failure and pass.
func (w *pairedNeighbor) changes(call witness.Call, b ordinaryBrief) ([]ordinaryChallenge, error) {
	want, paths := map[string]string{}, []string{}
	for _, p := range neighborParts() {
		if !strings.Contains(b.BeforeAfter, "--- FAIL: "+p.test+" ") ||
			!strings.Contains(b.BeforeAfter, "--- PASS: "+p.test+" ") {
			return nil, fmt.Errorf("the brief lacks %s's results", p.task)
		}
		for path, content := range w.changed(p) {
			want[path], paths = content, append(paths, path)
		}
	}
	_, repro, _ := strings.Cut(b.BeforeAfter, "\nReproduction R1 ")
	if !strings.Contains(repro, "--- FAIL: "+workflow.TestName+" ") || len(b.Skips) != 0 ||
		b.Origin != b.AgreementBase || b.Origin != *w.initial.Load() {
		return nil, errors.New("unexpected release scope or missing reproduction")
	}
	if _, err := call(nil, "git", "merge-base", "--is-ancestor", b.Origin, b.Candidate); err != nil {
		return nil, err
	}
	names, err := call(nil, "git", "diff", "--name-only", "--no-renames", b.Origin, b.Candidate, "--")
	slices.Sort(paths)
	if err != nil || !slices.Equal(strings.Fields(string(names)), paths) {
		return nil, errors.New("unexpected diff")
	}
	for _, path := range paths {
		got, showErr := call(nil, "git", "show", b.Candidate+":"+path)
		if showErr != nil || string(got) != want[path] {
			return nil, errors.New("a contribution is missing or altered")
		}
	}
	const seen = "The diff corrects opening.go and closing.go, changes neighbor.go and adds their tests."
	return []ordinaryChallenge{
		{Source: "agreement", Duty: "conformance", Challenge: "Are both parts corrected?", Finding: seen},
		{Source: "risk", Duty: "security", Challenge: "Does anything else change?", Finding: seen},
		{Source: "risk", Duty: "performance", Challenge: "Is there new work?", Finding: "Every part stays constant."},
		{
			Source:    "destination",
			Duty:      "release",
			Challenge: "Is it a fast-forward?",
			Finding:   "Git confirmed ancestry.",
		},
		{Source: "before-after", Duty: "assurance", Challenge: "Did each fail and pass?", Finding: b.BeforeAfter},
	}, nil
}
