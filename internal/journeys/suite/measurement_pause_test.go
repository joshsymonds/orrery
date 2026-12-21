package suite

import (
	"context"
	"errors"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
)

// Pause only after the verifier receives its command report and is waiting
// for a reply. Check the same step through the registered device.
func (d *delivery) pauseMeasurement(ctx context.Context, rec journeys.Recorder) error {
	held, err := rec.Await(
		ctx,
		func(e journeys.Event) bool { return e.Name == "measurement-held" || jointTurnFailed(e) },
	)
	if err != nil || held.Name != "measurement-held" || held.Attempt == "" {
		return errors.New("no verifier at the pause barrier")
	}
	epics := d.rt.client.Epics
	read := func() (*v1.EpicsGetResponse, error) {
		res, err := epics.Get(ctx, connect.NewRequest(&v1.EpicsGetRequest{Id: director.ChangeID}))
		if err != nil {
			return nil, err
		}
		return res.Msg, nil
	}
	before, err := read()
	if err != nil {
		return err
	}
	var step string
	for _, s := range before.GetSteps() {
		if s.GetEnd() == "" && s.GetAgent() == "verifier" {
			if step != "" {
				return errors.New("ambiguous live verifier")
			}
			step = s.GetId()
		}
	}
	if step == "" || before.GetPaused() {
		return errors.New("missing active verifier")
	}
	if _, err = epics.Pause(ctx, connect.NewRequest(&v1.EpicsPauseRequest{Id: director.ChangeID})); err != nil {
		return err
	}
	if err := awaitOmission(ctx, rec, "measurement-paused"); err != nil {
		return err
	}
	if err := d.rt.settleDirector(ctx, rec); err != nil {
		return err
	}
	after, err := read()
	if err != nil {
		return err
	}
	var stopped bool
	for _, s := range after.GetSteps() {
		if s.GetId() == step {
			stopped = s.GetEnd() == "stopped"
		}
		if s.GetEnd() == "" {
			return errors.New("step still running after pause")
		}
	}
	if !after.GetPaused() || !stopped {
		return errors.New("pause failed to stop the witness")
	}
	rec.Emit(
		journeys.Event{
			Source:  "owner",
			Kind:    journeys.Barrier,
			Name:    "measurement-stopped",
			Phase:   "met",
			Attempt: held.Attempt,
		},
	)
	return d.omissionHeld(ctx)
}
