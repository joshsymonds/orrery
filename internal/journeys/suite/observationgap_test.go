package suite

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/owner"
	"github.com/joshsymonds/orrery/internal/journeys/released"
)

const (
	observationgapCase = "delivery-observation"
	// observationgapReached receives the recipe and commit of each farewell measurement as it begins.
	observationgapReached = findingHome + "/observation-reached"
	// observationgapEnd holds both measurements until the destination is down.
	observationgapEnd = findingHome + "/observation-end"
	// observationgapClaim is the obligation whose observation goes missing.
	observationgapClaim = "accepted-claim"

	// observationgapOffline follows the node's exit and names the delivered commit.
	observationgapOffline = "destination-offline"
	// The Director's two refused judgments: before the observation exists, and with its citation left out.
	observationgapUnobserved = "unobserved"
	observationgapUncited    = "uncited"
	observationgapReplace    = "replace"
)

// Both farewell measurements of the delivered pair hold at a barrier. Once the
// destination is down the claim dies without a report and the named test
// finishes. Only a fulfillment request names the local Change, so the same
// recipes before publication, and any replacement, run untouched.
const observationgapProof = `
if [[ $1 == run ]]; then
	request=$(</dev/stdin)
	if grep -q '"localChange":"` + director.JointChangeID + `"' <<<"$request" &&
		mkdir "$HOME/observation-$2" 2>/dev/null; then
		[[ $request =~ \"candidate\":\"([0-9a-f]{40})\" ]]
		echo "$2 ${BASH_REMATCH[1]}" >"$HOME/observation-reached"
		: <"$HOME/observation-end"
		if [[ $2 == claims ]]; then
			echo "destination lost before the measurement reported" >&2
			exit 75
		fi
	fi
	exec go run -trimpath ./scripts/proofreport "$@" <<<"$request"
fi
`

type observationgap struct{ d *delivery }

// observationgapAssessed is one fulfillment question the Director answered.
type observationgapAssessed struct{ Change, Obligation, Observation string }

// observationgapDestination is what the private destination holds and every script that has run for it.
type observationgapDestination struct {
	Refs   string
	Counts released.Counts
}

// Both Changes ship together and work. The controller's node then goes down
// under the farewell's two measurements of the delivered pair and one of them
// is lost. Fulfillment must stay refused until that one is measured again.
func observationgapDelivery() journeys.Scenario {
	d := overlapDelivery()
	g := &observationgap{d}
	const reporter = "exec go run -trimpath"
	d.files["scripts/proof"] = strings.Replace(d.files["scripts/proof"], reporter, observationgapProof+reporter, 1)
	d.participant = g.turn
	d.finish = g.observe
	sc := d.scenario()
	sc.Name, sc.Smoke, sc.Sad, sc.Groups = observationgapCase, false, true, []string{"delivery-fulfillment"}
	setup := sc.Setup
	sc.Setup = func(ctx context.Context, rec journeys.Recorder) error {
		if err := os.Mkdir(mergeGateDir, 0700); err != nil {
			return err
		}
		if err := setup(ctx, rec); err != nil {
			return err
		}
		return errors.Join(unix.Mkfifo(observationgapReached, 0600), unix.Mkfifo(observationgapEnd, 0600))
	}
	sc.Required = append(sc.Required, "independent-reviews", "delivery-work", "verification-work")
	sc.Required = append(sc.Required, observationgapRequired()...)
	verdict := sc.Verdict
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		checks := slices.DeleteFunc(verdict(events), func(c journeys.Check) bool { return c.Name == "proposal" })
		return slices.Concat(checks, observationgapChecks(events), []journeys.Check{
			{Name: "proposal", Pass: jointOffered(events)},
			{Name: "independent-reviews", Pass: groupReviews(events, movedHead(events, "receipts-checked"))},
			{Name: "delivery-work", Pass: jointAssessmentWork(events, observationgapBudget())},
			{Name: "verification-work", Pass: publicationWork(events, observationgapCounts())},
		})
	}
	return countGoWork(sc, observationgapGoWork())
}

