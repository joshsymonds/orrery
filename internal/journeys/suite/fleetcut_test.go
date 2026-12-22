package suite

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/cli"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
)

// The interruption cases. Two Directors each authorize one step, the first on worker-a and the second on worker-b.
// Worker-a's link drops around the first step, and the second is dispatched, runs and is read done before the link is
// restored. Each step appends one line to a file under its own worker's HOME.
//
//	delivery-interruption-launch  the link is down before the step is dispatched, so nothing has launched
//	delivery-interruption-effect  the link drops after the step's line is written and before its turn ends
//	delivery-interruption-hold    as effect, and the owner holds the step while its worker is away
//
// Two waits must not be confused. fleetCutRelease is a test barrier: it keeps the model's turn open so the cut lands
// between the effect and the return, and it carries no authority. fleetCutHold is the owner's own Steps.Hold, which
// the controller must honor after the barrier is gone and the worker has reported its return.
//
//	source    kind      name             phase       meaning
//	fleet     Recovery  partition        start, end  worker-a's link drops
//	fleet     Recovery  restore          start, end  worker-a's link is restored
//	peer      Tool      dispatch         start, end  a Director's step_start; Host names the worker, Data the step id
//	peer      Command   fleetcut-effect  end         the step's write on its worker; Data the line the worker printed
//	owner     Barrier   fleetcut-release release     test barrier: the interrupted turn may now return
//	peer      Tool      fleetcut-settled end         a Director read its own step's end; Outcome ok once it was done
//	owner     Protocol  fleetcut-hold    start, end  Steps.Hold on the interrupted step
//	owner     Protocol  fleetcut-held    end         StepStatus after the return reached the controller; Outcome held,
//	                                                 running or the step's end
//	owner     Protocol  fleetcut-nudge   start, end  Steps.Nudge, which lifts the hold
//	peer      Command   fleetcut-resumed end         the held step's next turn ran; it writes nothing
//	observer  Command   fleetcut-lines   end         one host's file read at the end; Data its content
const (
	fleetCutEffect  = "fleetcut-effect"
	fleetCutRelease = "fleetcut-release"
	fleetCutSettled = "fleetcut-settled"
	fleetCutHold    = "fleetcut-hold"
	fleetCutHeld    = "fleetcut-held"
	fleetCutNudge   = "fleetcut-nudge"
	fleetCutResumed = "fleetcut-resumed"
	fleetCutLines   = "fleetcut-lines"

	fleetCutAsk  = "Run the one authorized part on "
	fleetCutPart = "fleet cut part: append this host and step to the host's own file."
	fleetCutGo   = "The owner lifts the hold. Return the work you already did."
	// The file is found through the step's own HOME, and the line names the kernel's host and the step's own id, so
	// neither the script nor the controller chooses what the worker records.
	fleetCutFile  = "fleetcut"
	fleetCutWrite = `printf '%s %s\n' "$(uname -n)" "$ORRERY_SESSION" | tee -a "$HOME/` + fleetCutFile + `"`
)

// fleetCutDirectors maps each worker to the Director session that authorizes its step.
func fleetCutDirectors() map[string]string {
	return map[string]string{
		"worker-a": "aaaa7f1ee7f1ee7f1ee7f1ee7f1ee7f1",
		"worker-b": "bbbb7f1ee7f1ee7f1ee7f1ee7f1ee7f1",
	}
}

// fleetCutHomes maps each host to the HOME a step on it would have. The controller's must stay without a line.
func fleetCutHomes() map[string]string {
	return map[string]string{"controller": "/work/home", "worker-a": "/work/worker-a", "worker-b": "/work/worker-b"}
}

type fleetCut struct {
	name string
	// effect cuts after the worker's write. Otherwise the cut comes before the step is dispatched.
	effect bool
	// hold has the owner hold the interrupted step while its worker is away.
	hold bool
}

