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
	publishHeld      = "-held"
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
	Pushes               []pushAttempt
	Runs                 []publishedRun
	Steps                []string
}

// publishCut interrupts commission-cli after origin accepts main and again
// after it accepts the signed tag. With lost set, the holder and the Git
// client die too, so nobody receives origin's answer. Both cases require the
// exact work, decisions and owner record of the uninterrupted release, except
// for the authority a replacement step rechecks (see publishLostWork).
func publishCut(lost bool) journeys.Scenario {
	d, sc := commissionDelivery()
	sc.Name, sc.Groups = publishCutCase, []string{"delivery-publication"}
	if lost {
		sc.Name = publishLostCase
	}
	sc.Required = append(slices.Clone(sc.Required), "publication-cuts", "publication-effects", "publication-owner")
	actor, verdict := sc.Actor, sc.Verdict
	sc.Actor = func(ctx context.Context, rec journeys.Recorder) (err error) {
		origin, config := filepath.Join(findingHome, "origin.git"), filepath.Join(findingHome, ".gitconfig")
		cuts, err := armPublication(ctx, origin, config)
		if err != nil {
			return err
		}
		defer func() { err = errors.Join(err, cuts.close()) }()
		run, cancel := context.WithCancel(ctx)
		defer cancel()
		done := make(chan error, 1)
		go func() {
			for i, name := range []string{publishMain, publishTag} {
				if cutErr := d.interruptPublication(run, rec, cuts, name, i, lost); cutErr != nil {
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
			for i := range checks {
				if checks[i].Name == "delivery-work" {
					checks[i].Pass = publishLostWork(events) && commissionAttribution(events)
				}
			}
		}
		out, ok := readPublished(events)
		return append(checks,
			journeys.Check{Name: "publication-cuts", Pass: publishCutOrder(events, lost)},
			journeys.Check{Name: "publication-effects", Pass: ok && out.once() && out.pushedOnce(lost)},
			journeys.Check{Name: "publication-owner", Pass: ok && out.recovered()},
		)
	}
	return sc
}

func (d *delivery) interruptPublication(
	ctx context.Context, rec journeys.Recorder, cuts *publishCuts, name string, step int, lost bool,
) error {
	move, err := cuts.cuts[name].observe(ctx)
	if err != nil {
		return err
	}
	candidate, err := approvedCandidate(rec.Snapshot())
	if err != nil {
		return err
	}
	if got, readErr := readOrigin(ctx, "rev-parse", move.to+"^{commit}"); readErr != nil || got != candidate {
		return errors.New("origin accepted another revision")
	}
	if err := d.unsettled(ctx, step); err != nil {
		return err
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
	if !lost {
		// The restarted controller answers here while the first push still
		// waits for origin. The step's state is stored, so this does not show
		// that the controller has reattached to the holder. The verdict covers
		// that: one push, which ends, and no work by a replacement step.
		if err := d.unsettled(ctx, step); err != nil {
			return err
		}
		pushes, err := cuts.attempts()
		if err != nil {
			return err
		}
		if len(pushes) != step+1 || pushes[step].Exit != pushUnended {
			return fmt.Errorf("the held push ended or was repeated: %v", pushes)
		}
		rec.Emit(wakeFact(name+publishHeld, candidate))
	}
	return cuts.release(ctx, name)
}

// unsettled requires the owner to read the step as running.
func (d *delivery) unsettled(ctx context.Context, step int) error {
	r, err := d.release(ctx)
	if err != nil {
		return err
	}
	if steps := r.GetReleaseSteps(); len(steps) <= step || steps[step].GetState() != "running" {
		return errors.New("the controller already settled the step")
	}
	return nil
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
	refs, err := readOrigin(ctx, "for-each-ref", "--format=%(objectname) %(objecttype) %(*objectname) %(refname)")
	if err != nil {
		return err
	}
	out.Refs = strings.Split(refs, "\n")
	if out.Tag, err = readOrigin(ctx, "rev-parse", "refs/tags/v0.0.1"); err != nil {
		return err
	}
	if out.Effects, err = cuts.effects(); err != nil {
		return err
	}
	if out.Pushes, err = cuts.attempts(); err != nil {
		return err
	}
	r, err := d.release(ctx)
	if err != nil {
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
// and that origin holds exactly those refs. checkPin verifies the signature.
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

// pushedOnce requires one push command each for main, the tag and the pin, even
// where a repeat would change nothing. A lost client never reported its end.
func (p published) pushedOnce(lost bool) bool {
	exit := 0
	if lost {
		exit = pushUnended
	}
	return slices.Equal(p.Pushes, []pushAttempt{
		{p.Candidate + ":refs/heads/main", exit}, {"refs/tags/v0.0.1", exit}, {"HEAD:main", 0},
	})
}

// recovered requires each of the five steps to be recorded once, passed at the
// candidate in the same attempt. An interruption is not a failed step.
func (p published) recovered() bool {
	const steps = 5
	var want []publishedRun
	for position := int64(1); position <= steps && len(p.Runs) > 0; position++ {
		want = append(want, publishedRun{position, p.Runs[0].Attempt, true, p.Candidate})
	}
	return len(want) == steps && slices.Equal(p.Runs, want) &&
		slices.Equal(p.Steps, slices.Repeat([]string{"passed"}, steps))
}

// publishLostWork allows each of the two lost steps' replacements to discover
// both release obligations again. A step can publish, so its start is always
// authorized afresh. No recipe, gate or model runs again.
func publishLostWork(events []journeys.Event) bool {
	const lostSteps = 2
	want := commissionBudget(commissionCLI, events)
	want["gate/recipe-discovery"] += lostSteps * len(ordinaryObligations())
	got := map[string]int{}
	for _, e := range events {
		if key := commissionKey(e); key != "" {
			got[key]++
		}
	}
	return maps.Equal(got, want)
}

func publishCutOrder(events []journeys.Event, lost bool) bool {
	candidate, err := approvedCandidate(events)
	if err != nil {
		return false
	}
	var want, got []string
	facts := map[string]bool{}
	for _, name := range []string{publishMain, publishTag} {
		want = append(want, name+publishAccepted, "exit")
		if lost {
			want = append(want, name+publishLost)
		}
		want = append(want, "ready", name+publishRestarted)
		if !lost {
			want = append(want, name+publishHeld)
		}
		for _, fact := range []string{publishAccepted, publishLost, publishRestarted, publishHeld} {
			facts[name+fact] = true
		}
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

func TestPublishCutOutcome(t *testing.T) {
	t.Parallel()
	id := func(c string) string { return strings.Repeat(c, 40) }
	outcome := func() published {
		p := published{Base: id("a"), Candidate: id("b"), Tag: id("c"), Steps: slices.Repeat([]string{"passed"}, 5)}
		p.Effects = []string{
			p.Base + " " + p.Candidate + " refs/heads/main", unborn + " " + p.Tag + " refs/tags/v0.0.1",
		}
		p.Refs = []string{
			p.Candidate + " commit  refs/heads/main", p.Tag + " tag " + p.Candidate + " refs/tags/v0.0.1",
		}
		for position := int64(1); position <= 5; position++ {
			p.Runs = append(p.Runs, publishedRun{position, 0, true, p.Candidate})
		}
		return p
	}
	if p := outcome(); !p.once() || !p.recovered() {
		t.Fatal("rejected one publication")
	}
	for name, change := range map[string]func(*published){
		"second tag":  func(p *published) { p.Effects = append(p.Effects, unborn+" "+id("d")+" refs/tags/v0.0.2") },
		"second push": func(p *published) { p.Effects = slices.Insert(p.Effects, 1, p.Effects[0]) },
		"missing tag": func(p *published) { p.Effects = p.Effects[:1] },
		"extra ref":   func(p *published) { p.Refs = append(p.Refs, id("d")+" commit  refs/heads/other") },
		"moved main":  func(p *published) { p.Refs[0] = id("d") + " commit  refs/heads/main" },
		"light tag":   func(p *published) { p.Refs[1] = p.Candidate + " commit  refs/tags/v0.0.1" },
	} {
		bad := outcome()
		if change(&bad); bad.once() {
			t.Errorf("accepted %s", name)
		}
	}
	for name, change := range map[string]func(*published){
		"failed run":     func(p *published) { p.Runs = slices.Insert(p.Runs, 0, publishedRun{Position: 1}) },
		"repeated run":   func(p *published) { p.Runs = append(p.Runs, p.Runs[4]) },
		"missing run":    func(p *published) { p.Runs = p.Runs[1:] },
		"later attempt":  func(p *published) { p.Runs[1].Attempt++ },
		"other revision": func(p *published) { p.Runs[4].Head = p.Base },
		"open step":      func(p *published) { p.Steps[1] = "running" },
	} {
		bad := outcome()
		if change(&bad); bad.recovered() {
			t.Errorf("accepted %s", name)
		}
	}
}

// A repeated push that finds origin up to date succeeds and leaves the effects
// and refs of one publication.
func TestPublishCutPushes(t *testing.T) {
	t.Parallel()
	base, candidate, tag := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)
	outcome := func(exit int) published {
		return published{
			Base: base, Candidate: candidate, Tag: tag,
			Effects: []string{base + " " + candidate + " refs/heads/main", unborn + " " + tag + " refs/tags/v0.0.1"},
			Refs:    []string{candidate + " commit  refs/heads/main", tag + " tag " + candidate + " refs/tags/v0.0.1"},
			Pushes: []pushAttempt{
				{candidate + ":refs/heads/main", exit}, {"refs/tags/v0.0.1", exit}, {"HEAD:main", 0},
			},
		}
	}
	for lost, exit := range map[bool]int{false: 0, true: pushUnended} {
		if p := outcome(exit); !p.once() || !p.pushedOnce(lost) {
			t.Errorf("lost %v: rejected one push each", lost)
		}
		if outcome(exit).pushedOnce(!lost) {
			t.Errorf("lost %v: accepted the other ending", lost)
		}
		for i, push := range outcome(0).Pushes {
			repeated, missing := outcome(exit), outcome(exit)
			repeated.Pushes = slices.Insert(repeated.Pushes, i+1, push)
			missing.Pushes = slices.Delete(missing.Pushes, i, i+1)
			if repeated.pushedOnce(lost) {
				t.Errorf("lost %v: accepted a repeated push of %s", lost, push.Refspec)
			}
			if missing.pushedOnce(lost) {
				t.Errorf("lost %v: accepted no push of %s", lost, push.Refspec)
			}
		}
	}
}

// Mutations of the order need the approval only the complete trace carries.
func TestPublishCutOrder(t *testing.T) {
	t.Parallel()
	review, err := json.Marshal(ordinaryReviewed{Candidate: wakeCandidate, Claims: ordinaryObligations()})
	if err != nil {
		t.Fatal(err)
	}
	daemon := func(phase, outcome string) journeys.Event {
		return journeys.Event{Source: "fixture", Kind: journeys.Process, Name: "daemon", Phase: phase, Outcome: outcome}
	}
	for _, lost := range []bool{false, true} {
		events := []journeys.Event{{
			Source: "reviewer", Kind: journeys.Proof, Name: ordinaryReviewEvent, Role: "verifier",
			Outcome: ordinaryApproved, Data: review,
		}}
		for _, name := range []string{publishMain, publishTag} {
			events = append(events, wakeFact(name+publishAccepted, wakeCandidate), daemon("exit", "killed"))
			if lost {
				events = append(events, wakeFact(name+publishLost, wakeCandidate))
			}
			events = append(events, daemon("ready", ""), wakeFact(name+publishRestarted, wakeCandidate))
			if !lost {
				events = append(events, wakeFact(name+publishHeld, wakeCandidate))
			}
		}
		if !publishCutOrder(events, lost) || publishCutOrder(events, !lost) {
			t.Fatalf("lost %v: rejected both interruptions", lost)
		}
		for i := range events {
			if publishCutOrder(slices.Delete(slices.Clone(events), i, i+1), lost) {
				t.Errorf("lost %v: accepted a trace without %s %s", lost, events[i].Name, events[i].Phase)
			}
			if i > 1 {
				swapped := slices.Clone(events)
				swapped[i-1], swapped[i] = swapped[i], swapped[i-1]
				if publishCutOrder(swapped, lost) {
					t.Errorf("lost %v: accepted %s before its cause", lost, events[i].Name)
				}
			}
		}
	}
}
