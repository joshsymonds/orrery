package suite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/project"
	"github.com/joshsymonds/orrery/internal/journeys/released"
	"github.com/joshsymonds/orrery/internal/journeys/witness"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
)

// The integrated review of a green candidate finds that the CLI does not match the accepted Blueprint and asks for a
// correction. The Change returns to its Engineer with the rejected commit, the finding and the original baseline. A
// second reviewer settles the finding on the corrected candidate. No one else decides anything between the reviews.
const (
	returnCase = "blueprint-return"
	returnFile = "main.go"
	// returnField asks for the correction in the reviewer's structured answer.
	returnField = "returnToEngineer"

	returnSeeded    = "return-seeded"
	returnRejected  = "return-rejected"
	returnCorrected = "return-corrected"
	returnAssembled = "return-assembled"

	returnOrderCheck   = "return-order"
	returnHandoffCheck = "return-handoff"
)

// returnMain prepares for the color the Blueprint leaves open. The unset color prints as a leading space. TestGreeting
// never runs main, and Go trims an Example's output before comparing it, so every test passes.
const returnMain = `// Command greeting prints its greeting.
package main

import "fmt"

// color will precede the greeting once one is chosen.
var color string

func main() {
	fmt.Println(color, greeting())
}
`

// returnCommit is one Engineer commit and its only parent, read from the worktree after the commit. Integration merges
// that commit into the candidate, so an assembled candidate names the Engineer commit it holds as its parent.
type returnCommit struct{ Commit, Parent string }

// returnFinding is the first review: its step, the candidate it refused and what it found there.
type returnFinding struct{ step, candidate, text string }

type returnPlay struct {
	*delivery
	baseline          atomic.Pointer[ordinaryWriterBrief]
	seeded, corrected atomic.Pointer[returnCommit]
	rejected          atomic.Pointer[returnFinding]
}

// blueprintReturn leaves the go test counts to its registration, as countGoWork(blueprintReturn(), blueprintReturnTests()).
func blueprintReturn() journeys.Scenario {
	r := &returnPlay{delivery: newDelivery()}
	terminalProject(r.delivery, "hello")
	// The Go counter records the exit of each package gate here with the commit it ran on.
	r.configure = func() error { return os.Mkdir(mergeGateDir, 0o700) }
	r.participant = r.play
	sc := assignedProposal(r.delivery, returnCommands)
	sc.Name, sc.Smoke, sc.Sad = returnCase, false, true
	sc.Required = append(sc.Required, returnOrderCheck, returnHandoffCheck)
	// These judge a delivery with a single candidate. Each is replaced below by the same check over two.
	single := append(gateRequired(), "ordinary-decisions", "verification-work")
	check := sc.Verdict
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		kept := slices.DeleteFunc(check(events), func(c journeys.Check) bool { return slices.Contains(single, c.Name) })
		return append(slices.Concat(kept, returnGates(events)),
			journeys.Check{Name: "ordinary-decisions", Pass: returnDecisions(events)},
			journeys.Check{Name: "verification-work", Pass: publicationWork(events, returnProofs())},
			journeys.Check{Name: returnOrderCheck, Pass: returnOrdered(events)},
			journeys.Check{Name: returnHandoffCheck, Pass: returnHandedOff(events)},
		)
	}
	return sc
}

// blueprintReturnTests counts one baseline, a capture and a reproduction for each candidate, both recipes for each
// release review and for fulfillment, one package gate for each candidate and the fresh checkout.
func blueprintReturnTests() map[string]int {
	return map[string]int{"direct": returnCaptures, "recipe": 6, "gate": returnCandidates, "checkout": 1}
}

const (
	returnCandidates = 2
	returnCaptures   = 1 + 2*returnCandidates
)

func returnProofs() released.Counts {
	return released.Counts{Published: 1, Checked: 2, Discover: 14, Run: 6, Gates: returnCandidates}
}

func (r *returnPlay) play(ctx context.Context, t *turn) (string, error) {
	// The report shows event names and withholds errors. Name the two ways this case is known to stop.
	if strings.Contains(t.Prompt, "Your return failed these checks.") {
		moveFact(t, "return-answer-refused", "")
		return "", fmt.Errorf("the controller refused the %s's answer: %s", t.role, t.Prompt)
	}
	switch t.role {
	case "director":
		if !strings.Contains(t.Prompt, r.prompt) && !strings.Contains(t.Prompt, combinedPrompt) {
			moveFact(t, "return-escalated", "")
			return "", errors.New("the Director was woken for a finding that belongs to the Engineer")
		}
		return r.terminalTurn(ctx, t)
	case "implementer", "verifier":
	default:
		return "", fmt.Errorf("%s was started for a finding that belongs to the Engineer", t.role)
	}
	if err := r.noPublication(ctx); err != nil {
		return "", err
	}
	expected, err := r.terminalReference(t)
	if err != nil {
		return "", err
	}
	var raw []byte
	if t.role == "implementer" {
		raw, err = r.write(ctx, t)
	} else {
		raw, err = r.review(ctx, t, expected)
	}
	if err != nil {
		return "", err
	}
	t.Structured = raw
	return string(raw), observeParticipant(t, string(raw))
}