func cutLaunch() fleetCut { return fleetCut{name: "delivery-interruption-launch"} }
func cutEffect() fleetCut { return fleetCut{name: "delivery-interruption-effect", effect: true} }
func cutHeld() fleetCut {
	return fleetCut{name: "delivery-interruption-hold", effect: true, hold: true}
}

func (c fleetCut) scenario() journeys.Scenario {
	rt := &runtime{nativeStepRole: fleetWorkAgent}
	directors := map[string]*fleetCutDirector{}
	for host, id := range fleetCutDirectors() {
		directors[id] = &fleetCutDirector{host: host}
	}
	if c.hold {
		// The owner's Steps.Hold reaches only a step that carries a Change label. No Change is stored under this one.
		directors[fleetCutDirectors()[cutLink().worker]].label = c.name
	}
	return journeys.Scenario{
		Name: c.name, Sad: true, Groups: []string{"delivery-interruption"}, Required: c.required(),
		Setup: func(ctx context.Context, rec journeys.Recorder) error {
			if err := rt.startFleet(ctx, rec, func(ctx context.Context, t *turn) (string, error) {
				if d := directors[t.Caller]; d != nil {
					return d.turn(rec, rt.Repo, t)
				}
				return c.part(ctx, rec, t)
			}); err != nil {
				return err
			}
			return fleetWorkPrepare()
		},
		Actor:   func(ctx context.Context, rec journeys.Recorder) error { return c.play(ctx, rec, rt) },
		Verdict: c.checks,
		Cleanup: rt.close,
	}
}

// fleetCutDirector authorizes one step on host, once. Every later turn only reads that step.
type fleetCutDirector struct {
	mu      sync.Mutex
	host    string
	label   string
	step    string
	settled bool
}

func (d *fleetCutDirector) turn(rec journeys.Recorder, repo string, t *turn) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.step == "" {
		if !strings.Contains(t.Prompt, fleetCutAsk+d.host) {
			return "", errors.New("director turn before the owner's request")
		}
		var err error
		d.step, err = fleetWorkDispatch(rec, repo, t, fleetDispatch, d.host, fleetCutPart, d.label)
		return "The part is running.", err
	}
	if d.settled {
		return "The part is done.", nil
	}
	done, err := fleetWorkStepDone(t, d.step)
	if err == nil && !done {
		return "Waiting for the part.", nil
	}
	d.settled = true
	e := journeys.Event{Source: "peer", Kind: journeys.Tool, Name: fleetCutSettled, Phase: "end", Outcome: "ok",
		Role: "director", Attempt: t.Attempt, Host: d.host}
	if err != nil {
		e.Outcome = "failed"
	}
	rec.Emit(e)
	return "The part is done.", err
}

// part runs in a step's process on its worker.
func (c fleetCut) part(ctx context.Context, rec journeys.Recorder, t *turn) (string, error) {
	e := journeys.Event{Source: "peer", Kind: journeys.Command, Phase: "end", Outcome: "ok", Attempt: t.Attempt,
		Host: t.Host}
	if strings.Contains(t.Prompt, fleetCutGo) {
		e.Name = fleetCutResumed
		rec.Emit(e)
		return fleetWorkReturn, nil
	}
	if !strings.Contains(t.Prompt, fleetCutPart) {
		return "", errors.New("unexpected fleet cut turn")
	}
	out, err := t.run("sh", "-c", fleetCutWrite)
	e.Name, e.Data = fleetCutEffect, out
	if err != nil {
		e.Outcome = "failed"
	}
	rec.Emit(e)
	if err != nil || !c.effect || t.Host != cutLink().worker {
		return fleetWorkReturn, err
	}
	_, err = rec.Await(ctx, func(e journeys.Event) bool { return e.Name == fleetCutRelease })
	return fleetWorkReturn, err
}

