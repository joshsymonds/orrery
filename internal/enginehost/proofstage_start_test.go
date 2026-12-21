package enginehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

// Keep both the verifier and every scheduler offer in flight. At the barrier
// we can count starts without letting even the fastest recipe finish first.
type selectionBarrier struct {
	*exclusionScript
	setRecorder
	release chan struct{}
}

func (b *selectionBarrier) Start(ctx context.Context, s StepStart) (string, error) {
	id, err := b.exclusionScript.Start(ctx, s)
	<-b.release
	return id, err
}

func (b *selectionBarrier) Offer(
	ctx context.Context,
	auth proof.RunAuthority,
	sets []proof.MemberSet,
) ([]proof.RunWork, error) {
	work, err := b.setRecorder.Offer(ctx, auth, sets)
	<-b.release
	return work, err
}

func (b *selectionBarrier) groups() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	groups := make([]string, 0, len(b.sets))
	for _, set := range b.sets {
		groups = append(groups, strings.Join(set.Execution.Members, "+"))
	}
	slices.Sort(groups)
	return groups
}

func changedReaders(t *testing.T, r *proofReplay, recipe string, due, excluded int) []StageMember {
	t.Helper()
	_, report := legacyEmptyReport(t, exclusionCommit)
	m := report.Manifest
	m.Recipe, m.Coverage.Kind, m.Coverage.Members = recipe, "check-changed", nil
	m.SelectionBases[len(m.SelectionBases)-1] = commitRow(changedPathsInput, "proto/provider.proto")
	names := make([]string, 0, due+excluded)
	for i := range due + excluded {
		name := fmt.Sprintf("%s-%d", recipe, i)
		names = append(names, name)
		if i < due {
			m.Coverage.Members = append(m.Coverage.Members, name)
		} else {
			m.SelectionBases = append(m.SelectionBases, commitRow(name, "not applicable"))
		}
	}
	m.Coverage.Gaps = proof.InputGaps(m)
	seal(t, m)
	readers := make([]StageMember, 0, len(names))
	for _, name := range names {
		row := cleanSharedMember("gate/"+name, name, r, m, true)
		c := row.Set.Inputs.Receiver
		c.Phase, c.Requirement = m.Coverage.Kind, ""
		c.Scope.Base, c.Scope.Candidate = exclusionCommit, exclusionCommit
		row.Set.Inputs.Unknowns = slices.Clone(m.Coverage.Gaps)
		row.Obligation.GetObligation().Required = true
		row.Obligation.GetObligation().Recipe = recipe
		readers = append(readers, row)
	}
	return readers
}

func changedGate(t *testing.T) (exclusionRig, *selectionBarrier) {
	t.Helper()
	rig := newExclusionRig(t, nil, nil)
	rig.key.Stage, rig.key.Gate = TaskGate, "check_changed"
	rig.in = StageInventory{Binding: proof.StageBinding{
		Stage: rig.key.Stage, Gate: rig.key.Gate, Scope: proof.Scope{Required: true, Phases: []string{"check-changed"}},
	}}
	b := &selectionBarrier{exclusionScript: rig.model, release: make(chan struct{})}
	model, ok := rig.replay.host.Services.Model.(ProofModel)
	if !ok {
		t.Fatal("missing verifier")
	}
	model.Steps = b
	rig.replay.host.Services.Model = model
	rig.driver.Scheduler = b
	return rig, b
}