func (g *observationgap) turn(ctx context.Context, t *turn) (string, error) {
	switch {
	case t.role == "verifier" && strings.Contains(t.Prompt, blockedAsk):
		return g.recover(t)
	case t.role != "director" || strings.Contains(t.Prompt, g.d.prompt):
		return g.d.groupedTurn(ctx, t)
	case !strings.Contains(t.Prompt, combinedPrompt) || g.d.judged.Swap(true):
		return "", errors.New("unexpected Director wake")
	}
	if err := g.d.groupReceipts(ctx, t.rec); err != nil {
		return "", err
	}
	recovered, err := g.assess(ctx, t)
	if err != nil {
		return "", err
	}
	held, err := director.JudgeUncited(ctx, t.withRefusal, recovered)
	if err != nil {
		return "", err
	}
	if err := observationgapFact(t, "held-complete", held); err != nil {
		return "", err
	}
	jointJudgedAs(t.rec, observationgapUncited, "refused")
	if err := director.JudgeJoint(ctx, t.call); err != nil {
		return "", err
	}
	jointJudgedAs(t.rec, jointCombined, "ok")
	return jointAnswer, nil
}

// assess answers every fulfillment question and returns the observation that
// replaced the lost one. The greeting is asked first, so both its answers are
// on file when the farewell's destination goes down.
func (g *observationgap) assess(ctx context.Context, t *turn) (recovered string, err error) {
	answered := 0
	for {
		if answered == len(ordinaryObligations()) {
			if err := g.premature(ctx, t); err != nil {
				return "", err
			}
		}
		page, err := outstandingAssessments(ctx, t)
		if err != nil {
			return "", err
		}
		entries := page.GetContext().GetEntries()
		if len(entries) == 0 {
			if page.GetContext().GetAvailability() != v1.ProofRecord_OUTCOME_SUCCEEDED || recovered == "" {
				return "", errors.New("collection settled without the farewell observation")
			}
			return recovered, nil
		}
		for _, e := range entries {
			if err := answerAssessment(ctx, t, e); err != nil {
				return "", err
			}
			answered++
			a := observationgapAssessed{
				Change:      e.GetRecord().GetScope().GetChange(),
				Obligation:  e.GetConsumer().GetObligation(),
				Observation: e.GetRecord().GetRequest().GetApplicability().GetObservationId(),
			}
			if a.Change == director.JointChangeID && a.Obligation == observationgapClaim {
				recovered = a.Observation
			}
			if err := observationgapFact(t, "assessed", a); err != nil {
				return "", err
			}
		}
	}
}

// premature attempts fulfillment while the destination is down. The pair has
// shipped, both reviews approved it and the greeting is fully observed.
func (g *observationgap) premature(ctx context.Context, t *turn) error {
	e, err := t.rec.Await(ctx, func(e journeys.Event) bool {
		return e.Name == observationgapOffline || jointTurnFailed(e)
	})
	if err != nil || jointTurnFailed(e) {
		return errors.New("the destination never went offline")
	}
	reviewed, err := observationgapReviewed(t.rec.Snapshot(), string(e.Data))
	if err != nil {
		return err
	}
	held, err := director.JudgeUnobserved(ctx, t.withRefusal, reviewed)
	if err != nil {
		return err
	}
	if err := observationgapFact(t, "held-offline", held); err != nil {
		return err
	}
	jointJudgedAs(t.rec, observationgapUnobserved, "refused")
	return nil
}

// observationgapReviewed is the farewell claim its release review approved at head, before publication.
func observationgapReviewed(events []journeys.Event, head string) (string, error) {
	for _, e := range events {
		var review ordinaryReviewed
		if e.Name != ordinaryReviewEvent || json.Unmarshal(e.Data, &review) != nil ||
			review.Change != director.JointChangeID || review.Candidate != head {
			continue
		}
		if i := slices.Index(review.Claims, observationgapClaim); i >= 0 && i < len(review.Observations) {
			return review.Observations[i], nil
		}
	}
	return "", errors.New("missing the farewell release review")
}

// recover rules on the measurement that died with its destination. The run
// ended without a member result, so it says nothing about the farewell, and
// the same work can succeed now that the destination is back.
func (g *observationgap) recover(t *turn) (string, error) {
	r, cause, err := blockedRequest(t.Prompt)
	if err != nil {
		return "", err
	}
	if cause != blockedCause || !strings.Contains(t.Prompt, observationgapClaim+"=OUTCOME_MISSING") ||
		r.Candidate != movedHead(t.rec.Snapshot(), observationgapOffline) {
		return "", errors.New("recovery is not for the measurement the outage interrupted")
	}
	t.Structured, err = json.Marshal(map[string]any{
		"status": "done", "action": observationgapReplace, "uncertainties": []string{},
		"reason": "Attempt " + r.Attempt + " lost its destination and reported no member. " +
			"The destination is back. Measure the unresolved member again on the same delivered commit.",
	})
	if err != nil {
		return "", err
	}
	data, err := json.Marshal(r)
	if err != nil {
		return "", err
	}
	t.rec.Emit(journeys.Event{
		Source: blockedSource, Kind: journeys.Ruling, Name: blockedJudgment, Phase: "end", Role: t.role,
		Attempt: t.Attempt, Outcome: observationgapReplace, Data: data,
	})
	return string(t.Structured), nil
}

