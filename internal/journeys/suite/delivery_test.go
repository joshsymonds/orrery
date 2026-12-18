package suite

import (
	"context"
	"errors"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/fixture"
	"github.com/joshsymonds/orrery/internal/journeys/owner"
	"github.com/joshsymonds/orrery/internal/journeys/project"
)

// A Director acting through its own tool channel has no owner authority.
// Snapshot the offered pair over the public interface before any decision.
func proposal() journeys.Scenario {
	rt := new(runtime)
	return journeys.Scenario{
		Name: "delivery-proposal", Required: []string{"proposal", "unregistered", "stale", "begin", "accepted-notice"},
		Setup: func(ctx context.Context, rec journeys.Recorder) error {
			return rt.open(ctx, rec, func(ctx context.Context, t *turn) (string, error) {
				if t.Caller == sessionID && strings.Contains(t.Prompt, "the owner accepted it at version 1.") {
					rec.Emit(journeys.Event{Source: "director", Kind: journeys.Protocol, Name: "accepted-notice"})
					return "I will wait for delivery.", nil
				}
				if t.Caller != sessionID || !strings.Contains(t.Prompt, director.Prompt) {
					return "", errors.New("unexpected Director turn")
				}
				err := director.Propose(ctx, t.call, rt.Repo, "controller", time.Now())
				if err != nil {
					return "", err
				}
				return "Review the proposed agreement and plan.", nil
			}, func(ctx context.Context, rec journeys.Recorder) (*fixture.World, error) {
				return fixture.StartProject(ctx, rec, project.Files())
			})
		},
		Actor: func(ctx context.Context, rec journeys.Recorder) error {
			_, err := rt.client.Control.Start(
				ctx,
				connect.NewRequest(
					&v1.StartRequest{
						Id:      sessionID,
						Dir:     rt.Repo,
						Harness: "claude",
						Model:   "fixture-claude",
						Prompt:  director.Prompt,
					},
				),
			)
			if err != nil {
				return err
			}
			event, err := rec.Await(ctx, func(e journeys.Event) bool { return e.Name == "turn" && e.Phase == "end" })
			if err != nil || event.Outcome != "ok" {
				return errors.New("director could not propose")
			}
			if watchErr := watch(ctx, rt.client, rec); watchErr != nil {
				return watchErr
			}
			r, err := owner.Read(ctx, rt.client, director.DesignID)
			if err != nil {
				return err
			}
			data, err := proto.Marshal(r)
			if err != nil {
				return err
			}
			rec.Emit(journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: "proposal", Data: data})
			if beginErr := owner.Begin(ctx, rt.client, rt.URL, r, rec); beginErr != nil {
				return beginErr
			}
			_, err = rec.Await(ctx, func(e journeys.Event) bool { return e.Name == "accepted-notice" })
			return err
		},
		Verdict: func(events []journeys.Event) []journeys.Check {
			var checks []journeys.Check
			want := map[string]string{"unregistered": "unauthenticated", "stale": "aborted", "begin": "accepted"}
			for _, e := range events {
				if e.Name == "accepted-notice" {
					checks = append(checks, journeys.Check{Name: e.Name, Pass: e.Source == "director"})
				}
				if result, ok := want[e.Name]; ok && e.Source == "owner" {
					checks = append(checks, journeys.Check{Name: e.Name, Pass: e.Outcome == result})
				}
				if e.Name != "proposal" {
					continue
				}
				var r v1.DeliveryRecord
				valid := proto.Unmarshal(e.Data, &r) == nil && r.GetContract() == director.ContractID &&
					r.GetVersion() == 1 &&
					r.GetAcceptedPlan() == 0 &&
					r.GetPlan().GetRevision() == 1 &&
					len(r.GetPlan().GetChanges()) == 1 &&
					r.GetPlan().GetChanges()[0].GetId() == director.ChangeID
				checks = append(checks, journeys.Check{Name: "proposal", Pass: valid})
			}
			return checks
		},
		Cleanup: rt.close,
	}
}