func (r *returnPlay) write(ctx context.Context, t *turn) ([]byte, error) {
	brief, err := readOrdinaryBrief(t.Prompt)
	if err != nil {
		return nil, fmt.Errorf("return: Engineer brief: %w", err)
	}
	finding := r.rejected.Load()
	switch {
	case r.seeded.Load() == nil:
		if _, err = ordinaryWrite(ctx, t, returnSeed(t.call)); err != nil {
			return nil, err
		}
		commit, readErr := returnHead(t.call, brief.base)
		if readErr != nil {
			return nil, readErr
		}
		r.baseline.Store(&brief)
		r.seeded.Store(&commit)
		return returnWritten(t, returnSeeded, commit, "The color the Blueprint leaves open will precede the greeting.")
	case finding == nil:
		return nil, errors.New("return: a second Engineer started before any review")
	case r.corrected.Load() != nil:
		return nil, errors.New("return: an Engineer started after the correction")
	}
	commit, err := returnCorrect(t.call, t.Prompt, *r.baseline.Load(), *finding)
	if err != nil {
		return nil, err
	}
	r.corrected.Store(&commit)
	return returnWritten(t, returnCorrected, commit, "Print the greeting alone, as the Blueprint shows.")
}

// returnSeed adds the change to main.go to the ordinary test-first commit.
func returnSeed(call workflow.Call) workflow.Call {
	return func(input []byte, argv ...string) ([]byte, error) {
		if slices.Equal(argv, []string{"git", "add", "--", workflow.GreetingFile, workflow.TestFile}) {
			if _, err := call([]byte(returnMain), "tee", "--", returnFile); err != nil {
				return nil, err
			}
			argv = append(slices.Clone(argv), returnFile)
		}
		return call(input, argv...)
	}
}

// returnCorrect is the fresh Engineer. It works only from its brief and worktree: the original failing baseline, the
// finding and the rejected commit. The correction is one commit on top of it.
func returnCorrect(
	call workflow.Call, prompt string, baseline ordinaryWriterBrief, finding returnFinding,
) (returnCommit, error) {
	brief, err := readOrdinaryBrief(prompt)
	switch {
	case err != nil:
		return returnCommit{}, fmt.Errorf("return: Engineer brief: %w", err)
	case brief != baseline:
		return returnCommit{}, errors.New("return: the Engineer lost the original failing baseline")
	case !returnCarries(prompt, finding.text):
		return returnCommit{}, errors.New("return: the Engineer was not given the finding it must correct")
	}
	git := func(args ...string) (string, error) {
		out, gitErr := call(nil, append([]string{"git"}, args...)...)
		return string(out), gitErr
	}
	head, err := git("rev-parse", "HEAD")
	if err != nil || strings.TrimSpace(head) != finding.candidate {
		return returnCommit{}, fmt.Errorf("return: the worktree is at %q, not at the rejected candidate %s", head,
			finding.candidate)
	}
	if dirty, statusErr := git("status", "--porcelain"); statusErr != nil || dirty != "" {
		return returnCommit{}, errors.New("return: the rejected candidate is not a clean worktree")
	}
	original, err := git("show", brief.base+":"+returnFile)
	if err != nil {
		return returnCommit{}, err
	}
	if _, err = call([]byte(original), "tee", "--", returnFile); err != nil {
		return returnCommit{}, err
	}
	if _, err = git("add", "--", returnFile); err != nil {
		return returnCommit{}, err
	}
	if _, err = git("commit", "--quiet", "--message", "Print the greeting without a leading space"); err != nil {
		return returnCommit{}, err
	}
	return returnHead(call, finding.candidate)
}

// returnHead reads HEAD and requires parent to be its only parent.
func returnHead(call workflow.Call, parent string) (returnCommit, error) {
	out, err := call(nil, "git", "rev-list", "--parents", "--max-count=1", "HEAD")
	if err != nil {
		return returnCommit{}, err
	}
	revs := strings.Fields(string(out))
	if len(revs) != 2 || !findingCommitID.MatchString(revs[0]) || revs[1] != parent {
		return returnCommit{}, fmt.Errorf("return: HEAD and its parents are %v, want one commit on %s", revs, parent)
	}
	return returnCommit{Commit: revs[0], Parent: revs[1]}, nil
}

func returnWritten(t *turn, name string, commit returnCommit, why string) ([]byte, error) {
	data, err := json.Marshal(commit)
	if err != nil {
		return nil, err
	}
	moveFact(t, name, string(data))
	if name == returnCorrected {
		// Restoring main.go removes it from the cumulative diff against the agreement base.
		return []byte(`{"status":"done"}`), nil
	}
	return json.Marshal(map[string]any{
		"status": "done", "declared_files": []map[string]string{{"path": returnFile, "reason": why}},
	})
}

