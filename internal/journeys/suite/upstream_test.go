package suite

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/build"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/project"
	"github.com/joshsymonds/orrery/internal/journeys/released"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
)

const (
	upstreamCase    = "delivery-upstream"
	upstreamRequest = "Main has another contribution. Bring it into the greeting while its writer keeps working."
	upstreamAsked   = "Asked the greeting to take main."
	upstreamSettled = "The greeting now builds on main. Its writer still holds the original checkout."
	upstreamDone    = "The released greeting is verified."
)

// The facts of the move, in the order a correct delivery leaves them.
const (
	upstreamHeld      = "upstream-held"      // Writer: its base, with both edits uncommitted.
	upstreamPushed    = "target-advanced"    // Observer: the independent commit on origin's main.
	upstreamStored    = "upstream-stored"    // Director: the stored base after the settled take.
	upstreamTaken     = "upstream-taken"     // Director: the Change branch at the same point.
	upstreamKept      = "upstream-kept"      // Writer: its unchanged HEAD after the move.
	upstreamWritten   = "upstream-written"   // Writer: the commit of the retained edit.
	upstreamCandidate = "upstream-candidate" // Observer: the gated integration under review.
	upstreamParents   = "upstream-parents"   // Observer: that integration's parents.
	upstreamPublished = "upstream-published" // Observer: the revision at both destinations.

	upstreamResolution = "upstream-resolved" // Integrator, on a conflict only: its merge of the writer's commit.
)

// upstream holds a real writer with uncommitted edits while an independent
// clone pushes to origin and the Change takes main. Variants can replace the
// neighbor's contribution or act at the boundaries in finishUpstream.
type upstream struct {
	*delivery
	neighbor neighborChange
}

// The package gate must pass on main before the greeting lands, or no take of
// main could pass it. The stronger witness is overlaid until the writer
// commits it, as commission-overlap does.
func upstreamDelivery(n neighborChange) *upstream {
	u := &upstream{delivery: newDelivery(), neighbor: n}
	green := overlapDelivery().files
	for _, name := range []string{"greeting.witness", "greeting-overlay.json", workflow.TestFile} {
		u.files[name] = green[name]
	}
	u.configure = func() error { return os.Mkdir(mergeGateDir, 0o700) }
	u.participant, u.finish = u.playUpstream, u.finishUpstream
	return u
}

func deliveryUpstream() journeys.Scenario {
	return upstreamDelivery(neighbor(false)).withHistory()
}

func (u *upstream) withHistory() journeys.Scenario {
	sc := u.scenario()
	setup := sc.Setup
	sc.Setup = func(ctx context.Context, rec journeys.Recorder) error {
		if err := setup(ctx, rec); err != nil {
			return err
		}
		// Keep every value either destination holds, not only the last.
		_, err := originGit(ctx, "config", "core.logAllRefUpdates", "true")
		return err
	}
	sc.Name, sc.Smoke, sc.Sad, sc.Groups = upstreamCase, false, true, []string{"upstream"}
	return checkUpstream(sc, u.conflicting())
}

func (u *upstream) playUpstream(ctx context.Context, t *turn) (string, error) {
	var err error
	switch t.role {
	case "director":
		return u.directUpstream(ctx, t)
	case "planner":
		if u.planned.Swap(true) {
			return "", errors.New("unexpected replan")
		}
		t.Structured, err = workflow.OverlapPlanner()
		return string(t.Structured), err
	case "implementer":
		t.Structured, err = u.writeAcrossMove(ctx, t)
	case "integrator":
		t.Structured, err = u.resolveUpstream(t)
	case "verifier":
		t.Structured, err = u.reviewUpstream(ctx, t)
	default:
		return "", errors.New("unexpected participant across the upstream move")
	}
	if err != nil {
		return "", err
	}
	return string(t.Structured), observeParticipant(t, string(t.Structured))
}

func (u *upstream) directUpstream(ctx context.Context, t *turn) (string, error) {
	switch {
	case strings.Contains(t.Prompt, u.prompt):
		return u.direct(ctx, t)
	case strings.Contains(t.Prompt, upstreamRequest):
		input, err := json.Marshal(map[string]string{"id": director.ChangeID, "reason": upstreamRequest})
		if err != nil {
			return "", err
		}
		if _, err := t.call(input, "/bin/orrery", "tool", "change_take_main"); err != nil {
			return "", err
		}
		return upstreamAsked, nil
	case strings.Contains(t.Prompt, combinedPrompt):
		head, err := approvedCandidate(t.rec.Snapshot())
		if err != nil {
			return "", err
		}
		if err := released.Published(ctx, findingHome, head); err != nil {
			return "", err
		}
		moveFact(t, upstreamPublished, head)
		if err := u.upstreamMetrics(t); err != nil {
			return "", err
		}
		return u.ordinaryFulfill(ctx, t)
	case strings.Contains(t.Prompt, upstreamTell):
		return u.observeTake(ctx, t)
	}
	return "", errors.New("unexpected Director wake")
}

