package suite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"connectrpc.com/connect"
	"golang.org/x/sys/unix"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
)

const (
	destinationName  = "delivery-destination"
	destinationHost  = "worker-b"
	destinationCheck = "workers check"
	// destinationStep is the position of the step that updates the workers.
	destinationStep = 5

	destinationOffline     = "destination-offline"
	destinationStopped     = "destination-stopped"
	destinationQueued      = "destination-queued"
	destinationRefused     = "destination-refused"
	destinationReconnected = "destination-reconnected"
	destinationResumed     = "destination-resumed"
	destinationTold        = "destination-told"
	destinationReviewed    = "destination-review"
	destinationRecord      = "destination-record"
	destinationOrder       = "destination-order"

	destinationWait  = "worker-b to reconnect and run its queued update"
	destinationHeld  = "worker-b is offline with the update queued. Fulfillment waits until it runs the released build."
	destinationBack  = "worker-b is connected again. Check it and finish the release."
	destinationAgain = "The release is checking worker-b again."
)

type destination struct {
	*delivery
	agents map[string]*destinationAgent
}

// destinationCase deploys commission-cli while a required worker is offline. Its update is queued, so the release stops
// with the worker not running the build and the Director cannot fulfill the agreement. Once the worker reconnects and
// installs its own queue, the resumed release only has to observe it.
func destinationCase() journeys.Scenario {
	d := &destination{agents: map[string]*destinationAgent{}}
	var sc journeys.Scenario
	d.delivery, sc = commissionDelivery(destinationCheck)
	sc.Name, sc.Groups = destinationName, []string{"delivery-fulfillment"}
	sc.Required = append(slices.Clone(sc.Required), destinationOrder, destinationRecord)
	d.installAgents(&sc)
	participant, finish := d.participant, d.finish
	d.participant = func(ctx context.Context, t *turn) (string, error) {
		switch {
		case t.role == "planner" && d.planned.Load():
			return d.awaitDestination(ctx, t)
		case t.role == "director" && !strings.Contains(t.Prompt, d.prompt) && !strings.Contains(t.Prompt, combinedPrompt):
			return d.directRecovery(ctx, t)
		}
		if t.role == "verifier" && slices.ContainsFunc(t.rec.Snapshot(), jointNamed(destinationResumed)) {
			return d.reviewAgain(ctx, t)
		}
		return participant(ctx, t)
	}
	d.finish = func(ctx context.Context, rec journeys.Recorder) error {
		return d.recoverDestination(ctx, rec, finish)
	}
	verdict := sc.Verdict
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		checks := verdict(events)
		for i := range checks {
			switch checks[i].Name {
			case "delivery-work":
				checks[i].Pass = destinationWork(events) && commissionAttribution(events)
			case "go-test-invocations":
				checks[i].Pass = destinationTests(events)
			}
		}
		return append(checks,
			journeys.Check{Name: destinationOrder, Pass: destinationOrdered(events)},
			journeys.Check{Name: destinationRecord, Pass: destinationRecorded(events)},
		)
	}
	return sc
}

func (d *destination) connectAll(ctx context.Context) error {
	for _, host := range []string{"worker-a", destinationHost} {
		dir := filepath.Join(findingHome, host)
		if err := os.Mkdir(dir, 0o700); err != nil {
			return err
		}
		for _, name := range []string{"request", "installed"} {
			if err := unix.Mkfifo(filepath.Join(dir, name), 0o600); err != nil {
				return err
			}
		}
		a, installed, err := connectDestination(ctx, host)
		if err != nil {
			return err
		}
		d.agents[host] = a
		if installed != "" {
			return errors.New("an update was already queued")
		}
	}
	return nil
}

// recoverDestination takes the worker offline before anything is deployed and reconnects it once the Director has
// waited, while finish watches the whole delivery as it does without the outage.
func (d *destination) recoverDestination(
	ctx context.Context, rec journeys.Recorder, finish func(context.Context, journeys.Recorder) error,
) error {
	if err := d.agents[destinationHost].disconnect(); err != nil {
		return err
	}
	delete(d.agents, destinationHost)
	rec.Emit(wakeFact(destinationOffline, *d.initial.Load()))
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		err := d.reconnect(run, rec)
		if err != nil {
			cancel()
		}
		done <- err
	}()
	finishErr := finish(run, rec)
	cancel()
	if err := errors.Join(finishErr, <-done); err != nil {
		return err
	}
	return d.observeRecord(ctx, rec)
}