// returnCarries finds text as it was written, or as it reads inside a quoted or JSON string.
func returnCarries(prompt, text string) bool {
	quoted := strconv.Quote(text)
	return text != "" && (strings.Contains(prompt, text) || strings.Contains(prompt, quoted[1:len(quoted)-1]))
}

func (r *returnPlay) review(ctx context.Context, t *turn, expected string) ([]byte, error) {
	p, err := parseOrdinaryReview(t.Prompt)
	if err != nil {
		return nil, err
	}
	prior, err := correctionPriors(t.Prompt)
	if err != nil {
		return nil, err
	}
	seeded, corrected, rejected := r.seeded.Load(), r.corrected.Load(), r.rejected.Load()
	switch {
	case seeded == nil:
		return nil, errors.New("return: a review started before any Engineer")
	case rejected == nil:
		if len(prior) != 0 {
			return nil, errors.New("return: the first review already has an earlier finding")
		}
		if heldErr := r.assembled(t, p.brief, *seeded, p.brief.Candidate); heldErr != nil {
			return nil, heldErr
		}
		return r.reject(ctx, t, p, expected)
	case corrected == nil:
		return nil, errors.New("return: the rejected candidate was reviewed again without a correction")
	}
	if heldErr := r.assembled(t, p.brief, *corrected, rejected.candidate, p.brief.Candidate); heldErr != nil {
		return nil, heldErr
	}
	return r.settle(ctx, t, p.brief.Candidate, prior)
}

// assembled requires the candidate to hold the Engineer's commit, and the brief to put that commit against the original
// failing baseline. The package gate must have passed once on each of gated, and run on nothing else.
func (r *returnPlay) assembled(t *turn, b ordinaryBrief, commit returnCommit, gated ...string) error {
	baseline := *r.baseline.Load()
	if b.AgreementBase != baseline.base || b.Origin != baseline.base {
		return fmt.Errorf("return: the review is on %s, not on the original base %s", b.AgreementBase, baseline.base)
	}
	if _, err := t.run("git", "merge-base", "--is-ancestor", commit.Commit, b.Candidate); err != nil {
		return fmt.Errorf("return: candidate %s does not hold the Engineer's commit %s", b.Candidate, commit.Commit)
	}
	if !findingReceipts(b.BeforeAfter, baseline, commit.Commit) {
		return errors.New("return: the review lacks the original failing baseline or the capture of the commit")
	}
	passed := make([]string, 0, len(gated))
	for _, candidate := range gated {
		passed = append(passed, candidate+" 0")
	}
	if !observedGateResults(mergeGateDir, passed...) {
		return errors.New("return: want exactly one passed package gate on each candidate")
	}
	data, err := json.Marshal(returnCommit{Commit: b.Candidate, Parent: commit.Commit})
	if err != nil {
		return err
	}
	moveFact(t, returnAssembled, string(data))
	return nil
}

// returnedReviews names the refusal apart from the review that authorizes the publication.
type returnedReviews struct{ journeys.Recorder }

func (r returnedReviews) Emit(e journeys.Event) journeys.Event {
	if e.Name == ordinaryReviewEvent {
		e.Name = returnRejected
	}
	return r.Recorder.Emit(e)
}

// reject compares the retained CLI capture with the Blueprint. The mismatch is its only blocking finding.
func (r *returnPlay) reject(ctx context.Context, t *turn, p ordinaryPrompt, expected string) ([]byte, error) {
	observed := watchCapture(t)
	var finding string
	rec := t.rec
	t.rec = returnedReviews{rec}
	raw, err := reviewWithChanges(ctx, t, p, func(call witness.Call, b ordinaryBrief) ([]ordinaryChallenge, error) {
		checks, changesErr := r.seededChanges(call, b)
		if changesErr != nil {
			return nil, changesErr
		}
		if *observed == expected || strings.TrimSpace(*observed) != strings.TrimSpace(expected) {
			return nil, fmt.Errorf("return: the capture %q is not the mismatch the example misses", *observed)
		}
		finding = fmt.Sprintf("Terminal r1 shows %q. The candidate printed %q.", expected, *observed)
		return append(checks, ordinaryChallenge{
			Source: "agreement", Duty: "conformance", Finding: finding, Blocking: true,
			Challenge: "Does the program match the example, including spacing and punctuation?",
		}), nil
	})
	t.rec = rec
	if err != nil {
		return nil, err
	}
	r.rejected.Store(&returnFinding{step: t.Caller, candidate: p.brief.Candidate, text: finding})
	return returnAnswer(raw, map[string]any{returnField: true})
}