// upstreamTell opens a notice from the Change to its steerer.
const upstreamTell = `kind="tell" id="epic:` + director.ChangeID + `:tell:`

var upstreamBase = regexp.MustCompile(`^candidate \S+, stored base ([0-9a-f]{40})\n`)

// The take tells its steerer how it ended only once its result is durable.
// Judge it by where the branch and stored base stand, not by that text.
func (u *upstream) observeTake(ctx context.Context, t *turn) (string, error) {
	branch, err := u.repoGit(ctx, "rev-parse", "--verify", build.BranchRef(director.ChangeID))
	if err != nil {
		return "", err
	}
	input, err := json.Marshal(map[string]string{"id": director.ChangeID, "part": "tasks"})
	if err != nil {
		return "", err
	}
	page, err := t.call(input, "/bin/orrery", "tool", "change_get")
	if err != nil {
		return "", err
	}
	stored := upstreamBase.FindSubmatch(page)
	if stored == nil {
		return "", errors.New("the Change names no stored base")
	}
	moveFact(t, upstreamStored, string(stored[1]))
	pushed := movedHead(t.rec.Snapshot(), upstreamPushed)
	if pushed == "" || string(stored[1]) != branch {
		return "", errors.New("the branch and stored base moved apart")
	}
	if _, err := u.repoGit(ctx, "merge-base", "--is-ancestor", pushed, branch); err != nil {
		return "", errors.New("the settled take did not bring in main")
	}
	if !observedGateResults(mergeGateDir, branch+" 0") {
		return "", errors.New("the branch moved without its own passing gate")
	}
	// The writer resumes on this fact, so record it after every check.
	moveFact(t, upstreamTaken, branch)
	return upstreamSettled, nil
}

