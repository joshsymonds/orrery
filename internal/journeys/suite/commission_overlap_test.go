package suite

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/owner"
	"github.com/joshsymonds/orrery/internal/journeys/project"
	"github.com/joshsymonds/orrery/internal/journeys/released"
	"github.com/joshsymonds/orrery/internal/journeys/witness"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
)

func TestCommissionOverlap(t *testing.T) {
	t.Parallel()
	cases, err := selectCases("case-commission-overlap", true)
	if err != nil || len(cases) != 1 {
		t.Fatalf("commission-overlap: %v", err)
	}
	for _, name := range []string{"concurrent-writers", "merged-interface", "combined", "publication", "go-test-invocations"} {
		if !slices.Contains(cases[0].Required, name) {
			t.Errorf("missing %s", name)
		}
	}
}

// Both witnesses are stronger than the tests on main. Neither Change needs
// the other to be correct. Together they must produce "hello, goodbye".
const interfaceTest = `package main

import "testing"

func TestFarewell(t *testing.T) {
	want := greeting() + ", goodbye"
	if got := farewell(); got != want {
		t.Errorf("farewell() = %q, want %q", got, want)
	}
}
`

func overlapDelivery() *delivery {
	d := newDelivery()
	d.prompt += " Independently make farewell() append goodbye to whatever greeting() returns."
	d.propose = director.ProposeOverlap
	d.files["greeting.witness"] = d.files[workflow.TestFile]
	d.files["greeting-overlay.json"] = `{"Replace":{"greeting_test.go":"greeting.witness"}}`
	d.files[workflow.TestFile] = `package main

import "testing"

func TestGreeting(t *testing.T) {
	if greeting() == "" { t.Error("empty greeting") }
}
`
	d.files[workflow.FarewellFile] = workflow.FarewellSeed
	d.files["farewell.witness"] = interfaceTest
	d.files["farewell-overlay.json"] = workflow.FarewellOverlay
	return d
}

// farewellSource is the farewell.go the overlapping writer commits.
func (d *delivery) farewellSource() string {
	if d.farewell != "" {
		return d.farewell
	}
	return workflow.FarewellFixed
}

func (d *delivery) signalFirstPublication() {
	d.files["scripts/publish"] += `
if [[ $1 == check && ! -e $HOME/first-release ]]; then
    echo "$candidate" >"$HOME/first-release"
    echo "$candidate" >"$HOME/first-published"
fi
`
}

func overlapCase() journeys.Scenario {
	d := overlapDelivery()
	d.signalFirstPublication()
	d.participant = d.overlapTurn
	d.finish = d.observePair
	sc := d.scenario()
	sc.Name, sc.Smoke, sc.Groups = "commission-overlap", false, []string{"commissioning"}
	setup := sc.Setup
	sc.Setup = func(ctx context.Context, rec journeys.Recorder) error {
		if err := os.Mkdir(mergeGateDir, 0700); err != nil {
			return err
		}
		if err := setup(ctx, rec); err != nil {
			return err
		}
		return unix.Mkfifo(findingHome+"/first-published", 0600)
	}
	sc.Required = append(
		sc.Required,
		"concurrent-writers",
		"merged-interface",
		"combined",
		"delivery-work",
		"verification-work",
	)
	check := sc.Verdict
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		checks := slices.DeleteFunc(
			check(events),
			func(c journeys.Check) bool { return c.Name == "proposal" || c.Name == "publication" },
		)
		for _, c := range jointChecks(events) {
			if c.Name == "combined" || c.Name == "proposal" {
				checks = append(checks, c)
			}
		}
		first, second := movedHead(events, "first-published"), movedHead(events, "merge-commit")
		return append(
			checks,
			journeys.Check{
				Name: "publication",
				Pass: first != "" && second != "" && movedHead(events, "pair-verified") == second &&
					pairPublicationsHold(events, jointDelivered(events), overlapCounts()),
			},
			journeys.Check{Name: "delivery-work", Pass: jointAssessmentWork(events, overlapBudget())},
			journeys.Check{Name: "verification-work", Pass: overlapProof(events)},
			journeys.Check{Name: "concurrent-writers", Pass: overlappingWriters(events)},
			journeys.Check{
				Name: "merged-interface",
				Pass: second != "" && movedHead(events, "merge-checked") == second &&
					independentApprovals(events, second),
			},
		)
	}
	return countGoWork(
		sc,
		map[string]int{
			"direct":                1,
			"greeting-capture":      2,
			"recipe":                6,
			"gate":                  3,
			"checkout":              2,
			"farewell-capture":      2,
			"farewell-reproduction": 1,
			"farewell-recipe":       2,
		},
	)
}