// seededChanges is ordinaryChanges for a diff that also changes main.go. That reviewer blocks any third path unread.
// Read the file and the tests here, so that only this objection is answered and every other one stands.
func (r *returnPlay) seededChanges(call witness.Call, b ordinaryBrief) ([]ordinaryChallenge, error) {
	checks, err := ordinaryChanges(call, b)
	if err != nil {
		return nil, err
	}
	for path, want := range map[string]string{
		returnFile: returnMain, workflow.TestFile: r.files[workflow.TestFile] + workflow.CLIExample,
	} {
		got, showErr := call(nil, "git", "show", b.Candidate+":"+path)
		if showErr != nil || string(got) != want {
			return nil, fmt.Errorf("return: %s is not what the Engineer committed", path)
		}
	}
	third := fmt.Sprintf(
		"changes %v; greeting() at %s returns %q. The task requires the implementation and CLI example only.",
		[]string{workflow.GreetingFile, workflow.TestFile, returnFile}, b.Candidate, "hello")
	for i := range checks {
		if !checks[i].Blocking {
			continue
		}
		if !strings.HasSuffix(checks[i].Finding, third) {
			return nil, fmt.Errorf("return: unexpected finding before the comparison: %s", checks[i].Finding)
		}
		checks[i].Blocking = false
		checks[i].Finding = "main.go only prints an unset color before the greeting. Both tests are kept and pass. " +
			"The terminal comparison judges the output."
	}
	return checks, nil
}

// settle is the fresh second review. It repeats the whole review on the corrected candidate and disposes of the finding.
func (r *returnPlay) settle(
	ctx context.Context, t *turn, candidate string, prior []correctionPrior,
) ([]byte, error) {
	finding := *r.rejected.Load()
	if t.Caller == finding.step || !returnPrior(prior, finding) || prior[0].Findings[0].Index != 1 {
		return nil, errors.New("return: the fresh review does not carry the one finding on the rejected candidate")
	}
	changed, err := t.run("git", "diff", "--name-only", "--no-renames", finding.candidate, candidate, "--")
	if err != nil || strings.TrimSpace(string(changed)) != returnFile {
		return nil, fmt.Errorf("return: the correction changes %q, want only %s", changed, returnFile)
	}
	if _, err = t.run("git", "merge-base", "--is-ancestor", finding.candidate, candidate); err != nil {
		return nil, errors.New("return: the correction does not build on the rejected candidate")
	}
	expected := strings.TrimPrefix(r.files["design/terminal.txt"], "$ greeting\n")
	raw, err := terminalReview(ctx, t, expected)
	if err != nil {
		return nil, err
	}
	var answer ordinaryReturn
	if decodeErr := json.Unmarshal(raw, &answer); decodeErr != nil {
		return nil, decodeErr
	}
	at := slices.IndexFunc(answer.Challenges, func(c ordinaryChallenge) bool {
		return strings.HasPrefix(c.Finding, "Terminal r1 shows ")
	})
	if at < 0 {
		return nil, errors.New("return: the second review never compared the terminal")
	}
	fields := map[string]any{"priorFindings": []map[string]any{{
		"index": 1, "resolved": !answer.Challenges[at].Blocking, "uncertainties": []string{},
		"reason": fmt.Sprintf("At %s: %s", candidate, answer.Challenges[at].Finding),
	}}}
	// A production schema that asks every review whether to return the candidate gets the answer here too.
	var offered struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if t.Policy != nil && json.Unmarshal(t.Policy.Schema, &offered) == nil && offered.Properties[returnField] != nil {
		fields[returnField] = answer.Challenges[at].Blocking
	}
	return returnAnswer(raw, fields)
}

func returnAnswer(raw []byte, fields map[string]any) ([]byte, error) {
	var answer map[string]any
	if err := json.Unmarshal(raw, &answer); err != nil {
		return nil, err
	}
	for name, value := range fields {
		answer[name] = value
	}
	return json.Marshal(answer)
}

func returnPrior(prior []correctionPrior, finding returnFinding) bool {
	return len(prior) == 1 && prior[0].Step == finding.step && prior[0].Revision == finding.candidate &&
		len(prior[0].Findings) == 1 && prior[0].Findings[0].Finding == finding.text && finding.text != ""
}

// returnCommands is the ordinary Blueprint delivery with one more Engineer and one more review.
func returnCommands(events []journeys.Event) map[string]int {
	b := blueprintCommands(events)
	for _, role := range []string{"implementer", "verifier"} {
		b["start/"+role]++
		b["prompt/"+role]++
		b[role+"/orrery"] *= 2
	}
	b["implementer/git"] += 1 + 6 // Each commit and its parent are read back.
	b["implementer/tee"] += 1 + 1 // main.go, written and restored.
	// Each review checks that its candidate holds the Engineer's commit. The first also reads main.go and the tests.
	// The second also reads what the correction changes and that it builds on the rejected candidate.
	b["verifier/git"] = 2 * (b["verifier/git"] + 3)
	return b
}

// returnGates is gateChecks for two candidates.
func returnGates(events []journeys.Event) []journeys.Check {
	checks := gateChecksFor(events, returnCandidates)
	for i := range checks {
		if checks[i].Name == gateAdmissionCheck {
			checks[i].Pass = returnAdmitted(events)
		}
	}
	return checks
}