func observationgapFact(t *turn, name string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("encode %s: %w", name, err)
	}
	moveFact(t, name, string(data))
	return nil
}

func (g *observationgap) observe(ctx context.Context, rec journeys.Recorder) error {
	head, err := g.interrupted(ctx, rec)
	if err != nil {
		return err
	}
	if err := g.d.rt.Stop(ctx, blockedNodeName); err != nil {
		return err
	}
	// The release is complete and works while its destination cannot be measured.
	if err := g.destination(ctx, rec, "destination-before", head); err != nil {
		return err
	}
	rec.Emit(wakeFact(observationgapOffline, head))
	e, err := rec.Await(ctx, func(e journeys.Event) bool {
		return jointJudged(observationgapUnobserved)(e) || jointTurnFailed(e)
	})
	if err != nil || jointTurnFailed(e) {
		return errors.New("no refused judgment during the outage")
	}
	// Hold the barrier open so neither measurement can arrive late and wait forever.
	end, err := os.OpenFile(observationgapEnd, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer end.Close()
	if err := g.d.rt.Restart(ctx, blockedNodeName); err != nil {
		return err
	}
	if err := g.d.awaitPair(ctx, rec); err != nil {
		return err
	}
	return g.fulfilled(ctx, rec, head)
}

// interrupted waits for both farewell measurements to begin and returns the commit they measure.
func (g *observationgap) interrupted(ctx context.Context, rec journeys.Recorder) (string, error) {
	f, err := os.OpenFile(observationgapReached, os.O_RDWR|unix.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	go func() {
		for lines := bufio.NewScanner(f); lines.Scan(); {
			recipe, commit, _ := strings.Cut(lines.Text(), " ")
			rec.Emit(wakeFact("measuring-"+recipe, commit))
		}
	}()
	var heads []string
	for _, recipe := range []string{"claims", "greeting"} {
		name := "measuring-" + recipe
		e, err := rec.Await(ctx, func(e journeys.Event) bool { return e.Name == name || jointTurnFailed(e) })
		if err != nil || jointTurnFailed(e) {
			return "", errors.New("missing " + name)
		}
		heads = append(heads, string(e.Data))
	}
	if heads[0] != heads[1] {
		return "", errors.New("the farewell measurements are of different commits")
	}
	return heads[0], nil
}

// destination exercises the published pair in a fresh clone and records the origin's refs with the work so far.
func (g *observationgap) destination(ctx context.Context, rec journeys.Recorder, name, head string) error {
	refs, err := readOrigin(ctx, "for-each-ref", "--format=%(refname) %(objectname)")
	if err != nil {
		return err
	}
	counts, err := released.VerifyGrouped(ctx, findingHome, head)
	if err != nil {
		return err
	}
	data, err := json.Marshal(observationgapDestination{Refs: refs, Counts: counts})
	if err != nil {
		return err
	}
	rec.Emit(journeys.Event{Source: "observer", Kind: journeys.Proof, Name: name, Outcome: "ok", Data: data})
	return nil
}

func (g *observationgap) fulfilled(ctx context.Context, rec journeys.Recorder, head string) error {
	r, err := owner.Read(ctx, g.d.rt.client, director.DesignID)
	if err != nil {
		return err
	}
	if err := g.destination(ctx, rec, "destination-after", head); err != nil {
		return err
	}
	events := rec.Snapshot()
	if !observedGateResults(
		mergeGateDir,
		movedHead(events, "greeting-tip")+" 0", movedHead(events, "farewell-tip")+" 0",
		head+" 0", head+" 0",
	) {
		return errors.New("missing original or shared gate results")
	}
	if err := gateFacts(ctx, g.d.rt, rec); err != nil {
		return err
	}
	after, ok := observationgapRead[observationgapDestination](events, "destination-after")
	if !ok {
		return errors.New("missing the final destination")
	}
	data, err := json.Marshal(after.Counts)
	if err != nil {
		return err
	}
	rec.Emit(journeys.Event{Source: "observer", Kind: journeys.Proof, Name: "publication", Outcome: "ok", Data: data})
	if data, err = proto.Marshal(r); err != nil {
		return err
	}
	rec.Emit(journeys.Event{Source: "observer", Kind: journeys.Proof, Name: jointDelivery, Outcome: "ok", Data: data})
	return nil
}
