package suite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
)

const (
	publishCutCase  = "publication-cut"
	publishLostCase = "publication-cut-lost"

	publishAccepted  = "-accepted"
	publishLost      = "-lost"
	publishRestarted = "-restarted"
	publishResumed   = "-resumed"
	publishOutcome   = "publication-outcome"
)

// publishedRun is one recorded run of a release step, as the owner reads it.
type publishedRun struct {
	Position, Attempt int64
	Passed            bool
	Head              string
}

// published is the private origin after delivery, read with Git beside the
// owner's record of the release.
type published struct {
	Base, Candidate, Tag string
	Refs, Effects        []string
	Runs                 []publishedRun
	Steps                []string
}

// publishCut interrupts commission-cli after origin accepts main and again
// after it accepts the signed tag. With lost set, the holder and the Git
// client die too, so nobody receives origin's answer and the Planner decides.
func publishCut(lost bool) journeys.Scenario {
	d, sc := commissionDelivery()
	sc.Name, sc.Groups = publishCutCase, []string{"delivery-publication"}
	if lost {
		sc.Name = publishLostCase
		d.participant = resumePublication(d.participant)
	}
	sc.Required = append(slices.Clone(sc.Required), "publication-cuts", "publication-effects", "publication-owner")
	actor, verdict := sc.Actor, sc.Verdict
	sc.Actor = func(ctx context.Context, rec journeys.Recorder) (err error) {
		cuts, err := armPublication(filepath.Join(findingHome, "origin.git"))
		if err != nil {
			return err
		}
		defer func() { err = errors.Join(err, cuts.close()) }()
		run, cancel := context.WithCancel(ctx)
		defer cancel()
		done := make(chan error, 1)
		go func() {
			for i, name := range []string{publishMain, publishTag} {
				if cutErr := d.interruptPublication(run, rec, cuts, name, int64(i+1), lost); cutErr != nil {
					cancel()
					done <- fmt.Errorf("interrupt %s: %w", name, cutErr)
					return
				}
			}
			done <- nil
		}()
		actorErr := actor(run, rec)
		cancel()
		if err := errors.Join(actorErr, <-done); err != nil {
			return err
		}
		return d.observePublication(ctx, rec, cuts)
	}
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		checks := verdict(events)
		if lost {
			// Each lost step costs one more Planner decision and no other work.
			for i := range checks {
				if checks[i].Name == "delivery-work" {
					checks[i].Pass = publishLostWork(events) && commissionAttribution(events)
				}
			}
		}
		out, ok := readPublished(events)
		return append(checks,
			journeys.Check{Name: "publication-cuts", Pass: publishCutOrder(events, lost)},
			journeys.Check{Name: "publication-effects", Pass: ok && out.once()},
			journeys.Check{Name: "publication-owner", Pass: ok && out.recovered(lost)},
		)
	}
	return sc
}

func (d *delivery) interruptPublication(
	ctx context.Context, rec journeys.Recorder, cuts *publishCuts, name string, position int64, lost bool,
) error {
	move, err := cuts.cuts[name].observe(ctx)
	if err != nil {
		return err
	}
	candidate, err := approvedCandidate(rec.Snapshot())
	if err != nil {
		return err
	}
	if got, readErr := readOrigin(ctx,"rev-parse", move.to+"^{commit}"); readErr != nil || got != candidate {
		return errors.New("origin accepted another revision")
	}
	epic, err := d.release(ctx)
	if err != nil {
		return err
	}
	if steps := epic.GetReleaseSteps(); int64(len(steps)) < position || steps[position-1].GetState() != "running" {
		return errors.New("the owner already sees the step settled")
	}
	rec.Emit(wakeFact(name+publishAccepted, candidate))
	if err := d.rt.CrashDaemon(); err != nil {
		return err
	}
	if lost {
		if err := cuts.loseClient(name); err != nil {
			return err
		}
		rec.Emit(wakeFact(name+publishLost, candidate))
	}
	if err := d.rt.Restart(ctx, "daemon"); err != nil {
		return err
	}
	rec.Emit(wakeFact(name+publishRestarted, candidate))
	return cuts.release(name)
}