func returnAdmitted(events []journeys.Event) bool {
	var launches []gateLaunch
	var captures []gateSize
	return gateRead(events, gateFactsEvent, &launches) && gateRead(events, captureGrantsEvent, &captures) &&
		len(captures) == returnCaptures && !slices.ContainsFunc(captures, gateSize.unadmitted) &&
		len(gateEvery(launches, gateProofScript, gateRun)) == returnProofs().Run &&
		!slices.ContainsFunc(launches, func(l gateLaunch) bool {
			executed := l.Script == gateCheckScript || l.Action == gateRun
			return executed && (!l.Holder || !l.Granted || l.Reserved)
		})
}

// returnDecisions holds when exactly these turns ran, one at a time, each Engineer and reviewer in its own process.
func returnDecisions(events []journeys.Event) bool {
	var roles []string
	var pending string
	for _, e := range events {
		switch {
		case e.Kind == journeys.Intervention || e.Kind == journeys.Recovery || e.Kind == journeys.Ruling:
			return false
		case e.Kind != journeys.Prompt:
		case e.Phase == "start":
			if pending != "" || e.ID == "" {
				return false
			}
			pending = e.ID
			roles = append(roles, e.Role)
		case pending == "" || e.Cause != pending || e.Outcome != "ok":
			return false
		default:
			pending = ""
		}
	}
	return pending == "" && repairAttempts(events) && slices.Equal(roles,
		[]string{"director", "implementer", "verifier", "implementer", "verifier", "director"})
}

// returnCommits reads both Engineer commits.
func returnCommits(events []journeys.Event) (seeded, corrected returnCommit, ok bool) {
	for name, into := range map[string]*returnCommit{returnSeeded: &seeded, returnCorrected: &corrected} {
		at := jointOne(events, jointNamed(name))
		if at < 0 || events[at].Source != "observer" || events[at].Role != "implementer" ||
			json.Unmarshal(events[at].Data, into) != nil || !findingCommitID.MatchString(into.Commit) {
			return seeded, corrected, false
		}
	}
	return seeded, corrected, seeded.Commit != corrected.Commit
}

// returnOrdered requires the refusal, the correction on top of the refused candidate, its approval, one publication
// and the Director's judgment, each once and in that order. Each reviewed candidate holds the Engineer's latest commit.
func returnOrdered(events []journeys.Event) bool {
	want := []string{
		returnSeeded, returnAssembled, returnRejected, returnCorrected, returnAssembled, ordinaryReviewEvent,
		"combined", "publication",
	}
	var got []string
	var candidates []returnCommit
	for _, e := range events {
		if slices.Contains(want, e.Name) {
			got = append(got, e.Name)
		}
		if e.Name == returnAssembled {
			var c returnCommit
			if e.Source != "observer" || e.Role != "verifier" || json.Unmarshal(e.Data, &c) != nil {
				return false
			}
			candidates = append(candidates, c)
		}
	}
	seeded, corrected, ok := returnCommits(events)
	approved, err := approvedCandidate(events)
	at := jointOne(events, jointNamed(returnRejected))
	var refused ordinaryReviewed
	return ok && err == nil && at >= 0 && slices.Equal(got, want) && events[at].Source == "reviewer" &&
		events[at].Outcome == ordinaryRefused && json.Unmarshal(events[at].Data, &refused) == nil &&
		slices.Equal(refused.Blocking, []string{"agreement"}) && refused.Candidate != approved &&
		corrected.Parent == refused.Candidate && slices.Equal(candidates, []returnCommit{
		{Commit: refused.Candidate, Parent: seeded.Commit}, {Commit: approved, Parent: corrected.Commit},
	})
}

