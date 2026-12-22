package suite

import (
	"context"
	"encoding/json"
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
	"github.com/joshsymonds/orrery/internal/journeys/released"
)

// Pause the nonpublisher after the controller has composed the pair and sent
// its first review. Only the greeting can now be approved and published.
func groupHoldCase() journeys.Scenario {
	d := overlapDelivery()
	d.signalFirstPublication()
	d.participant = d.groupHoldTurn
	d.finish = d.pauseGroupMember
	sc := d.scenario()
	sc.Name, sc.Smoke, sc.Groups = "delivery-group-hold", false, []string{"delivery-publication"}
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
	sc.Required = append(sc.Required, "held-peer", "solo-authority", "delivery-work", "verification-work")
	verdict := sc.Verdict
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		checks := slices.DeleteFunc(verdict(events), func(c journeys.Check) bool { return c.Name == "proposal" })
		approved, err := approvedCandidate(events)
		held := movedHead(events, "peer-review")
		return append(
			checks,
			journeys.Check{Name: "proposal", Pass: jointOffered(events)},
			journeys.Check{
				Name: "held-peer",
				Pass: held != "" && slices.ContainsFunc(events, func(e journeys.Event) bool {
					return e.Name == "still-paused" && string(e.Data) == director.JointChangeID && e.Outcome == "ok"
				}),
			},
			journeys.Check{Name: "solo-authority", Pass: err == nil && held != approved &&
				approved == movedHead(events, "greeting-tip") &&
				approved == movedHead(events, "solo-selected") &&
				approved == movedHead(events, "first-push")},
			journeys.Check{Name: "delivery-work", Pass: repairWork(events, groupHoldBudget())},
			journeys.Check{
				Name: "verification-work",
				Pass: publicationWork(
					events,
					released.Counts{Published: 1, Checked: 2, Discover: 18, Run: 4, Gates: 4},
				),
			},
		)
	}
	return countGoWork(sc, map[string]int{"direct": 1, "greeting-capture": 2, "recipe": 3, "gate": 4, "checkout": 1,
		"farewell-capture": 2, "farewell-reproduction": 1, "farewell-recipe": 1})
}

// Measure through the greeting's first checked publication. The peer review
// was interrupted before any reads, the greeting needs a fresh approval and
// the Shipper chooses again. The owner gets one pause notice. Fulfillment
// cannot start while the farewell is outstanding.
func groupHoldBudget() map[string]int {
	b := groupedBudget()
	b["start/judge"], b["prompt/judge"] = 3, 3
	b["verifier/git"], b["verifier/orrery"] = 4, 17
	b["director/orrery"] = 4
	delete(b, "event/director/judgment")
	return b
}

func (d *delivery) groupHoldTurn(ctx context.Context, t *turn) (string, error) {
	switch t.role {
	case "director":
		if strings.Contains(t.Prompt, "paused the epic") {
			moveFact(t, "hold-notice", "")
			return "Farewell is paused. The greeting remains eligible.", nil
		}
		if !strings.Contains(t.Prompt, d.prompt) {
			return "", errors.New("unexpected director message")
		}
	case "judge":
		if movedHead(t.rec.Snapshot(), "peer-review") != "" {
			answer, err := overlapShipping(t)
			if err == nil {
				rows := groupOffer.FindAllStringSubmatch(t.Prompt, -1)
				if len(rows) != 2 {
					return "", errors.New("expected two Changes after the hold")
				}
				for _, row := range rows {
					if row[1] == director.ChangeID && row[2] == "true" {
						moveFact(t, "solo-selected", row[4])
					} else if row[1] != director.JointChangeID || row[2] != "false" {
						return "", errors.New("held peer was eligible for publication")
					}
				}
			}
			return answer, err
		}
	case "verifier":
		p, err := parseOrdinaryReview(t.Prompt)
		if err != nil {
			return "", err
		}
		if p.brief.Change == director.JointChangeID {
			if movedHead(t.rec.Snapshot(), "peer-review") != "" {
				return "", errors.New("held peer reviewed again")
			}
			t.Hold = true
			t.afterHold = func() { moveFact(t, "peer-review", p.brief.Candidate) }
			return "", nil
		}
		if p.brief.Change != director.ChangeID || p.brief.Candidate != movedHead(t.rec.Snapshot(), "greeting-tip") {
			return "", errors.New("expected independent greeting review after hold")
		}
		return d.overlapTurn(ctx, t)
	}
	return d.groupedTurn(ctx, t)
}

func (d *delivery) pauseGroupMember(ctx context.Context, rec journeys.Recorder) error {
	e, err := rec.Await(ctx, func(e journeys.Event) bool { return e.Name == "peer-review" || jointTurnFailed(e) })
	if err != nil || e.Name != "peer-review" {
		return errors.New("missing peer review")
	}
	if err = d.noPublication(ctx); err != nil {
		return err
	}
	peer := director.JointChangeID
	api := d.rt.client.Epics
	before, err := api.Get(ctx, connect.NewRequest(&v1.EpicsGetRequest{Id: peer}))
	if err != nil {
		return err
	}
	var step string
	for _, s := range before.Msg.GetSteps() {
		if s.GetAgent() == "verifier" && s.GetEnd() == "" {
			step = s.GetId()
		}
	}
	if step == "" || before.Msg.GetPaused() {
		return errors.New("expected a live peer review")
	}
	if _, err = api.Pause(ctx, connect.NewRequest(&v1.EpicsPauseRequest{Id: peer})); err != nil {
		return err
	}
	if err = awaitOmission(ctx, rec, "hold-notice"); err != nil {
		return err
	}
	if err = d.rt.settleDirector(ctx, rec); err != nil {
		return err
	}
	first, counts, err := firstPublication(ctx, rec)
	if err != nil {
		return err
	}
	after, err := api.Get(ctx, connect.NewRequest(&v1.EpicsGetRequest{Id: peer}))
	if err != nil {
		return err
	}
	stopped := false
	for _, s := range after.Msg.GetSteps() {
		if s.GetId() == step {
			stopped = s.GetEnd() == "stopped"
		}
	}
	if !after.Msg.GetPaused() || !stopped || first != movedHead(rec.Snapshot(), "greeting-tip") {
		return fmt.Errorf("held peer paused=%t stopped=%t or wrong revision", after.Msg.GetPaused(), stopped)
	}
	for _, r := range after.Msg.GetReleases() {
		if r.GetPart() == "release" {
			return errors.New("held peer received publication credit")
		}
	}
	rec.Emit(wakeFact("still-paused", after.Msg.GetEpic().GetId()))
	if !observedGateResults(
		mergeGateDir,
		first+" 0",
		movedHead(rec.Snapshot(), "farewell-tip")+" 0",
		string(e.Data)+" 0",
		string(e.Data)+" 0",
	) {
		return errors.New("missing separate gates on the original tips and both checks on the abandoned candidate")
	}
	if err = gateFacts(ctx, d.rt, rec); err != nil {
		return err
	}
	data, err := json.Marshal(counts)
	if err != nil {
		return err
	}
	rec.Emit(journeys.Event{Source: "observer", Kind: journeys.Proof, Name: "publication", Outcome: "ok", Data: data})
	return nil
}
