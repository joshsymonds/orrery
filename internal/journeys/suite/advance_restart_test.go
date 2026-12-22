package suite

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/journeys/director"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
)

const (
	takeCut   = "take_main"
	batchCut  = "integrate"
	beforeCut = "advance-before-crash"
	afterCut  = "advance-after-restart"
)

func TestAdvanceVerdict(t *testing.T) {
	t.Parallel()
	node := func(phase, state, outcome, revision string, attempt int64) journeys.Event {
		data, err := proto.Marshal(&v1.EpicNode{
			Path:     "M1/take_main",
			Kind:     "take_main",
			Attempt:  attempt,
			State:    state,
			Outcome:  outcome,
			Revision: revision,
		})
		if err != nil {
			t.Fatal(err)
		}
		return journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: phase, Data: data}
	}
	events := []journeys.Event{
		wakeFact("advance-from", wakeCandidate),
		wakeFact("advance-to", wakeMerge),
		node(beforeCut, "running", "", wakeMerge, 0),
		{Source: "fixture", Kind: journeys.Process, Name: "daemon", Phase: "exit", Outcome: "killed"},
		{Source: "fixture", Kind: journeys.Process, Name: "daemon", Phase: "ready"},
		node(afterCut, "ended", "passed", wakeMerge, 0),
		wakeFact(upstreamHeld, wakeCandidate),
		wakeFact(upstreamTaken, wakeMerge),
	}
	if !advanceVerified(events, takeCut) || advanceVerified(events, batchCut) {
		t.Fatal("complete crash and recovery rejected")
	}
	for i := range events {
		if advanceVerified(slices.Delete(slices.Clone(events), i, i+1), takeCut) ||
			advanceVerified(slices.Insert(slices.Clone(events), i, events[i]), takeCut) {
			t.Errorf("missing or duplicate %s/%s credited", events[i].Name, events[i].Phase)
		}
	}
	for _, bad := range []journeys.Event{
		node(afterCut, "ended", "passed", wakeCandidate, 0),
		node(afterCut, "ended", "passed", wakeMerge, 2),
		node(afterCut, "ended", "failed", wakeMerge, 0),
	} {
		trace := slices.Clone(events)
		trace[5] = bad
		if advanceVerified(trace, takeCut) {
			t.Error("wrong revision, attempt or outcome")
		}
	}
	events[2] = node(beforeCut, "ended", "passed", wakeMerge, 0)
	if advanceVerified(events, takeCut) {
		t.Error("already settled before interruption")
	}
}

func advanceVerified(events []journeys.Event, kind string) bool {
	from, to := movedHead(events, "advance-from"), movedHead(events, "advance-to")
	old, next := upstreamHeld, upstreamTaken
	if kind == batchCut {
		old, next = upstreamTaken, "upstream-resolved"
	}
	if from == "" || to == "" || from == to || movedHead(events, old) != from || movedHead(events, next) != to {
		return false
	}
	var order []string
	var path string
	for _, e := range events {
		switch {
		case e.Source == "observer" && (e.Name == "advance-from" || e.Name == "advance-to"):
			order = append(order, e.Name)
		case e.Source == "owner" && e.Kind == journeys.Protocol && (e.Name == beforeCut || e.Name == afterCut):
			n := new(v1.EpicNode)
			if proto.Unmarshal(e.Data, n) != nil || n.GetKind() != kind || n.GetPath() == "" ||
				n.GetRevision() != to || n.GetAttempt() != 0 {
				return false
			}
			if e.Name == beforeCut {
				if n.GetState() != "running" || n.GetOutcome() != "" {
					return false
				}
				path = n.GetPath()
			} else if n.GetState() != "ended" || n.GetOutcome() != "passed" || n.GetPath() != path {
				return false
			}
			order = append(order, e.Name)
		case e.Source == "fixture" && e.Kind == journeys.Process && e.Name == "daemon":
			if e.Phase == "ready" && len(order) > 0 || e.Phase == "exit" && e.Outcome == "killed" {
				order = append(order, e.Phase)
			}
		}
	}
	return slices.Equal(
		order,
		[]string{"advance-from", "advance-to", beforeCut, "exit", "ready", afterCut},
	)
}

func recordAdvance(ctx context.Context, rt *runtime, rec journeys.Recorder, name, target, kind string) error {
	result, err := rt.client.Epics.Get(ctx, connect.NewRequest(&v1.EpicsGetRequest{Id: director.ChangeID}))
	if err != nil {
		return fmt.Errorf("read advancing node: %w", err)
	}
	var take *v1.EpicNode
	for _, n := range result.Msg.GetNodes() {
		if n.GetKind() == kind && n.GetRevision() == target {
			if take != nil {
				return errors.New("multiple matching attempts")
			}
			take = n
		}
	}
	if take == nil {
		return errors.New("branch did not move to the requested revision")
	}
	data, err := proto.Marshal(take)
	if err != nil {
		return err
	}
	rec.Emit(journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: name, Data: data})
	return nil
}

func interruptAdvance(
	ctx context.Context,
	rt *runtime,
	rec journeys.Recorder,
	cut *advanceCut,
	kind string,
) (err error) {
	defer func() { err = errors.Join(err, cut.close()) }()
	move, err := cut.observe(ctx)
	if err != nil {
		return err
	}
	tip, err := findingGitHost().Git(ctx, hostexec.GitCall{Dir: rt.Repo, Args: []string{
		"rev-parse", "--verify", build.BranchRef(director.ChangeID),
	}})
	if err != nil || strings.TrimSpace(string(tip)) != move.to {
		return errors.New("ref has not advanced")
	}
	rec.Emit(wakeFact("advance-from", move.from))
	rec.Emit(wakeFact("advance-to", move.to))
	if err := recordAdvance(ctx, rt, rec, beforeCut, move.to, kind); err != nil {
		return err
	}
	if err := rt.CrashDaemon(); err != nil {
		return err
	}
	return rt.Restart(ctx, "daemon")
}

func advanceRestart() journeys.Scenario {
	u := upstreamDelivery(neighbor(false))
	return withAdvanceRestart(u.withHistory(), u.rt, takeCut)
}

func withAdvanceRestart(sc journeys.Scenario, rt *runtime, kind string) journeys.Scenario {
	sc.Name += "-restart"
	sc.Required = append(slices.Clone(sc.Required), "advance-recovered")
	actor, verdict := sc.Actor, sc.Verdict
	sc.Actor = func(ctx context.Context, rec journeys.Recorder) error {
		cut, err := armAdvance(rt.Repo, kind)
		if err != nil {
			return err
		}
		run, cancel := context.WithCancel(ctx)
		defer cancel()
		done := make(chan error, 1)
		go func() {
			err := interruptAdvance(run, rt, rec, cut, kind)
			if err != nil {
				cancel()
			}
			done <- err
		}()
		actorErr := actor(run, rec)
		cancel()
		if err := errors.Join(actorErr, <-done); err != nil {
			return err
		}
		return recordAdvance(ctx, rt, rec, afterCut, movedHead(rec.Snapshot(), "advance-to"), kind)
	}
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		return append(verdict(events), journeys.Check{Name: "advance-recovered", Pass: advanceVerified(events, kind)})
	}
	return sc
}