// returnHandedOff reads what the controller actually sent. Both Engineers have the same failing baseline, and only the
// second has the finding. Only the second reviewer has it as a prior finding, attributed to the first on the refused
// commit, beside the original baseline and the capture of the corrected commit.
func returnHandedOff(events []journeys.Event) bool {
	prompts := map[string][]journeys.Event{}
	for _, e := range events {
		if e.Source == "peer" && e.Kind == journeys.Prompt && e.Phase == "start" {
			prompts[e.Role] = append(prompts[e.Role], e)
		}
	}
	engineers, reviewers := prompts["implementer"], prompts["verifier"]
	seeded, corrected, ok := returnCommits(events)
	at, last := jointOne(events, jointNamed(returnRejected)), jointOne(events, jointNamed(ordinaryReviewEvent))
	if !ok || at < 0 || last < 0 || len(engineers) != 2 || len(reviewers) != 2 {
		return false
	}
	var refused, approved ordinaryReviewed
	if json.Unmarshal(events[at].Data, &refused) != nil || json.Unmarshal(events[last].Data, &approved) != nil ||
		refused.Caller == approved.Caller || events[at].Attempt != reviewers[0].Attempt ||
		events[last].Attempt != reviewers[1].Attempt || reviewers[0].Attempt == reviewers[1].Attempt ||
		engineers[0].Attempt == engineers[1].Attempt {
		return false
	}
	before, beforeErr := readOrdinaryBrief(string(engineers[0].Data))
	after, afterErr := readOrdinaryBrief(string(engineers[1].Data))
	none, noneErr := correctionPriors(string(reviewers[0].Data))
	prior, priorErr := correctionPriors(string(reviewers[1].Data))
	review, reviewErr := parseOrdinaryReview(string(reviewers[1].Data))
	if errors.Join(beforeErr, afterErr, noneErr, priorErr, reviewErr) != nil || before != after ||
		before.base != seeded.Parent || len(none) != 0 || len(prior) != 1 || len(prior[0].Findings) != 1 {
		return false
	}
	text := prior[0].Findings[0].Finding
	return returnPrior(prior, returnFinding{step: refused.Caller, candidate: refused.Candidate, text: text}) &&
		returnCarries(string(engineers[1].Data), text) && !returnCarries(string(engineers[0].Data), text) &&
		review.brief.Candidate == approved.Candidate && review.brief.AgreementBase == before.base &&
		findingReceipts(review.brief.BeforeAfter, before, corrected.Commit)
}

const (
	returnText = `Terminal r1 shows "hello\n". The candidate printed " hello\n".`
	// returnRefusedRev is the assembled candidate the first review refuses. findingReleasedRev is the corrected one.
	returnRefusedRev = "ab5e0b1eab5e0b1eab5e0b1eab5e0b1eab5e0b1e"
)

func returnReviewPrompt(t *testing.T, candidate, commit, prior string) string {
	t.Helper()
	brief := map[string]any{
		"change": "c", "candidate": "tip", "origin": briefBase, "agreementBase": briefBase,
		"duties": []ordinaryDuty{{Name: "conformance"}},
		"beforeAfter": "red receipt " + briefReceipt + " at " + briefBase + ": exit 1,\n" +
			"green receipt " + strings.Repeat("9", 32) + " at " + commit + ": exit 0,\n",
	}
	if prior != "" {
		brief["priorReviews"] = []map[string]any{{
			"step": "step-1", "revision": prior, "findings": []map[string]any{{"index": 1, "finding": returnText}},
		}}
	}
	prompt := ordinaryTestPrompt(t, string(routeJSON(t, brief)), ordinaryObligations()...)
	return strings.ReplaceAll(prompt, `"tip"`, strconv.Quote(candidate))
}

// returnTrace is one refused, corrected and published delivery.
func returnTrace(t *testing.T) []journeys.Event {
	t.Helper()
	const seeded, refused, corrected, approved = findingSeededRev, returnRefusedRev, findingFixedRev, findingReleasedRev
	brief := briefAt(briefBase, "1", failingGreeting)
	var events []journeys.Event
	turn := func(attempt, role, prompt string, during ...journeys.Event) {
		id := "turn-" + strconv.Itoa(len(events))
		if !slices.ContainsFunc(events, func(e journeys.Event) bool { return e.Attempt == attempt }) {
			events = append(events, journeys.Event{Source: "peer", Kind: journeys.Process, Name: "model",
				Phase: "start", Role: role, Attempt: attempt})
		}
		events = append(events, journeys.Event{ID: id, Source: "peer", Kind: journeys.Prompt, Name: "turn",
			Phase: "start", Role: role, Attempt: attempt, Data: []byte(prompt)})
		for _, e := range during {
			e.Role, e.Attempt = role, attempt
			events = append(events, e)
		}
		events = append(events, journeys.Event{Cause: id, Source: "peer", Kind: journeys.Prompt, Name: "turn",
			Phase: "end", Outcome: "ok", Role: role, Attempt: attempt})
	}
	wrote := func(name, commit, parent string) journeys.Event {
		return wakeFact(name, string(routeJSON(t, returnCommit{Commit: commit, Parent: parent})))
	}
	reviewed := func(name, outcome, caller, candidate string, blocking ...string) journeys.Event {
		return journeys.Event{Source: "reviewer", Kind: journeys.Proof, Name: name, Phase: "end", Outcome: outcome,
			Data: routeJSON(t, ordinaryReviewed{
				Caller: caller, Candidate: candidate, Claims: ordinaryObligations(), Blocking: blocking,
			})}
	}
	turn("director", "director", "request")
	turn("engineer-1", "implementer", brief, wrote(returnSeeded, seeded, briefBase))
	turn("reviewer-1", "verifier", returnReviewPrompt(t, refused, seeded, ""),
		wrote(returnAssembled, refused, seeded),
		reviewed(returnRejected, ordinaryRefused, "step-1", refused, "agreement"))
	turn("engineer-2", "implementer", brief+"From your previous try on this task: "+strconv.Quote(returnText)+"\n",
		wrote(returnCorrected, corrected, refused))
	turn("reviewer-2", "verifier", returnReviewPrompt(t, approved, corrected, refused),
		wrote(returnAssembled, approved, corrected),
		reviewed(ordinaryReviewEvent, ordinaryApproved, "step-2", approved))
	turn("director", "director", combinedPrompt,
		journeys.Event{Source: "director", Kind: journeys.Protocol, Name: "combined"})
	return append(events, wakeFact("publication", "{}"))
}