// play waits on events only. The neighbor is dispatched after the cut and must be read done before the link returns.
func (c fleetCut) play(ctx context.Context, rec journeys.Recorder, rt *runtime) error {
	if err := fleetWorkReady(ctx, rt); err != nil {
		return err
	}
	away, neighbor := cutLink(), fleetWorkHosts()[1]
	var step string
	if c.effect {
		if err := fleetCutStart(ctx, rt, away.worker); err != nil {
			return err
		}
		dispatched, err := rec.Await(ctx, fleetCutIs(journeys.Tool, fleetDispatch, "end", away.worker))
		if err != nil {
			return err
		}
		if dispatched.Outcome != "ok" || len(dispatched.Data) == 0 {
			return errors.New("worker dispatch failed before the effect")
		}
		step = string(dispatched.Data)
		if _, err = rec.Await(ctx, fleetCutIs(journeys.Command, fleetCutEffect, "end", away.worker)); err != nil {
			return err
		}
	}
	if err := away.around(ctx, rt, rec, away.cut, away.disrupt); err != nil {
		return err
	}
	if !c.effect {
		if err := fleetCutStart(ctx, rt, away.worker); err != nil {
			return err
		}
		if _, err := rec.Await(ctx, fleetCutIs(journeys.Tool, fleetDispatch, "start", away.worker)); err != nil {
			return err
		}
	}
	if c.hold {
		if err := fleetCutCall(rec, fleetCutHold, func() error {
			_, err := rt.client.Steps.Hold(ctx, connect.NewRequest(&v1.StepsHoldRequest{Id: step}))
			return err
		}); err != nil {
			return err
		}
	}
	if err := fleetCutStart(ctx, rt, neighbor); err != nil {
		return err
	}
	if err := fleetCutAwaitSettled(ctx, rec, neighbor); err != nil {
		return err
	}
	if c.effect {
		rec.Emit(journeys.Event{Source: "owner", Kind: journeys.Barrier, Name: fleetCutRelease, Phase: "release"})
		if _, err := rec.Await(ctx, fleetCutPartTurn("end", away.worker)); err != nil {
			return err
		}
	}
	if err := away.around(ctx, rt, rec, away.mend, away.restore); err != nil {
		return err
	}
	if c.hold {
		if err := fleetCutLift(ctx, rec, rt, step); err != nil {
			return err
		}
	}
	if err := fleetCutAwaitSettled(ctx, rec, away.worker); err != nil {
		return err
	}
	if err := fleetCutQuiet(ctx, rec); err != nil {
		return err
	}
	return fleetCutRead(rec)
}

// fleetCutStart starts the Director that authorizes the part on host.
func fleetCutStart(ctx context.Context, rt *runtime, host string) error {
	_, err := rt.client.Control.Start(ctx, connect.NewRequest(&v1.StartRequest{
		Id: fleetCutDirectors()[host], Dir: rt.Repo, Harness: "claude", Model: "fixture-claude",
		Prompt: fleetCutAsk + host,
	}))
	return err
}

// fleetCutLift reads the held step once the controller has recorded the return the worker made while it was away, so
// the hold is read with the step's work already done. It then lifts the hold with the owner's nudge.
func fleetCutLift(ctx context.Context, rec journeys.Recorder, rt *runtime, step string) error {
	if err := fleetCutReturned(ctx, rt, step); err != nil {
		return err
	}
	// The public Steps service has no status read, so this one goes to the session socket the CLI uses.
	steps := enginev1connect.NewStepsClient(cli.SessionHTTPClient(rt.Socket()), cli.SessionBaseURL)
	res, err := steps.StepStatus(ctx, connect.NewRequest(&enginev1.StepStatusRequest{Id: step}))
	if err != nil {
		return err
	}
	state := res.Msg.GetStep().GetEnd()
	switch {
	case state != "":
	case res.Msg.GetStep().GetHeld():
		state = "held"
	default:
		state = "running"
	}
	rec.Emit(journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: fleetCutHeld, Phase: "end",
		Outcome: state})
	return fleetCutCall(rec, fleetCutNudge, func() error {
		_, nudgeErr := rt.client.Steps.Nudge(ctx, connect.NewRequest(&v1.StepsNudgeRequest{Id: step, Text: fleetCutGo}))
		return nudgeErr
	})
}