func selectionBatch(t *testing.T, rows []indexedChoice) string {
	t.Helper()
	for i := range rows {
		if rows[i].SeparateSample == nil {
			rows[i].SeparateSample = new(false)
		}
	}
	data, err := json.Marshal(map[string]any{"status": "done", "choices": rows})
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestMandatoryGroupsStartDuringReaderSelection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rig, b := changedGate(t)
		// 27 mandatory witnesses, 35 measured exclusions, including a
		// non-reader on the same manifest as a required group.
		want := map[string]int{"go-selected": 4, "repository": 2, "proto": 2, "generated": 12, "android": 3, "web": 4}
		groups := make([]string, 0, len(want))
		for _, recipe := range slices.Sorted(maps.Keys(want)) {
			excluded := 0
			if recipe == "web" {
				excluded = 1
			}
			readers := changedReaders(t, rig.replay, recipe, want[recipe], excluded)
			groups = append(groups, strings.Join(readers[0].Set.Inputs.Actual.Coverage.Members, "+"))
			rig.in.Members = append(rig.in.Members, readers...)
		}
		rig.in.Members = append(rig.in.Members, changedReaders(t, rig.replay, "scans", 0, 19)...)
		rig.in.Members = append(rig.in.Members, changedReaders(t, rig.replay, "scripts", 0, 15)...)
		answers := make([]indexedChoice, 0, 35)
		for i := range 35 {
			answers = append(
				answers,
				indexedChoice{
					Index:         i + 1,
					Action:        "inapplicable",
					Reason:        "reviewed exclusion",
					Uncertainties: []string{},
				},
			)
		}
		b.batch = []string{selectionBatch(t, answers)}
		var out []StageOutcome
		var err error
		go func() { out, err = rig.driver.Drive(t.Context(), rig.replay.auth, rig.key, rig.in) }()
		synctest.Wait()
		if got := b.groups(); !slices.Equal(got, groups) || len(rig.replay.filed) != 27 || len(rig.filing.done) != 0 {
			t.Errorf(
				"while selection blocked: started %v, filed %d, credited %d; want %v, 27, 0",
				got,
				len(rig.replay.filed),
				len(rig.filing.done),
				groups,
			)
		}
		if len(b.prompts) != 1 || strings.Count(b.prompts[0], `"Exclusion":true`) != 35 ||
			strings.Count(b.prompts[0], `"Index":`) != 35 {
			t.Errorf("want one selection of only the 35 exclusions, got %d prompts", len(b.prompts))
		}
		close(b.release)
		synctest.Wait()
		if err != nil || !slices.Equal(b.groups(), groups) || len(b.prompts) != 1 || len(rig.filing.done) != 35 ||
			len(rig.replay.filed) != 62 {
			t.Fatalf(
				"after selection: groups %v, prompts %d, exclusions %d, filed %d, err %.150v",
				b.groups(),
				len(b.prompts),
				len(rig.filing.done),
				len(rig.replay.filed),
				err,
			)
		}
		for i, row := range out {
			if i < 27 &&
				(row.Choice.GetCoverage().GetBasis() != forcedExecutionBasis || len(row.Work) != 1 || row.Review != nil) {
				t.Errorf("mandatory row %d: %+v", i, row)
			}
		}
	})
}

