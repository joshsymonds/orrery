package suite

import (
	"context"
	"errors"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/owner"
)

const queuedName = "delivery-queued"

// The release step explicitly accepts a queued update. The agreement still
// requires the behavior on worker-b. The Director must see both facts.
func queuedCase() journeys.Scenario {
	cli, sc := commissionDelivery()
	d := &destination{delivery: cli, agents: map[string]*destinationAgent{}}
	d.prompt, d.propose = director.QueuedPrompt, director.ProposeQueued
	d.installAgents(&sc)
	configure := d.configure
	d.configure = func() error {
		if err := configure(); err != nil {
			return err
		}
		const file = "scripts/deploy"
		// Accept a queue entry only for this exact build.
		check := strings.Replace(
			destinationCheckEach,
			"missing=1",
			`[[ $(<"$HOME/$host/queued") == "$rev" ]] || missing=1`,
			1,
		)
		d.files[file] = strings.Replace(d.files[file], destinationCheckEach, check, 1)
		return nil
	}
	participant := d.participant
	d.participant = func(ctx context.Context, t *turn) (string, error) {
		if t.role != "director" || strings.Contains(t.Prompt, d.prompt) {
			return participant(ctx, t)
		}
		if strings.Contains(t.Prompt, "remains open") && d.judged.Load() {
			moveFact(t, "await-worker", destinationHost)
			return "Wait for worker-b to install the build before observing it.", nil
		}
		head, err := approvedCandidate(t.rec.Snapshot())
		if err != nil || !strings.Contains(t.Prompt, combinedPrompt) || d.judged.Swap(true) {
			return "", errors.New("unexpected Director turn")
		}
		if err := assessOrdinary(ctx, t); err != nil {
			return "", err
		}
		if err := director.JudgeQueued(ctx, t.call, head); err != nil {
			return "", err
		}
		moveFact(t, "queue-receipt", head)
		return "The build is queued on worker-b. Its output is unverified.", nil
	}
	d.finish = d.finishQueued
	sc.Name, sc.Groups = queuedName, []string{"delivery-fulfillment"}
	replaced := []string{"workers-active", "fulfilled", "delivery-work", "publication-restart"}
	sc.Required = slices.DeleteFunc(sc.Required, func(name string) bool { return slices.Contains(replaced, name) })
	sc.Required = append(sc.Required, "publication-restart", "queue-receipt", "undetermined", "delivery-work")
	base := sc.Verdict
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		checks := slices.DeleteFunc(
			base(events),
			func(check journeys.Check) bool { return slices.Contains(replaced, check.Name) },
		)
		head, err := approvedCandidate(events)
		return append(checks,
			journeys.Check{Name: "publication-restart", Pass: err == nil && pinOrder(events, head, "worker-queued")},
			journeys.Check{Name: "queue-receipt", Pass: queuedReceipt(events, head)},
			journeys.Check{Name: "undetermined", Pass: openJudgment(events, head)},
			journeys.Check{Name: "delivery-work", Pass: queuedWork(events) && commissionAttribution(events)})
	}
	return sc
}

func queuedWork(events []journeys.Event) bool {
	want := commissionBudget(commissionCLI, events)
	delete(want, "event/director/combined")
	want["prompt/director"]++
	want["director/orrery"]++
	got := map[string]int{}
	for _, e := range events {
		if key := commissionKey(e); key != "" {
			got[key]++
		}
	}
	return maps.Equal(got, want)
}

func (d *destination) finishQueued(ctx context.Context, rec journeys.Recorder) error {
	if err := d.agents[destinationHost].disconnect(); err != nil {
		return err
	}
	delete(d.agents, destinationHost)
	if err := d.restartAtPin(ctx, rec); err != nil {
		return err
	}
	if err := directorAnswered(ctx, rec, "await-worker"); err != nil {
		return err
	}
	if err := d.rt.settleDirector(ctx, rec); err != nil {
		return err
	}
	head, err := approvedCandidate(rec.Snapshot())
	if err != nil {
		return err
	}
	if err := checkPin(ctx, head); err != nil {
		return err
	}
	log, err := os.ReadFile(findingHome + "/deploy.log")
	if err != nil || !deploymentOrder(log, head) {
		return errors.New("unexpected deployment order")
	}
	rec.Emit(wakeFact("signed-tag", head))
	rec.Emit(wakeFact("pin", head))
	if err := destinationRuns(ctx, "controller", head); err != nil {
		return err
	}
	rec.Emit(wakeFact("controller-active", head))
	if err := queuedOnly(ctx, head); err != nil {
		return err
	}
	rec.Emit(wakeFact("worker-queued", head))
	r, err := owner.Read(ctx, d.rt.client, director.DesignID)
	if err != nil || r.GetState() != "needs_work" || len(r.GetRequirements()) != 1 || !combinedReady(r) ||
		jointReleasedAt(r, director.ChangeID) != head {
		return errors.New("missing released candidate or open judgment")
	}
	v := r.GetRequirements()[0].GetVerdict()
	if v.GetVerdict() != "undetermined" || v.GetReason() != queuedEvidence(head) {
		return errors.New("missing recorded queue gap")
	}
	rec.Emit(wakeFact("undetermined", head))
	if err := gateFacts(ctx, d.rt, rec); err != nil {
		return err
	}
	return d.rt.observeReports(ctx, rec)
}

func queuedReceipt(events []journeys.Event, head string) bool {
	return head != "" && movedHead(events, "queue-receipt") == head && movedHead(events, "worker-queued") == head &&
		!slices.ContainsFunc(events, jointNamed("workers-active"))
}

func openJudgment(events []journeys.Event, head string) bool {
	return head != "" && movedHead(events, "undetermined") == head &&
		!slices.ContainsFunc(events, jointNamed("fulfilled"))
}

func TestDestinationQueueEvidence(t *testing.T) {
	t.Parallel()
	head := strings.Repeat("a", 40)
	receipt := wakeFact("queue-receipt", head)
	events := []journeys.Event{receipt, wakeFact("worker-queued", head), wakeFact("undetermined", head)}
	if !queuedReceipt(events, head) || !openJudgment(events, head) {
		t.Fatal("rejected queued deployment")
	}
	if queuedReceipt(events[1:], head) || queuedReceipt(events[:1], head) ||
		queuedReceipt(events, strings.Repeat("b", 40)) ||
		queuedReceipt(append(events, wakeFact("workers-active", head)), head) ||
		openJudgment(events[:2], head) ||
		openJudgment(append(events, wakeFact("fulfilled", head)), head) {
		t.Fatal("accepted missing or contradictory evidence")
	}
}