// resumePublication answers the Planner turn each lost step starts. It gives
// no word about the refs: the resumed step must read origin itself.
func resumePublication(next script) script {
	return func(ctx context.Context, t *turn) (string, error) {
		if t.role != "planner" || !strings.Contains(t.Prompt, "Class: release_step") {
			return next(ctx, t)
		}
		name := publishMain
		if movedHead(t.rec.Snapshot(), publishMain+publishResumed) != "" {
			name = publishTag
		}
		event, err := t.rec.Await(ctx, func(e journeys.Event) bool { return e.Name == name+publishRestarted })
		if err != nil {
			return "", err
		}
		const why = "The holder died before origin answered. Read origin again and continue from what it holds."
		raw, err := json.Marshal(map[string]any{
			"status": "done", "decisions": []string{why}, "tasks": []any{}, "questions": []any{}, "outcome": "complete",
			"actions": []map[string]string{{"kind": "resume_release", "args": "{}", "reason": why}},
		})
		if err != nil {
			return "", err
		}
		moveFact(t, name+publishResumed, string(event.Data))
		t.Structured = raw
		return string(raw), nil
	}
}

func readOrigin(ctx context.Context, args ...string) (string, error) {
	out, err := originGit(ctx, args...)
	return strings.TrimSpace(string(out)), err
}

func (d *delivery) release(ctx context.Context) (*v1.EpicsGetResponse, error) {
	r, err := d.rt.client.Epics.Get(ctx, connect.NewRequest(&v1.EpicsGetRequest{Id: director.ChangeID}))
	if err != nil {
		return nil, fmt.Errorf("read release: %w", err)
	}
	return r.Msg, nil
}

func (d *delivery) observePublication(ctx context.Context, rec journeys.Recorder, cuts *publishCuts) error {
	candidate, err := approvedCandidate(rec.Snapshot())
	if err != nil {
		return err
	}
	out := published{Base: *d.initial.Load(), Candidate: candidate}
	refs, err := readOrigin(ctx,"for-each-ref", "--format=%(objectname) %(objecttype) %(*objectname) %(refname)")
	if err != nil {
		return err
	}
	out.Refs = strings.Split(refs, "\n")
	if out.Tag, err = readOrigin(ctx,"rev-parse", "refs/tags/v0.0.1"); err != nil {
		return err
	}
	if out.Effects, err = cuts.effects(); err != nil {
		return err
	}
	epic, err := d.release(ctx)
	if err != nil {
		return err
	}
	for _, run := range epic.GetReleases() {
		if run.GetPart() == "release" {
			out.Runs = append(out.Runs, publishedRun{run.GetPosition(), run.GetAttempt(), run.GetPassed(), run.GetHead()})
		}
	}
	for _, step := range epic.GetReleaseSteps() {
		out.Steps = append(out.Steps, step.GetState())
	}
	data, err := json.Marshal(out)
	if err != nil {
		return err
	}
	rec.Emit(journeys.Event{Source: "observer", Kind: journeys.Proof, Name: publishOutcome, Outcome: "ok", Data: data})
	return nil
}

func readPublished(events []journeys.Event) (out published, ok bool) {
	for _, e := range events {
		if e.Name != publishOutcome {
			continue
		}
		if ok || e.Source != "observer" || json.Unmarshal(e.Data, &out) != nil {
			return published{}, false
		}
		ok = true
	}
	return out, ok
}

// once requires a single effective update of main and a single annotated tag,
// and that origin holds exactly those.
func (p published) once() bool {
	return findingCommitID.MatchString(p.Candidate) && p.Base != p.Candidate && p.Tag != p.Candidate &&
		slices.Equal(p.Effects, []string{
			fmt.Sprintf("%s %s refs/heads/main", p.Base, p.Candidate),
			fmt.Sprintf("%s %s refs/tags/v0.0.1", unborn, p.Tag),
		}) && slices.Equal(p.Refs, []string{
		fmt.Sprintf("%s commit  refs/heads/main", p.Candidate),
		fmt.Sprintf("%s tag %s refs/tags/v0.0.1", p.Tag, p.Candidate),
	})
}

// recovered requires every step to pass once at the candidate. A lost step
// keeps its failure and passes at the next attempt.
func (p published) recovered(lost bool) bool {
	const steps = 5
	var want []publishedRun
	first := int64(0)
	if len(p.Runs) > 0 {
		first = p.Runs[0].Attempt
	}
	attempt := first
	for position := int64(1); position <= steps; position++ {
		if lost && position <= 2 {
			want = append(want, publishedRun{Position: position, Attempt: attempt})
			attempt++
		}
		want = append(want, publishedRun{position, attempt, true, p.Candidate})
	}
	got := slices.Clone(p.Runs)
	for i := range got {
		if !got[i].Passed {
			got[i].Head = ""
		}
	}
	return slices.Equal(got, want) && slices.Equal(p.Steps, slices.Repeat([]string{"passed"}, steps))
}

