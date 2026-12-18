package suite

import (
	"context"
	"fmt"
	"sync"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/cli"
	fleet "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/fixture"
)

func fleetJoin() journeys.Scenario {
	var w *fixture.World
	members := []string{"worker-a", "worker-b"}
	return journeys.Scenario{
		Name: "fleet-join", Groups: []string{"fleet"}, Required: members,
		Setup: func(ctx context.Context, rec journeys.Recorder) error {
			var err error
			w, err = fixture.StartFleet(ctx, rec)
			return err
		},
		Actor: func(ctx context.Context, rec journeys.Recorder) error {
			client := fleetv1connect.NewHostsClient(cli.SessionHTTPClient(w.Socket()), cli.SessionBaseURL)
			var wg sync.WaitGroup
			for _, host := range members {
				wg.Go(func() {
					dir := "/work/" + host
					work := &fleet.Work{Kind: &fleet.Work_CheckFolder{CheckFolder: &fleet.CheckFolder{Dir: dir}}}
					start := rec.Emit(
						journeys.Event{
							Source: "owner",
							Host:   host,
							Kind:   journeys.Command,
							Name:   "check-folder",
							Phase:  "start",
						},
					)
					res, err := client.Call(ctx, connect.NewRequest(&fleet.HostsCallRequest{Host: host, Work: work}))
					e := journeys.Event{
						Source: "owner",
						Host:   host,
						Kind:   journeys.Command,
						Name:   "check-folder",
						Phase:  "end",
						Cause:  start.ID,
					}
					switch {
					case err != nil:
						e.Outcome = connect.CodeOf(err).String()
					case res.Msg.GetResult().GetOk():
						e.Outcome = "ok"
						e.Data = []byte(res.Msg.GetResult().GetFolder())
					default:
						e.Outcome = res.Msg.GetResult().GetResultCode().String()
					}
					rec.Emit(e)
				})
			}
			wg.Wait()
			return ctx.Err()
		},
		Verdict: func(events []journeys.Event) []journeys.Check {
			var checks []journeys.Check
			for _, e := range events {
				if e.Name == "check-folder" && e.Phase == "end" {
					checks = append(
						checks,
						journeys.Check{
							Name: e.Host,
							Pass: e.Outcome == "ok" && string(e.Data) == fmt.Sprintf("/work/%s", e.Host),
						},
					)
				}
			}
			return checks
		},
		Cleanup: func(ctx context.Context) error {
			if w != nil {
				return w.Close(ctx)
			}
			return nil
		},
	}
}