func (d *delivery) overlapTurn(ctx context.Context, t *turn) (string, error) {
	second := farewellOwns(t.role, t.Prompt)
	var raw []byte
	var err error
	switch t.role {
	case "director":
		if strings.Contains(t.Prompt, d.prompt) {
			return d.direct(ctx, t)
		}
		if !strings.Contains(t.Prompt, combinedPrompt) || d.judged.Swap(true) {
			return "", errors.New("unexpected joint wake")
		}
		secondHead := movedHead(t.rec.Snapshot(), "merge-checked")
		if err := released.Published(ctx, findingHome, secondHead); err != nil {
			return "", err
		}
		jointReleaseSeen(t.rec, director.JointChangeID)
		return judgePair(ctx, t)
	case "judge":
		return overlapShipping(t)
	case "planner":
		if second {
			raw, err = workflow.ConcurrentFarewellPlanner()
		} else {
			raw, err = workflow.OverlapPlanner()
		}
	case "implementer":
		raw, err = d.overlapWrite(ctx, t, second, "first-published")
	case "verifier":
		p, parseErr := parseOrdinaryReview(t.Prompt)
		if parseErr != nil {
			return "", parseErr
		}
		b := p.brief
		events := t.rec.Snapshot()
		if b.AgreementBase != *d.initial.Load() {
			return "", errors.New("lost initial agreement")
		}
		if second {
			first := movedHead(events, "first-published")
			if err := released.Published(ctx, findingHome, first); err != nil {
				return "", err
			}
			original := movedHead(events, "farewell-gated")
			if b.Origin != first || b.Candidate != movedHead(events, "merge-commit") ||
				!strings.Contains(b.BeforeAfter, "Original integration at "+original) ||
				!strings.Contains(b.BeforeAfter, "Admitted Done gate check passed on "+b.Candidate) ||
				!observedGateResults(mergeGateDir, first+" 0", original+" 0", b.Candidate+" 0") {
				return "", errors.New("review missing the moving target or merged gate")
			}
			moveFact(t, "merge-checked", b.Candidate)
		} else {
			if err := d.noPublication(ctx); err != nil {
				return "", err
			}
		}
		raw, err = reviewWithChanges(ctx, t, p, d.overlapChanges)
	case "integrator":
		events := t.rec.Snapshot()
		first := movedHead(events, "first-published")
		wt := moveWorktree.FindStringSubmatch(t.Prompt)
		if wt == nil {
			return "", errors.New("missing merge worktree")
		}
		original, err := fanoutGit(t, "-C", wt[1], "rev-parse", "HEAD")
		if err != nil {
			return "", err
		}
		if _, err = fanoutGit(
			t,
			"-C",
			wt[1],
			"diff",
			"--exit-code",
			movedHead(events, "farewell-written"),
			original,
			"--",
		); err != nil {
			return "", err
		}
		moveFact(t, "farewell-gated", original)
		return (neighborChange{file: "greeting.go\ngreeting_test.go"}).mergeInto(
			t,
			original,
			first,
			first+" 0",
			original+" 0",
		)
	default:
		return "", errors.New("unexpected participant")
	}
	if err != nil {
		return "", err
	}
	t.Structured = raw
	if t.role == "planner" {
		return string(raw), nil
	}
	return string(raw), observeParticipant(t, string(raw))
}