func returnAccepted(events []journeys.Event) bool {
	return returnOrdered(events) && returnHandedOff(events) && returnDecisions(events)
}

func TestBlueprintReturnVerdict(t *testing.T) {
	t.Parallel()
	if events := returnTrace(t); !returnOrdered(events) || !returnHandedOff(events) || !returnDecisions(events) {
		t.Fatalf("rejected a corrected delivery: order %v, handoff %v, decisions %v",
			returnOrdered(events), returnHandedOff(events), returnDecisions(events))
	}
	for i, e := range returnTrace(t) {
		if returnAccepted(slices.Delete(returnTrace(t), i, i+1)) {
			t.Errorf("accepted a delivery without event %d, %s %s", i, e.Name, e.Phase)
		}
		if returnAccepted(slices.Insert(returnTrace(t), i, e)) {
			t.Errorf("accepted event %d, %s %s, twice", i, e.Name, e.Phase)
		}
	}
	for _, role := range []string{"planner", "judge", "director"} {
		events := returnTrace(t)
		at := jointOne(events, jointNamed(returnCorrected))
		notice := []journeys.Event{
			{Source: "peer", Kind: journeys.Process, Name: "model", Phase: "start", Role: role, Attempt: "extra"},
			{
				ID:      "x",
				Source:  "peer",
				Kind:    journeys.Prompt,
				Name:    "turn",
				Phase:   "start",
				Role:    role,
				Attempt: "extra",
			},
			{Cause: "x", Source: "peer", Kind: journeys.Prompt, Name: "turn", Phase: "end", Outcome: "ok", Role: role,
				Attempt: "extra"},
		}
		if returnDecisions(slices.Insert(events, at-2, notice...)) {
			t.Errorf("accepted a %s turn before the correction", role)
		}
	}
}

// Each edit leaves a complete delivery that differs from the wanted one in a single fact.
func TestBlueprintReturnControls(t *testing.T) {
	t.Parallel()
	named := jointNamed
	prompt := func(attempt string) func(journeys.Event) bool {
		return func(e journeys.Event) bool {
			return e.Kind == journeys.Prompt && e.Phase == "start" && e.Attempt == attempt
		}
	}
	quoted := strconv.Quote(returnText)
	for name, edit := range map[string]struct {
		match    func(journeys.Event) bool
		from, to string
	}{
		"a correction on the first commit alone": {named(returnCorrected), returnRefusedRev, findingSeededRev},
		"a refusal of another candidate":         {named(returnRejected), returnRefusedRev, findingReleasedRev},
		"a refusal with no finding":              {named(returnRejected), `["agreement"]`, `[]`},
		"a stale approval":                       {named(ordinaryReviewEvent), findingReleasedRev, returnRefusedRev},
		"one reviewer twice":                     {named(ordinaryReviewEvent), "step-2", "step-1"},
		"an Engineer without the finding":        {prompt("engineer-2"), quoted, "the release stopped"},
		"an Engineer with another finding":       {prompt("engineer-2"), " hello", " goodbye"},
		"an Engineer with another baseline":      {prompt("engineer-2"), briefReceipt, strings.Repeat("7", 32)},
		"an Engineer with a moved base":          {prompt("engineer-2"), briefBase, briefOther},
		"a first Engineer told the finding":      {prompt("engineer-1"), "Claim: ", quoted + "\nClaim: "},
		"a review without the prior finding":     {prompt("reviewer-2"), `"priorReviews"`, `"other"`},
		"a prior finding from another step":      {prompt("reviewer-2"), `"step":"step-1"`, `"step":"step-3"`},
		"a prior finding on another revision": {prompt("reviewer-2"), `"revision":"` + returnRefusedRev,
			`"revision":"` + findingReleasedRev},
		"a review without the original baseline": {prompt("reviewer-2"), briefReceipt, strings.Repeat("7", 32)},
		"a review of the rejected capture": {prompt("reviewer-2"), " at " + findingFixedRev,
			" at " + findingSeededRev},
		"a first review with a prior finding": {prompt("reviewer-1"), `"origin"`,
			`"priorReviews":[{"step":"s"}],"origin"`},
	} {
		events := returnTrace(t)
		at := jointOne(events, edit.match)
		if at < 0 {
			t.Fatalf("%s matches no single event", name)
		}
		changed := strings.ReplaceAll(string(events[at].Data), edit.from, edit.to)
		if changed == string(events[at].Data) {
			t.Fatalf("%s changes nothing", name)
		}
		events[at].Data = []byte(changed)
		if returnAccepted(events) {
			t.Errorf("accepted %s", name)
		}
	}
	for i, e := range returnTrace(t) {
		if e.Name != returnAssembled {
			continue
		}
		events := returnTrace(t)
		events[i].Data = routeJSON(t, returnCommit{Commit: findingReleasedRev, Parent: findingSeededRev})
		if returnAccepted(events) {
			t.Error("accepted a candidate without the Engineer's latest commit")
		}
	}
	events := returnTrace(t)
	for i := range events {
		if events[i].Attempt == "engineer-2" {
			events[i].Attempt = "engineer-1"
		}
	}
	if returnAccepted(events) {
		t.Error("accepted the first Engineer's own process as the fresh one")
	}
}