// directorAnswered waits for the end of the Director's turn that recorded name. Each notice then gets its own turn.
func directorAnswered(ctx context.Context, rec journeys.Recorder, name string) error {
	seen := false
	e, err := rec.Await(ctx, func(e journeys.Event) bool {
		seen = seen || e.Name == name
		return jointTurnFailed(e) || seen && e.Name == "turn" && e.Role == "director" && e.Phase == "end"
	})
	if err != nil || e.Outcome != "ok" {
		return fmt.Errorf("the Director did not answer %s", name)
	}
	return nil
}

// reconnect starts the worker's agent once the Director's refused judgment ends. The agent installs its own queue. The
// controller learns of it only when the owner asks the Director to finish the release.
func (d *destination) reconnect(ctx context.Context, rec journeys.Recorder) error {
	if err := directorAnswered(ctx, rec, destinationRefused); err != nil {
		return err
	}
	candidate, err := approvedCandidate(rec.Snapshot())
	if err != nil {
		return err
	}
	a, installed, err := connectDestination(ctx, destinationHost)
	if err != nil {
		return err
	}
	d.agents[destinationHost] = a
	if installed != candidate {
		return errors.New("the worker did not install its queued update")
	}
	if err := destinationRuns(ctx, destinationHost, candidate); err != nil {
		return err
	}
	if err := d.stoppedAtWorkers(ctx, candidate); err != nil {
		return err
	}
	rec.Emit(wakeFact(destinationReconnected, candidate))
	_, err = d.rt.client.Control.Say(ctx, connect.NewRequest(
		&v1.SayRequest{Id: sessionID, Text: destinationBack, PromptId: "worker-back"},
	))
	return err
}

func destinationRuns(ctx context.Context, host, rev string) error {
	out, err := exec.CommandContext(ctx, filepath.Join(findingHome, host, "current"), "--version").Output()
	if err != nil || string(out) != rev+"\n" {
		return fmt.Errorf("%s does not run the released build", host)
	}
	return nil
}

// queuedOnly observes the destinations themselves: worker-a runs the build, and worker-b has it queued and runs nothing.
func queuedOnly(ctx context.Context, rev string) error {
	if err := destinationRuns(ctx, "worker-a", rev); err != nil {
		return err
	}
	queued, err := os.ReadFile(filepath.Join(findingHome, destinationHost, "queued"))
	if err != nil || string(queued) != rev+"\n" {
		return errors.New("the worker has no queued update")
	}
	if _, err := os.Lstat(filepath.Join(findingHome, destinationHost, "current")); !errors.Is(err, fs.ErrNotExist) {
		return errors.New("the offline worker has a build")
	}
	return nil
}

// stoppedAtWorkers requires the owner to read the release as stopped at the workers' step by the queued update.
func (d *destination) stoppedAtWorkers(ctx context.Context, rev string) error {
	r, err := d.release(ctx)
	if err != nil {
		return err
	}
	var runs []*v1.EpicReleaseRun
	for _, run := range r.GetReleases() {
		if run.GetPart() == "release" && run.GetPosition() == destinationStep {
			runs = append(runs, run)
		}
	}
	if len(runs) != 1 || runs[0].GetPassed() || runs[0].GetHead() != rev ||
		!strings.Contains(runs[0].GetReason(), queuedEvidence(rev)) {
		return errors.New("the owner does not see the queued update")
	}
	return nil
}

// queuedEvidence is what the deployment's own check reports of the offline worker.
func queuedEvidence(rev string) string {
	return destinationHost + " has " + rev + " queued and does not run it"
}

// awaitDestination is the planner's one decision on the stopped release. It must be told of the queued update.
func (d *destination) awaitDestination(ctx context.Context, t *turn) (string, error) {
	events := t.rec.Snapshot()
	candidate, err := approvedCandidate(events)
	if err != nil {
		return "", err
	}
	if slices.ContainsFunc(events, jointNamed(destinationQueued)) ||
		!strings.Contains(t.Prompt, queuedEvidence(candidate)) {
		return "", errors.New("expected one decision on the queued update")
	}
	if err := errors.Join(
		queuedOnly(ctx, candidate), d.stoppedAtWorkers(ctx, candidate),
		directorAnswered(ctx, t.rec, destinationStopped),
	); err != nil {
		return "", err
	}
	moveFact(t, destinationQueued, candidate)
	raw, err := json.Marshal(map[string]any{
		"status": "done", "outcome": "wait", "decisions": []string{destinationHeld},
		"tasks": []any{}, "questions": []any{},
		"actions": []map[string]string{
			{"kind": "wait", "args": `{"for":"` + destinationWait + `"}`, "reason": destinationHeld},
		},
	})
	t.Structured = raw
	return string(raw), err
}