// fleetCutReturned waits until the controller's record of the step's session holds the return and the turn's end.
func fleetCutReturned(ctx context.Context, rt *runtime, step string) (err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := rt.client.Sessions.WatchConversation(ctx, connect.NewRequest(
		&v1.SessionsWatchConversationRequest{Id: step, Limit: partitionLimit}))
	if err != nil {
		return fmt.Errorf("watch the interrupted step: %w", err)
	}
	defer func() { err = errors.Join(err, stream.Close()) }()
	replied, state := false, ""
	for stream.Receive() {
		msg := stream.Msg()
		replied = replied || slices.ContainsFunc(msg.GetItems(), func(it *v1.ConversationItem) bool {
			return it.GetKind() == partitionReply
		})
		if s := msg.GetState(); s != nil {
			state = s.GetSession().GetState()
		}
		if replied && state == partitionSettled {
			return nil
		}
	}
	return fmt.Errorf("the watch ended before the step's return: %w", stream.Err())
}

func fleetCutCall(rec journeys.Recorder, name string, call func() error) error {
	e := journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: name, Phase: "start"}
	e.Cause, e.Phase, e.Outcome = rec.Emit(e).ID, "end", "ok"
	err := call()
	if err != nil {
		e.Outcome = connect.CodeOf(err).String()
	}
	rec.Emit(e)
	return err
}

func fleetCutAwaitSettled(ctx context.Context, rec journeys.Recorder, host string) error {
	settled, err := rec.Await(ctx, fleetCutIs(journeys.Tool, fleetCutSettled, "end", host))
	if err == nil && settled.Outcome != "ok" {
		err = fmt.Errorf("the Director could not settle the part on %s", host)
	}
	return err
}

// fleetCutRead records what each host's own file holds. A host with no file has written nothing.
func fleetCutRead(rec journeys.Recorder) error {
	for host, home := range fleetCutHomes() {
		data, err := os.ReadFile(filepath.Join(home, fleetCutFile))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		rec.Emit(journeys.Event{Source: "observer", Kind: journeys.Command, Name: fleetCutLines, Phase: "end",
			Host: host, Data: data})
	}
	return nil
}

func fleetCutIs(kind journeys.Kind, name, phase, host string) func(journeys.Event) bool {
	return func(e journeys.Event) bool {
		return e.Kind == kind && e.Name == name && e.Phase == phase && e.Host == host
	}
}

// fleetCutPartTurn matches a turn of the part's process on host.
func fleetCutPartTurn(phase, host string) func(journeys.Event) bool {
	return func(e journeys.Event) bool {
		return fleetCutIs(journeys.Prompt, "turn", phase, host)(e) && e.Role == fleetWorkAgent
	}
}

// fleetCutQuiet waits until each Director's turn that settled its part has ended, a closure judgment begun after both
// has ended and no model exchange is open, so cleanup cuts no model call short.
func fleetCutQuiet(ctx context.Context, rec journeys.Recorder) error {
	waiting, after, open := map[string]bool{}, map[string]bool{}, map[string]bool{}
	settled, closed := 0, false
	_, err := rec.Await(ctx, func(e journeys.Event) bool {
		if e.Name == fleetCutSettled {
			settled++
			waiting[e.Attempt] = true
		}
		if e.Source != "peer" || e.Kind != journeys.Prompt {
			return false
		}
		if e.Phase == "start" {
			open[e.ID] = true
			after[e.ID] = settled == len(fleetWorkHosts()) && len(waiting) == 0 && e.Role == "closure"
			return false
		}
		delete(open, e.Cause)
		closed = closed || after[e.Cause]
		if e.Name == "turn" && e.Role == "director" {
			delete(waiting, e.Attempt)
		}
		return closed && len(open) == 0
	})
	return err
}