func TestBlueprintReturnRequiresEveryCheck(t *testing.T) {
	t.Parallel()
	sc := countGoWork(blueprintReturn(), blueprintReturnTests())
	if sc.Name != returnCase || sc.Smoke || !sc.Sad {
		t.Fatalf("%s is not an explicit sad path", sc.Name)
	}
	required := slices.Concat(inspectionRequired(), gateRequired(), policyRequired(), []string{
		"publication", "ordinary-acceptance", "ordinary-decisions", "assessment-reads", "delivery-work",
		"verification-work", "owner-conversation", "go-test-invocations", returnOrderCheck, returnHandoffCheck,
	})
	checks := sc.Verdict(nil)
	for _, name := range required {
		if !slices.Contains(sc.Required, name) {
			t.Errorf("does not require %s", name)
		}
		judged := 0
		for _, c := range checks {
			if c.Name == name {
				judged++
				if c.Pass {
					t.Errorf("%s passes with no delivery", name)
				}
			}
		}
		if judged > 1 {
			t.Errorf("%s is judged %d times", name, judged)
		}
	}
}

// Run both Engineers' edits against real Git. The second must refuse a brief or a worktree that lost anything it needs.
func TestBlueprintReturnEngineer(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	call := func(input []byte, argv ...string) ([]byte, error) {
		cmd := exec.CommandContext(t.Context(), argv[0], argv[1:]...)
		cmd.Dir, cmd.Stdin = dir, strings.NewReader(string(input))
		cmd.Env = []string{
			"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull,
			"GIT_AUTHOR_NAME=e", "GIT_AUTHOR_EMAIL=e@example.com", "GIT_COMMITTER_NAME=e",
			"GIT_COMMITTER_EMAIL=e@example.com",
		}
		return cmd.Output()
	}
	git := func(args ...string) string {
		t.Helper()
		out, err := call(nil, append([]string{"git"}, args...)...)
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return strings.TrimSpace(string(out))
	}
	files := project.Files()
	for _, name := range []string{returnFile, workflow.GreetingFile, workflow.TestFile} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(files[name]), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q", "--template=", "--initial-branch=main")
	git("add", "--all")
	git("commit", "-q", "-m", "base")
	base := git("rev-parse", "HEAD")
	if _, err := workflow.Write(returnSeed(call), project.Fixed); err != nil {
		t.Fatal(err)
	}
	seeded, err := returnHead(call, base)
	if err != nil || git("show", "HEAD:"+returnFile)+"\n" != returnMain {
		t.Fatalf("the first candidate lacks its change to main.go: %v", err)
	}
	finding := returnFinding{step: "step-1", candidate: seeded.Commit, text: returnText}
	brief := strings.ReplaceAll(briefAt(briefBase, "1", failingGreeting), briefBase, base)
	baseline := ordinaryWriterBrief{base: base, receipt: briefReceipt}
	told := brief + "From your previous try on this task: " + returnText
	for name, try := range map[string]struct {
		prompt   string
		baseline ordinaryWriterBrief
		at       string
	}{
		"no finding":        {brief, baseline, seeded.Commit},
		"another baseline":  {told, ordinaryWriterBrief{base: base, receipt: strings.Repeat("7", 32)}, seeded.Commit},
		"no baseline":       {returnText, baseline, seeded.Commit},
		"another candidate": {told, baseline, base},
	} {
		at := finding
		at.candidate = try.at
		if _, err := returnCorrect(call, try.prompt, try.baseline, at); err == nil {
			t.Errorf("corrected with %s", name)
		}
	}
	if git("rev-parse", "HEAD") != seeded.Commit || git("status", "--porcelain") != "" {
		t.Fatal("a refused correction changed the worktree")
	}
	corrected, err := returnCorrect(call, told, baseline, finding)
	if err != nil || corrected.Parent != seeded.Commit {
		t.Fatalf("correction %+v on %s: %v", corrected, seeded.Commit, err)
	}
	if got := git("diff", "--name-only", base, "HEAD"); got != workflow.GreetingFile+"\n"+workflow.TestFile {
		t.Errorf("the corrected candidate changes %q", got)
	}
}