func (d *delivery) overlapWrite(ctx context.Context, t *turn, second bool, waitFor string) ([]byte, error) {
	source, test, want, proof, name, peer := workflow.GreetingFile, workflow.TestFile, project.Fixed, "greeting.witness", "greeting", "farewell"
	if second {
		source, test, want, proof, name, peer = workflow.FarewellFile, workflow.FarewellTestFile, d.farewellSource(), "farewell.witness", "farewell", "greeting"
	}
	base, err := fanoutGit(t, "rev-parse", "HEAD")
	if err != nil || base != *d.initial.Load() || !overlapBaseline(t.Prompt, base, name) {
		return nil, errors.New("missing own failed witness at common base")
	}
	before, err := t.run("git", "show", base+":"+source)
	if err != nil || string(before) != d.files[source] {
		return nil, errors.New("unexpected starting source")
	}
	moveFact(t, name+"-writing", base)
	if e, err := t.rec.Await(
		ctx,
		func(e journeys.Event) bool { return e.Name == peer+"-writing" || jointTurnFailed(e) },
	); err != nil ||
		jointTurnFailed(e) {
		return nil, errors.New("missing concurrent writer")
	}
	for _, edit := range []struct{ path, data string }{{source, want}, {test, d.files[proof]}} {
		if _, err := t.call([]byte(edit.data), "tee", edit.path); err != nil {
			return nil, err
		}
	}
	if _, err := fanoutGit(t, "add", "--", source, test); err != nil {
		return nil, err
	}
	if _, err := fanoutGit(t, "commit", "-qm", "Correct "+name); err != nil {
		return nil, err
	}
	head, err := fanoutGit(t, "rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	moveFact(t, name+"-written", head)
	if second {
		// Hold farewell until the Shipper waits for it (grouped case) or
		// greeting advances the shared destination (moving target case).
		if e, err := t.rec.Await(
			ctx,
			func(e journeys.Event) bool { return e.Name == waitFor || jointTurnFailed(e) },
		); err != nil ||
			jointTurnFailed(e) {
			return nil, errors.New("missing " + waitFor)
		}
	}
	return []byte(`{"status":"done"}`), nil
}

func overlapBaseline(prompt, base, name string) bool {
	test := workflow.TestName
	if name == "farewell" {
		test = workflow.FarewellTest
	}
	capture := "Capture: /usr/bin/env go test -overlay=" + name + "-overlay.json -count=1 -v -run '^" + test + "$' ."
	brief, err := readCaptureBrief(prompt, capture, test)
	return err == nil && brief.base == base
}

func overlappingWriters(events []journeys.Event) bool {
	a, b := movedHead(events, "greeting-writing"), movedHead(events, "farewell-writing")
	if a == "" || a != b {
		return false
	}
	lastStart, firstFinish := -1, len(events)
	var attempt string
	for _, name := range []string{"greeting", "farewell"} {
		i, j := jointOne(events, jointNamed(name+"-writing")), jointOne(events, jointNamed(name+"-written"))
		if i < 0 || j <= i || events[i].Role != "implementer" || events[j].Role != "implementer" ||
			events[i].Attempt == "" ||
			events[i].Attempt == attempt ||
			events[i].Attempt != events[j].Attempt ||
			movedHead(events, name+"-written") == "" {
			return false
		}
		attempt = events[i].Attempt
		lastStart, firstFinish = max(lastStart, i), min(firstFinish, j)
	}
	return lastStart < firstFinish
}

func (d *delivery) overlapChanges(call witness.Call, b ordinaryBrief) ([]ordinaryChallenge, error) {
	return d.contributionChanges(call, b, b.Candidate)
}

func (d *delivery) contributionChanges(call witness.Call, b ordinaryBrief, tip string) ([]ordinaryChallenge, error) {
	return d.checkContribution(call, b, tip, project.Fixed)
}

func (d *delivery) checkContribution(
	call witness.Call,
	b ordinaryBrief,
	tip, greeting string,
) ([]ordinaryChallenge, error) {
	source, test, want, proof := workflow.GreetingFile, workflow.TestFile, greeting, "greeting.witness"
	receipts := ordinaryReceipts(b.BeforeAfter)
	if b.Change == director.JointChangeID {
		source, test, want, proof = workflow.FarewellFile, workflow.FarewellTestFile, d.farewellSource(), "farewell.witness"
		receipts = namedReceipts(b.BeforeAfter, workflow.FarewellTest) &&
			strings.Contains(b.BeforeAfter, "Reproduction R2 ")
	}
	paths, err := call(nil, "git", "diff", "--name-only", b.Origin, tip, "--")
	if err != nil || string(paths) != source+"\n"+test+"\n" || !receipts {
		return nil, errors.New("scope or receipts differ")
	}
	if _, err := call(nil, "git", "merge-base", "--is-ancestor", b.Origin, b.Candidate); err != nil {
		return nil, err
	}
	for _, file := range []struct{ path, content string }{{source, want}, {test, d.files[proof]}} {
		got, err := call(nil, "git", "show", b.Candidate+":"+file.path)
		if err != nil || string(got) != file.content {
			return nil, errors.New("unexpected implementation")
		}
	}
	if b.Origin != b.AgreementBase {
		got, err := call(nil, "git", "show", b.Candidate+":greeting.go")
		if err != nil || string(got) != greeting {
			return nil, errors.New("missing greeting on merge")
		}
	}
	return []ordinaryChallenge{
		{
			Source:    "agreement",
			Duty:      "conformance",
			Challenge: "Does the change preserve the interface?",
			Finding:   "The signature is unchanged and the committed witness matches the pinned test.",
		},
		{Source: "risk", Duty: "security", Challenge: "What changed?", Finding: string(paths)},
		{
			Source:    "risk",
			Duty:      "performance",
			Challenge: "Is extra work bounded?",
			Finding:   "Only constant strings and a single concatenation.",
		},
		{
			Source:    "destination",
			Duty:      "release",
			Challenge: "Can main advance?",
			Finding:   "Git ancestry and diff checked against " + b.Origin,
		},
		{
			Source:    "before-after",
			Duty:      "assurance",
			Challenge: "Was this witnessed before and after?",
			Finding:   b.BeforeAfter,
		},
	}, nil
}

func firstPublication(ctx context.Context, rec journeys.Recorder) (string, released.Counts, error) {
	f, err := os.OpenFile(findingHome+"/first-published", os.O_RDWR|unix.O_NONBLOCK, 0)
	if err != nil {
		return "", released.Counts{}, err
	}
	defer f.Close()
	go func() {
		buf := make([]byte, 41)
		n, err := f.Read(buf)
		if err == nil {
			rec.Emit(wakeFact("first-push", strings.TrimSpace(string(buf[:n]))))
		}
	}()
	e, err := rec.Await(ctx, func(e journeys.Event) bool { return e.Name == "first-push" || jointTurnFailed(e) })
	first, reviewErr := approvedCandidate(rec.Snapshot())
	if err != nil || reviewErr != nil || string(e.Data) != first {
		return "", released.Counts{}, errors.New("first publication missing")
	}
	earlier, err := released.Verify(ctx, findingHome, first)
	if err != nil {
		return "", released.Counts{}, err
	}
	return first, earlier, nil
}

func (d *delivery) observePair(ctx context.Context, rec journeys.Recorder) error {
	first, earlier, err := firstPublication(ctx, rec)
	if err != nil {
		return err
	}
	jointReleaseSeen(rec, director.ChangeID)
	rec.Emit(wakeFact("first-published", first))
	if err := d.awaitPair(ctx, rec); err != nil {
		return err
	}
	r, err := owner.Read(ctx, d.rt.client, director.DesignID)
	if err != nil {
		return err
	}
	second := jointReleasedAt(r, director.JointChangeID)
	if first != jointReleasedAt(r, director.ChangeID) || second != movedHead(rec.Snapshot(), "merge-commit") {
		return errors.New("missing merged revision")
	}
	later, err := released.VerifyJoint(ctx, findingHome, first, earlier, second)
	if err != nil {
		return err
	}
	if err := gateFacts(ctx, d.rt, rec); err != nil {
		return err
	}
	for _, r := range []jointRelease{{director.ChangeID, first, earlier}, {director.JointChangeID, second, later}} {
		if err := jointObserved(rec, r.Change, r.Revision, r.Counts); err != nil {
			return err
		}
	}
	rec.Emit(wakeFact("pair-verified", second))
	data, err := proto.Marshal(r)
	if err != nil {
		return err
	}
	rec.Emit(journeys.Event{Source: "observer", Kind: journeys.Proof, Name: jointDelivery, Outcome: "ok", Data: data})
	return nil
}

func TestCommissionWritersMustOverlap(t *testing.T) {
	t.Parallel()
	writer := func(name, phase, rev string) journeys.Event {
		e := wakeFact(name+"-"+phase, rev)
		e.Role, e.Attempt = "implementer", name
		return e
	}
	a, b := writer("greeting", "writing", wakeCandidate), writer("farewell", "writing", wakeCandidate)
	c, d := writer("greeting", "written", wakeMerge), writer("farewell", "written", wakeNeighbor)
	if !overlappingWriters([]journeys.Event{a, b, d, c}) {
		t.Fatal("concurrent writers not recognized")
	}
	other := b
	other.Data = []byte(wakeNeighbor)
	for _, bad := range [][]journeys.Event{{a, c, b, d}, {b, d, a, c}, {a, b, c}, {a, other, c, d}, {a, b, c, d, d}} {
		if overlappingWriters(bad) {
			t.Error("accepted serial, unrelated or incomplete writers")
		}
	}
}

func TestCommissionSelection(t *testing.T) {
	t.Parallel()
	cases, err := selectCases("commissioning", true)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(cases))
	for _, sc := range cases {
		names = append(names, sc.Name)
	}
	if !slices.Equal(names, []string{commissionCLI, "commission-query", "commission-overlap", "commission-grouped"}) {
		t.Fatalf("selected %v", names)
	}
}