// A peer can only wait or request a separate admission. A sibling with a
// prior, in contrast, could still need the same run as its neighbor.
func TestMandatoryGroupsRespectSelectionAlternatives(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rig, b := changedGate(t)
		r := rig.replay
		peer := changedReaders(t, r, "peer", 2, 0)
		mixed := changedReaders(t, r, "mixed", 2, 0)
		mixed[1].Prior = stageFixture("prior", r).Prior
		prior := &mixed[1].Prior[0]
		prior.Attempt = proto.CloneOf(prior.Attempt)
		prior.Attempt.GetAttempt().Consumers = mixed[1].Set.Execution.Consumers
		samples := changedReaders(t, r, "sample", 3, 0)
		samples[2].Set.Inputs.Unknowns = []string{"unknown toolchain"}
		rig.in.Floor.Independent = []string{samples[1].Obligation.Id}
		rig.in.Members = slices.Concat(peer, mixed, samples)

		other := rig.key
		other.Gate = "other"
		sub := &r.host.subscriptions
		release := sub.enter([]string{"active"}, StageInventory{Members: slices.Clone(peer)}, other)
		defer release()
		defer sub.enter([]string{"", "active"}, rig.in, rig.key)()
		if rig.in.Members[1].ready == nil {
			t.Fatal("missing producer subscription")
		}
		answers := make([]indexedChoice, 0, 3)
		for i := range 3 {
			answers = append(
				answers,
				indexedChoice{
					Index:          i + 1,
					Action:         "run",
					Reason:         "run or wait",
					SeparateSample: new(bool),
					Uncertainties:  []string{},
				},
			)
		}
		b.batch = []string{selectionBatch(t, answers)}
		var out []StageOutcome
		var err error
		go func() { out, err = rig.driver.Drive(t.Context(), r.auth, rig.key, rig.in) }()
		synctest.Wait()
		if got := b.groups(); !slices.Equal(got, []string{"peer-0", "sample-0", "sample-1"}) {
			t.Errorf("during judgment got %v", got)
		}
		if len(b.prompts) != 1 || strings.Count(b.prompts[0], `"Index":`) != 3 ||
			strings.Contains(b.prompts[0], `"Member":"mixed-0"`) ||
			!strings.Contains(b.prompts[0], "Matching producer") {
			t.Errorf("expected judgment for producer, optional mixed sibling and unknown inputs")
		}
		close(b.release)
		synctest.Wait()
		if err != nil || !out[1].waiting || len(out[1].Work) != 0 || len(b.prompts) != 1 ||
			!slices.Equal(b.groups(), []string{"mixed-0+mixed-1", "peer-0", "sample-0", "sample-1", "sample-2"}) {
			t.Fatalf("peer waiting %v, final groups %v, err %v", out[1].waiting, b.groups(), err)
		}
	})
}

func TestReaderReassessmentKeepsIndividualDoubts(t *testing.T) {
	t.Parallel()
	rig, b := changedGate(t)
	close(b.release)
	rig.in.Members = changedReaders(t, rig.replay, "scans", 0, 35)
	first := make([]indexedChoice, 0, len(rig.in.Members))
	second := make([]indexedChoice, 0, len(rig.in.Members))
	for i := range rig.in.Members {
		c := indexedChoice{
			Index:         i + 1,
			Action:        "inapplicable",
			Reason:        "inspect manifest",
			Uncertainties: []string{fmt.Sprintf("gap-%d?", i)},
		}
		first = append(first, c)
		if i != 11 {
			c.Uncertainties = []string{}
		}
		second = append(second, c)
	}
	b.batch = []string{selectionBatch(t, first), selectionBatch(t, second)}
	out, err := rig.driver.Drive(t.Context(), rig.replay.auth, rig.key, rig.in)
	if !errors.Is(err, proof.ErrOutstanding) || len(b.prompts) != 2 || len(rig.filing.done) != 34 ||
		len(
			rig.replay.filed,
		) != 34 || len(b.sets) != 0 || out[11].Choice != nil || !strings.Contains(out[11].Gap, "gap-11?") {
		t.Fatalf("prompts %d, decisions %d, exclusions %d, groups %v, gap %q, err %.150v",
			len(b.prompts), len(rig.replay.filed), len(rig.filing.done), b.groups(), out[11].Gap, err)
	}
	for i := range first {
		if !strings.Contains(b.prompts[1], first[i].Uncertainties[0]) {
			t.Errorf("lost doubt for %d", i)
		}
	}
}

func TestSelectionOffersOnlyEligibleObservations(t *testing.T) {
	t.Parallel()
	rig := newExclusionRig(t, []string{exclusionBatch}, []string{exclusionFocusedClean})
	rig.in.Members[0].Set.Inputs.Unknowns = []string{"unknown input"}
	rig.in.Members[1].Prior = append(
		rig.in.Members[1].Prior,
		proof.RecordedObservation{Observation: &proof.Record{Id: "invalid"}},
	)
	if _, err := rig.driver.Drive(t.Context(), rig.replay.auth, rig.key, rig.in); err != nil {
		t.Fatal(err)
	}
	prompt := rig.model.prompts[0]
	if strings.Count(prompt, `"Prior":["obs"]`) != 1 || strings.Contains(prompt, `"invalid"`) ||
		!strings.Contains(prompt, "no valid observation ID") {
		t.Errorf("batch must limit reuse to each row's eligible observations: %s", prompt)
	}
	rig = newExclusionRig(t, nil, []string{exclusionFocusedClean})
	rig.in.Members = rig.in.Members[:1]
	if _, err := rig.driver.Drive(t.Context(), rig.replay.auth, rig.key, rig.in); err != nil {
		t.Fatal(err)
	}
	prompt = rig.model.prompts[0]
	if strings.Contains(prompt, `"obs"`) || !strings.Contains(prompt, "no valid observation ID") {
		t.Errorf("single exclusion must rule out reuse: %s", prompt)
	}
}