// writeAcrossMove leaves both edits uncommitted across the move, then
// requires the same HEAD, status and diff before committing them.
func (u *upstream) writeAcrossMove(ctx context.Context, t *turn) ([]byte, error) {
	base, err := fanoutGit(t, "rev-parse", "HEAD")
	if err != nil || base != *u.initial.Load() || !overlapBaseline(t.Prompt, base, "greeting") {
		return nil, errors.New("writer needs its failed witness at the original base")
	}
	edits := []struct{ path, content string }{
		{workflow.GreetingFile, project.Fixed},
		{workflow.TestFile, u.files["greeting.witness"]},
	}
	for _, e := range edits {
		if _, err := t.call([]byte(e.content), "tee", "--", e.path); err != nil {
			return nil, err
		}
	}
	before, err := heldCheckout(t)
	if err != nil {
		return nil, err
	}
	moveFact(t, upstreamHeld, base)
	if err := awaitReport(ctx, t, upstreamTaken); err != nil {
		return nil, err
	}
	head, err := fanoutGit(t, "rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	after, err := heldCheckout(t)
	if err != nil || after != before || head != base {
		return nil, errors.New("the active writer's checkout changed under it")
	}
	moveFact(t, upstreamKept, head)
	if _, err := fanoutGit(t, "add", "--", edits[0].path, edits[1].path); err != nil {
		return nil, err
	}
	if _, err := fanoutGit(t, "commit", "-qm", "Correct greeting"); err != nil {
		return nil, err
	}
	commit, err := fanoutGit(t, "rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	moveFact(t, upstreamWritten, commit)
	return []byte(`{"status":"done"}`), nil
}

// heldCheckout is every tracked and untracked difference from HEAD.
func heldCheckout(t *turn) (string, error) {
	files, err := fanoutGit(t, "status", "--porcelain", "--untracked-files=all")
	if err != nil {
		return "", err
	}
	diff, err := fanoutGit(t, "diff", "HEAD", "--")
	return files + "\n" + diff, err
}

// The integration's gate records the commit its fresh checkout actually had.
// Inspect that same commit before the reviewer judges it.
func (u *upstream) reviewUpstream(ctx context.Context, t *turn) ([]byte, error) {
	p, err := parseOrdinaryReview(t.Prompt)
	if err != nil {
		return nil, err
	}
	events := t.rec.Snapshot()
	pushed, taken := movedHead(events, upstreamPushed), movedHead(events, upstreamTaken)
	refs, err := originHeads(ctx)
	if err != nil || !untouchedOrigin(pushed, refs) || noPublishScript() != nil {
		return nil, errors.New("destination changed before approval")
	}
	if p.brief.Origin != pushed || p.brief.AgreementBase != *u.initial.Load() {
		return nil, errors.New("the review confuses the agreement and the moved destination")
	}
	moveFact(t, upstreamCandidate, p.brief.Candidate)
	parents, err := u.repoGit(ctx, "show", "-s", "--format=%P", p.brief.Candidate)
	if err != nil {
		return nil, err
	}
	moveFact(t, upstreamParents, parents)
	if err := u.upstreamReproduced(ctx, p.brief, events); err != nil {
		return nil, err
	}
	inspect := u.overlapChanges
	gates := []string{taken + " 0", p.brief.Candidate + " 0"}
	if u.conflicting() {
		// The reviewer reads the whole resolved file. The engine gated the
		// resolver's merge before composing it (upstreamGates).
		inspect = u.resolvedChanges
		gates = append(gates, p.brief.Candidate+" 0")
	} else {
		kept, err := u.repoGit(ctx, "show", p.brief.Candidate+":"+u.neighbor.file)
		if err != nil || kept != strings.TrimSpace(u.neighbor.content) {
			return nil, errors.New("the integration lost main's contribution")
		}
	}
	if !observedGateResults(mergeGateDir, gates...) {
		return nil, errors.New("the integration has no passing gate of its own")
	}
	return reviewWithChanges(ctx, t, p, inspect)
}

// Two commands capture the greeting: the overlaid task witness and the
// agreement's reproduction. Admission covers both.
func (u *upstream) upstreamMetrics(t *turn) error {
	const overlay = "-overlay=greeting-overlay.json"
	named := []string{"-count=1", "-v", "-run", "^" + workflow.TestName + "$", "."}
	capture := append([]string{"/usr/bin/env", "go", "test"}, named...)
	overlaid := append([]string{"/usr/bin/env", "go", "test", overlay}, named...)
	for _, read := range []struct {
		name     string
		commands [][]string
	}{
		{gateSizesEvent, [][]string{{gateCheckScript}}},
		{captureGrantsEvent, [][]string{capture, overlaid}},
	} {
		var all []gateSize
		for _, argv := range read.commands {
			sizes, err := gateMetrics(t, u.rt.Repo, argv)
			if err != nil {
				return err
			}
			all = append(all, sizes...)
		}
		data, err := json.Marshal(all)
		if err != nil {
			return err
		}
		e := gateObserved(read.name)
		e.Outcome, e.Data = "ok", data
		t.rec.Emit(e)
	}
	return nil
}

func (u *upstream) repoGit(ctx context.Context, args ...string) (string, error) {
	out, err := findingGitHost().Git(ctx, hostexec.GitCall{Dir: u.rt.Repo, Args: args})
	return strings.TrimSpace(string(out)), err
}

func (u *upstream) finishUpstream(ctx context.Context, rec journeys.Recorder) error {
	e, err := rec.Await(ctx, func(e journeys.Event) bool { return e.Name == upstreamHeld || jointTurnFailed(e) })
	if err != nil || e.Name != upstreamHeld {
		return errors.New("no writer held an edit")
	}
	if err := u.noPublication(ctx); err != nil {
		return err
	}
	pushed, err := u.neighbor.pushFrom(ctx, *u.initial.Load(), filepath.Join(findingHome, "neighbor"))
	if err != nil {
		return err
	}
	rec.Emit(wakeFact(upstreamPushed, pushed))
	if _, err := u.rt.client.Control.Say(ctx, connect.NewRequest(
		&v1.SayRequest{Id: sessionID, Text: upstreamRequest, PromptId: "take-main"},
	)); err != nil {
		return err
	}
	if err := u.rt.verifyDelivery(ctx, rec); err != nil {
		return err
	}
	if err := u.upstreamHistory(ctx, rec); err != nil {
		return err
	}
	if err := gateFacts(ctx, u.rt, rec); err != nil {
		return err
	}
	return u.rt.readTranscript(ctx, rec)
}

// Reflogs expose a value that was moved to and then replaced, which a final
// read of each ref would miss.
func (u *upstream) upstreamHistory(ctx context.Context, rec journeys.Recorder) error {
	branch, err := u.repoGit(ctx, "reflog", "show", "--format=%H", build.BranchRef(director.ChangeID))
	if err != nil {
		return err
	}
	rec.Emit(wakeFact(upstreamBranchLog, branch))
	for ref, name := range map[string]string{"main": upstreamMainLog, "published": upstreamPublishedLog} {
		log, err := originGit(ctx, "reflog", "show", "--format=%H", "refs/heads/"+ref)
		if err != nil {
			return err
		}
		rec.Emit(wakeFact(name, string(log)))
	}
	return nil
}