// Count both assignments, their gates, and the merge separately. Each
// reviewer reads seventeen proof records. The Director proposes the pair,
// answers four questions, reads five desk pages and judges both releases.
func overlapBudget() map[string]int {
	return map[string]int{
		"start/judge": 1, "prompt/judge": 1,
		"start/director": 1, "prompt/director": 2, "event/director/judgment": 1,
		"start/planner": 2, "prompt/planner": 2, "start/implementer": 2, "prompt/implementer": 2,
		"start/verifier": 2, "prompt/verifier": 2, "start/integrator": 1, "prompt/integrator": 1,
		"director/orrery": 4 + 34 + 5 + 4, "director/tee": 1,
		"implementer/git": 10, "implementer/tee": 4, "integrator/git": 6,
		"verifier/git": 9, "verifier/orrery": 2 * 17,
	}
}

func overlapProof(events []journeys.Event) bool {
	var launches []gateLaunch
	if !gateRead(events, gateFactsEvent, &launches) {
		return false
	}
	var gates, runs, discoveries int
	for _, want := range overlapCounts() {
		gates += want.Gates
		runs += want.Run
		discoveries += want.Discover
	}
	return len(launches) == gates+runs+discoveries &&
		len(gateEvery(launches, gateCheckScript, "")) == gates &&
		len(gateEvery(launches, gateProofScript, gateRun)) == runs &&
		len(gateEvery(launches, gateProofScript, gateDiscover)) == discoveries
}