// A restart may find a durable reuse choice whose application is still
// missing. A slow application must not hold a different recipe's first offer.
func TestMandatoryGroupStartsBeforeRestoredReview(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rig, b := changedGate(t)
		r := rig.replay
		r.auth.Access.Stage = rig.key
		model, ok := r.host.Services.Model.(ProofModel)
		if !ok {
			t.Fatal("missing verifier")
		}
		model.Steps = b.stageProbe
		r.host.Services.Model = model
		prior := stageFixture("prior", r)
		c := prior.Set.Inputs.Receiver
		c.Phase = "check-changed"
		c.Scope.Base, c.Scope.Candidate = exclusionCommit, exclusionCommit
		rig.in.Members = append([]StageMember{prior}, changedReaders(t, r, "proto", 2, 0)...)
		ctx := t.Context()
		var saved StageOutcome
		p, err := rig.driver.prepareSelection(ctx, r.auth, rig.key, rig.in, prior, &saved)
		if err != nil {
			t.Fatal(err)
		}
		answer, err := (proofAnswer{Action: "reuse", Reason: "matching inputs", Basis: "covered", Observation: "obs"}).decision(
			p.judgment,
		)
		if err != nil {
			t.Fatal(err)
		}
		saved.Choice = answer.GetDecision().GetSelection().Dispositions[0]
		if err := p.driver.fileSelection(ctx, prior, p.judgment.Request, saved); err != nil {
			t.Fatal(err)
		}
		r.entered, r.leave = make(chan struct{}), b.release
		var out []StageOutcome
		go func() { out, err = rig.driver.Drive(ctx, r.auth, rig.key, rig.in) }()
		synctest.Wait()
		if r.calls != 1 || !slices.Equal(b.groups(), []string{"proto-0+proto-1"}) || len(rig.filing.done) != 0 {
			t.Errorf(
				"during restored application: calls %d, groups %v, credits %d",
				r.calls,
				b.groups(),
				len(rig.filing.done),
			)
		}
		close(b.release)
		synctest.Wait()
		if err != nil || len(b.sets) != 1 || out[0].Choice.GetAction() != "reuse" || out[0].Review == nil ||
			len(rig.filing.done) != 1 {
			t.Fatalf(
				"restored choice: %+v groups %v, credits %d, err %v",
				out[0],
				b.groups(),
				len(rig.filing.done),
				err,
			)
		}
	})
}