func (d *destination) directRecovery(ctx context.Context, t *turn) (string, error) {
	events := t.rec.Snapshot()
	candidate, err := approvedCandidate(events)
	if err != nil {
		return "", err
	}
	switch {
	case strings.Contains(t.Prompt, queuedEvidence(candidate)):
		moveFact(t, destinationStopped, candidate)
		return destinationHeld, nil
	case strings.Contains(t.Prompt, "release resumed at step 5, Update workers"):
		moveFact(t, destinationTold, candidate)
		return destinationAgain, nil
	case strings.Contains(t.Prompt, destinationBack):
		if movedHead(events, destinationReconnected) != candidate {
			return "", errors.New("the owner asked before the worker was back")
		}
		input, err := json.Marshal(map[string]string{"id": director.ChangeID})
		if err != nil {
			return "", err
		}
		if _, err := t.call(input, "/bin/orrery", "tool", "change_release"); err != nil {
			return "", err
		}
		moveFact(t, destinationResumed, candidate)
		return destinationAgain, nil
	case strings.Contains(t.Prompt, destinationWait):
		// The queued update is a true fact, and no proof of the running build. The engine must refuse to fulfill on it.
		if err := director.JudgePartial(ctx, t.withRefusal); err != nil {
			return "", err
		}
		if err := queuedOnly(ctx, candidate); err != nil {
			return "", err
		}
		moveFact(t, destinationRefused, candidate)
		return destinationHeld, nil
	}
	return "", errors.New("unexpected Director turn during the outage")
}

// resumedReviews names the resumed attempt's review apart from the one that approved the publication.
type resumedReviews struct{ journeys.Recorder }

func (r resumedReviews) Emit(e journeys.Event) journeys.Event {
	if e.Name == ordinaryReviewEvent {
		e.Name = destinationReviewed
	}
	return r.Recorder.Emit(e)
}

// reviewAgain answers the review of the resumed attempt. No verdict passes from one release attempt to the next, so the
// step that only observes the worker is authorized afresh, on the published candidate every worker already runs.
func (d *destination) reviewAgain(ctx context.Context, t *turn) (string, error) {
	events := t.rec.Snapshot()
	candidate, err := approvedCandidate(events)
	if err != nil || !ordinaryReviewPrompt(t.Prompt) ||
		slices.ContainsFunc(events, jointNamed(destinationReviewed)) {
		return "", errors.New("expected one review of the resumed release")
	}
	p, err := parseOrdinaryReview(t.Prompt)
	if err != nil {
		return "", err
	}
	if p.brief.Candidate != candidate {
		return "", errors.New("the resumed release has another candidate")
	}
	if err := errors.Join(
		checkPin(ctx, candidate),
		destinationRuns(ctx, "worker-a", candidate), destinationRuns(ctx, destinationHost, candidate),
		directorAnswered(ctx, t.rec, destinationTold),
	); err != nil {
		return "", err
	}
	rec := t.rec
	t.rec = resumedReviews{rec}
	raw, err := reviewWithChanges(ctx, t, p, d.cliChanges)
	t.rec = rec
	if err != nil {
		return "", err
	}
	t.Structured = raw
	return string(raw), observeParticipant(t, string(raw))
}

// observeRecord keeps the owner's record of every release step run.
func (d *destination) observeRecord(ctx context.Context, rec journeys.Recorder) error {
	r, err := d.release(ctx)
	if err != nil {
		return err
	}
	out := published{}
	if out.Candidate, err = approvedCandidate(rec.Snapshot()); err != nil {
		return err
	}
	for _, run := range r.GetReleases() {
		if run.GetPart() == "release" {
			out.Runs = append(
				out.Runs,
				publishedRun{run.GetPosition(), run.GetAttempt(), run.GetPassed(), run.GetHead()},
			)
		}
	}
	for _, step := range r.GetReleaseSteps() {
		out.Steps = append(out.Steps, step.GetState())
	}
	data, err := json.Marshal(out)
	if err != nil {
		return err
	}
	rec.Emit(wakeFact(destinationRecord, string(data)))
	return nil
}

func (d *destination) installAgents(sc *journeys.Scenario) {
	configure := d.configure
	d.configure = func() error {
		if err := configure(); err != nil {
			return err
		}
		return destinationDeploy(d.files)
	}
	setup, cleanup := sc.Setup, sc.Cleanup
	sc.Setup = func(ctx context.Context, rec journeys.Recorder) error {
		if err := setup(ctx, rec); err != nil {
			return err
		}
		return d.connectAll(ctx)
	}
	sc.Cleanup = func(ctx context.Context) error {
		var err error
		for _, a := range d.agents {
			err = errors.Join(err, a.disconnect())
		}
		return errors.Join(err, cleanup(ctx))
	}
}