// The first snapshot includes both task starts, one release and its gate.
// The delta adds the second integration gate, the merge gate, its review
// and four fulfillment measurements across the two Changes.
func overlapCounts() map[string]released.Counts {
	return map[string]released.Counts{
		director.ChangeID:      {Published: 1, Checked: 2, Discover: 12, Run: 2, Gates: 1},
		director.JointChangeID: {Published: 1, Checked: 2, Discover: 32, Run: 6, Gates: 2},
	}
}

func TestCommissionOverlapRejectsExtraWork(t *testing.T) {
	t.Parallel()
	record := jointRecord()
	want := overlapCounts()
	changes := jointChanges()
	events := make([]journeys.Event, 0, len(changes))
	for _, id := range changes {
		events = append(
			events,
			journeys.Event{
				Kind:    journeys.Proof,
				Source:  "observer",
				Name:    jointPublication,
				Outcome: "ok",
				Data:    jointPublished(t, id, jointReleasedAt(record, id), want[id]),
			},
		)
	}
	if !pairPublicationsHold(events, record, want) {
		t.Fatal("lost measured publication work")
	}
	for i, id := range changes {
		counts := want[id]
		for _, n := range []*int{&counts.Gates, &counts.Discover, &counts.Run, &counts.Checked, &counts.Published} {
			*n++
			changed := slices.Clone(events)
			changed[i].Data = jointPublished(t, id, jointReleasedAt(record, id), counts)
			if pairPublicationsHold(changed, record, want) {
				t.Errorf("accepted extra work for %s", id)
			}
			*n--
		}
	}
}

// The greeting can ship while the farewell writer still holds its own
// checkout. Only answer the Shipper's actual queue observation.
func overlapShipping(t *turn) (string, error) {
	if !strings.Contains(t.Prompt, "Choose what to ship") {
		return "", errors.New("unexpected judge request")
	}
	first, second := false, false
	for line := range strings.SplitSeq(t.Prompt, "\n") {
		if strings.HasPrefix(line, director.ChangeID+" ") && strings.Contains(line, "ready=true") {
			first = true
		}
		if strings.HasPrefix(line, director.JointChangeID+" ") && strings.Contains(line, "ready=false") {
			second = true
		}
	}
	if !first || !second {
		return "", errors.New("missing reviewed greeting or approaching farewell")
	}
	raw, err := json.Marshal(
		map[string]any{
			"status":  "done",
			"members": []string{director.ChangeID},
			"reason":  "Publish the ready greeting while farewell is still in development.",
		},
	)
	t.Structured = raw
	return string(raw), err
}

func (d *delivery) awaitPair(ctx context.Context, rec journeys.Recorder) error {
	if err := jointAwaitTurn(ctx, rec, jointCombined); err != nil {
		return err
	}
	if err := d.rt.settleDirector(ctx, rec); err != nil {
		return err
	}
	prompts, replies, ok := conversationTexts(rec.Snapshot())
	if !ok || len(prompts) != 2 || prompts[0] != d.prompt || !strings.Contains(prompts[1], combinedPrompt) ||
		!slices.Equal(replies, []string{proposalReply, jointAnswer}) {
		return errors.New("owner missed combined answer")
	}
	rec.Emit(journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: jointFulfilledNotice})
	return nil
}

func judgePair(ctx context.Context, t *turn) (string, error) {
	if err := jointAssess(ctx, t); err != nil {
		return "", err
	}
	if err := director.JudgeJoint(ctx, t.call); err != nil {
		return "", err
	}
	jointJudgedAs(t.rec, jointCombined, "ok")
	return jointAnswer, nil
}