func TestIndependentPriorAssessments(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		release := make(chan struct{})
		scheduler := &setRecorder{}
		o := offers{priors: make(map[string][]priorChoice), out: make([]StageOutcome, 2), errs: make([]error, 2)}
		o.d.Scheduler = scheduler
		ledgers := make([]*proofReplay, 0, 2)
		for i, id := range []string{"go", "android"} {
			rig, b := changedGate(t)
			r := rig.replay
			r.auth.Access.Stage = rig.key
			model, ok := r.host.Services.Model.(ProofModel)
			if !ok {
				t.Fatal("missing verifier")
			}
			model.Steps = b.stageProbe
			r.host.Services.Model = model
			r.entered, r.leave = make(chan struct{}), release
			if i == 0 {
				r.leave = make(chan struct{})
				r.check = func(proof.RunAuthority, string, string, *v1.ProofRecord_Consumer) error { return proof.ErrStale }
			}
			ledgers = append(ledgers, r)
			r.work.Observations[0].Id = id
			m := stageFixture(id, r)
			c := m.Set.Inputs.Receiver
			c.Phase = "check-changed"
			c.Scope.Base, c.Scope.Candidate = exclusionCommit, exclusionCommit
			o.key = rig.key
			o.in.Members = append(o.in.Members, m)
			p, err := rig.driver.prepareSelection(ctx, r.auth, rig.key, rig.in, m, &o.out[i])
			if err != nil {
				t.Fatal(err)
			}
			p.index = i
			answer, err := (proofAnswer{Action: "reuse", Reason: "matching inputs", Basis: "covered", Observation: id}).decision(
				p.judgment,
			)
			if err != nil {
				t.Fatal(err)
			}
			o.priors[id] = []priorChoice{{p, answer}}
		}
		go o.assessPriors(ctx)
		synctest.Wait()
		for _, r := range ledgers {
			if r.calls != 1 {
				t.Errorf("expected both observations under review, got %d calls on one", r.calls)
			}
		}
		close(ledgers[0].leave)
		synctest.Wait()
		if len(scheduler.sets) != 1 {
			t.Errorf("independent refusal held back by another observation, offers=%d", len(scheduler.sets))
		}
		close(release)
		synctest.Wait()
		for i, outcome := range o.out {
			if o.errs[i] != nil || (i == 1 && outcome.Review == nil) ||
				(i == 0 && outcome.Choice.GetAction() != "run") {
				t.Errorf("row %d review missing: %v", i, o.errs[i])
			}
		}
	})
}

func TestIneligibleCitationCannotDelayOffer(t *testing.T) {
	t.Parallel()
	rig, _ := changedGate(t)
	r := rig.replay
	r.auth.Access.Stage = rig.key
	m := stageFixture("mandatory", r)
	p, err := rig.driver.prepareSelection(t.Context(), r.auth, rig.key, rig.in, m, &StageOutcome{})
	if err != nil {
		t.Fatal(err)
	}
	answer, err := (proofAnswer{Action: "reuse", Reason: "history", Basis: "covered", Observation: "other"}).decision(
		p.judgment,
	)
	if err != nil {
		t.Fatal(err)
	}
	var events []string
	model := &citationModel{answer: answer}
	ProofStageDriver{}.decideBatch(
		t.Context(),
		model,
		[]pendingSelection{p},
		func() { events = append(events, "flush") },
		func(pendingSelection, *proof.Record, error) { events = append(events, "apply") },
	)
	if !slices.Equal(events, []string{"apply", "flush"}) {
		t.Fatal(events)
	}
}

type citationModel struct{ answer *proof.Record }

func (m *citationModel) DecideSelections(context.Context, []proof.Judgment) ([]*proof.Record, error) {
	return []*proof.Record{m.answer}, nil
}

func TestFocusedPendingClaimExclusions(t *testing.T) {
	t.Parallel()
	rig, b := changedGate(t)
	close(b.release)
	b.batch = []string{exclusionBatch}
	model, ok := rig.replay.host.Services.Model.(ProofModel)
	if !ok {
		t.Fatal("missing verifier")
	}
	rows := make([]proof.Judgment, 2)
	for i, m := range changedReaders(t, rig.replay, "scans", 2, 0) {
		p, err := rig.driver.prepareSelection(t.Context(), rig.replay.auth, rig.key, rig.in, m, &StageOutcome{})
		if err != nil {
			t.Fatal(err)
		}
		row := p.judgment
		row.Request.Reason = pendingClaimReason + " the first composed task. Focused reassessment."
		row.Exclusion = row.Request.Reason
		row.Request.GetRequest().GetSelection().Risks = []string{row.Request.Reason}
		rows[i] = row
	}
	if _, err := model.DecideSelections(t.Context(), rows); err != nil {
		t.Fatal(err)
	}
	if strings.Count(b.prompts[0], `"Exclusion":true`) != len(rows) ||
		strings.Count(b.prompts[0], pendingClaimReason) != len(rows) {
		t.Fatal("each focused row needs an exclusion and one explanation")
	}
}