func publishCutOrder(events []journeys.Event, lost bool) bool {
	candidate, err := approvedCandidate(events)
	if err != nil {
		return false
	}
	var want, got []string
	facts := map[string]bool{}
	for _, name := range []string{publishMain, publishTag} {
		steps := []string{name + publishAccepted, "exit", "ready", name + publishRestarted}
		if lost {
			steps = []string{
				name + publishAccepted, "exit", name + publishLost, "ready", name + publishRestarted, name + publishResumed,
			}
		}
		for _, step := range steps {
			facts[step] = step != "exit" && step != "ready"
		}
		want = append(want, steps...)
	}
	for _, e := range events {
		switch {
		case e.Source == "observer" && facts[e.Name]:
			if e.Outcome != "ok" || string(e.Data) != candidate {
				return false
			}
			got = append(got, e.Name)
		case e.Source == "fixture" && e.Kind == journeys.Process && e.Name == "daemon" &&
			len(got) > 0 && len(got) < len(want):
			if e.Phase == "ready" || e.Phase == "exit" && e.Outcome == "killed" {
				got = append(got, e.Phase)
			}
		}
	}
	return slices.Equal(got, want)
}

func publishLostWork(events []journeys.Event) bool {
	want := commissionBudget(commissionCLI, events)
	want["start/planner"] += 2
	want["prompt/planner"] += 2
	got := map[string]int{}
	for _, e := range events {
		if key := commissionKey(e); key != "" {
			got[key]++
		}
	}
	return maps.Equal(got, want)
}

func TestPublishCutOutcome(t *testing.T) {
	t.Parallel()
	id := func(c string) string { return strings.Repeat(c, 40) }
	outcome := func(lost bool) published {
		p := published{Base: id("a"), Candidate: id("b"), Tag: id("c"), Steps: slices.Repeat([]string{"passed"}, 5)}
		p.Effects = []string{
			p.Base + " " + p.Candidate + " refs/heads/main", unborn + " " + p.Tag + " refs/tags/v0.0.1",
		}
		p.Refs = []string{
			p.Candidate + " commit  refs/heads/main", p.Tag + " tag " + p.Candidate + " refs/tags/v0.0.1",
		}
		attempt := int64(0)
		for position := int64(1); position <= 5; position++ {
			if lost && position <= 2 {
				p.Runs = append(p.Runs, publishedRun{position, attempt, false, p.Candidate})
				attempt++
			}
			p.Runs = append(p.Runs, publishedRun{position, attempt, true, p.Candidate})
		}
		return p
	}
	for _, lost := range []bool{false, true} {
		p := outcome(lost)
		if !p.once() || !p.recovered(lost) || p.recovered(!lost) {
			t.Fatalf("lost %v: rejected one publication", lost)
		}
		for name, change := range map[string]func(*published){
			"second tag": func(p *published) {
				p.Effects = append(p.Effects, unborn+" "+id("d")+" refs/tags/v0.0.2")
			},
			"second push": func(p *published) { p.Effects = slices.Insert(p.Effects, 1, p.Effects[0]) },
			"missing tag": func(p *published) { p.Effects = p.Effects[:1] },
			"extra ref":   func(p *published) { p.Refs = append(p.Refs, id("d")+" commit  refs/heads/other") },
			"moved main":  func(p *published) { p.Refs[0] = id("d") + " commit  refs/heads/main" },
			"light tag":   func(p *published) { p.Refs[1] = p.Candidate + " commit  refs/tags/v0.0.1" },
		} {
			bad := outcome(lost)
			change(&bad)
			if bad.once() {
				t.Errorf("lost %v: accepted %s", lost, name)
			}
		}
		for name, change := range map[string]func(*published){
			"repeated run":   func(p *published) { p.Runs = append(p.Runs, p.Runs[len(p.Runs)-1]) },
			"missing run":    func(p *published) { p.Runs = p.Runs[1:] },
			"other revision": func(p *published) { p.Runs[len(p.Runs)-1].Head = p.Base },
			"open step":      func(p *published) { p.Steps[1] = "running" },
		} {
			bad := outcome(lost)
			change(&bad)
			if bad.recovered(lost) {
				t.Errorf("lost %v: accepted %s", lost, name)
			}
		}
	}
}
