package suite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/cli"
	fleetpb "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/roles"
)

// The events fleet-work's actors emit and its verdict reads. Only peers on a
// worker report holds and work; only the owner releases the barrier.
//
//   - fleetDispatch, fleetDependent: Tool end from the Director's peer
//     (Role director) after a scoped tool call with an explicit Host. Data is
//     the id the tool returned.
//   - fleetStart hold: Barrier from the dispatched execution. Host is the host
//     name read inside it, Data its caller id and Attempt its process.
//   - fleetStart release: Barrier from the owner once both holds are recorded.
//   - fleetWorkDone end: Command whose Cause is the hold and Data the output.
//   - fleetDependentWork start and end: Command from the dependent execution.
//     Start is shaped like a hold; end carries the input it consumed, the
//     worker-a and worker-b outputs joined by a newline.
//   - fleetWorkSettled: the Director's own reading of the dependent step's end,
//     ok once it ended done. Only the owner waits on it; the verdict does not.
const (
	fleetStart         = "fleet-start"
	fleetDispatch      = "dispatch"
	fleetDependent     = "dispatch-dependent"
	fleetWorkDone      = "work"
	fleetDependentWork = "dependent"
	fleetWorkSettled   = "fleet-settled"
)

// The private world's names for this case. The Director is a real session the
// owner starts; each part is a step it starts on a named worker through
// step_start. The steps run Codex, whose final answer is the structured
// return, so a scripted reply can end a step done through production judging.
const (
	fleetWorkDirector = "f1ee7f1ee7f1ee7f1ee7f1ee7f1ee7f1"
	fleetWorkAgent    = "fleet-worker"
	fleetWorkResults  = "/work/fleet-work"
	fleetWorkAsk      = "Run a fleet part on worker-a and on worker-b at once, then combine both results on worker-a."
	fleetWorkPart     = "fleet part: write this host's name to the shared results."
	fleetWorkCombine  = "fleet combine: read both hosts' results."
	fleetWorkSchema   = `{"type":"object","properties":{"status":{"type":"string"}},"required":["status"]}`
	fleetWorkReturn   = `{"status":"done"}`
)

// fleetWorkHosts() are the workers StartFleet joins, sorted. The combined input
// lists their outputs in this order.
func fleetWorkHosts() []string { return []string{"worker-a", "worker-b"} }

// fleetWork has a registered Director dispatch simultaneous work to worker-a
// and worker-b, holds both on a real barrier, then dispatches work that needs
// both results.
func fleetWork() journeys.Scenario {
	rt := &runtime{nativeStepRole: fleetWorkAgent}
	director := new(fleetWorkDirectorTurns)
	return journeys.Scenario{
		Name:   "fleet-work",
		Groups: []string{"fleet"},
		Required: []string{
			"director-dispatch",
			"remote-placement",
			"overlap",
			"completion",
			"prerequisite",
		},
		Setup: func(ctx context.Context, rec journeys.Recorder) error {
			if err := rt.startFleet(ctx, rec, func(ctx context.Context, t *turn) (string, error) {
				switch {
				case t.Caller == fleetWorkDirector:
					return director.turn(rec, rt.Repo, t)
				case strings.Contains(t.Prompt, fleetWorkPart):
					return fleetWorkPartTurn(ctx, rec, t)
				case strings.Contains(t.Prompt, fleetWorkCombine):
					return fleetWorkCombineTurn(rec, t)
				}
				return "", errors.New("unexpected fleet-work turn")
			}); err != nil {
				return err
			}
			return fleetWorkPrepare()
		},
		Actor: func(ctx context.Context, rec journeys.Recorder) error {
			return fleetWorkOwner(ctx, rec, rt)
		},
		Verdict: fleetWorkChecks,
		Cleanup: rt.close,
	}
}

// fleetWorkPrepare gives the controller the step role the Director names and
// the shared directory the parts write to. The role file is the controller's
// own configuration, read on each launch; no product state is written.
func fleetWorkPrepare() error {
	if err := os.Mkdir(fleetWorkResults, 0o700); err != nil {
		return err
	}
	// The daemon's environment names only HOME of the variables roles.Path reads.
	path, err := roles.Path(func(key string) string {
		if key == "HOME" {
			return os.Getenv(key)
		}
		return ""
	})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(f, "[%s]\nharness = %q\nmodel = %q\n", fleetWorkAgent, roles.HarnessCodex, "fixture-codex")
	return errors.Join(err, f.Close())
}

// fleetWorkOwner waits for both members through the product, starts the
// Director, releases the barrier once both parts hold, and returns once the
// Director has read the dependent step's end and the world is quiet.
func fleetWorkOwner(ctx context.Context, rec journeys.Recorder, rt *runtime) error {
	if err := fleetWorkReady(ctx, rt); err != nil {
		return err
	}
	if _, err := rt.client.Control.Start(ctx, connect.NewRequest(&v1.StartRequest{
		Id: fleetWorkDirector, Dir: rt.Repo, Harness: "claude", Model: "fixture-claude", Prompt: fleetWorkAsk,
	})); err != nil {
		return err
	}
	held := 0
	stopped, err := rec.Await(ctx, func(e journeys.Event) bool {
		if e.Kind == journeys.Barrier && e.Name == fleetStart && e.Phase == "hold" {
			held++
		}
		return held == len(fleetWorkHosts()) || e.Name == fleetWorkSettled
	})
	if err != nil {
		return err
	}
	if stopped.Name == fleetWorkSettled {
		return errors.New("fleet-work: the Director stopped before both parts held")
	}
	rec.Emit(journeys.Event{Source: "owner", Kind: journeys.Barrier, Name: fleetStart, Phase: "release"})
	settled, err := rec.Await(ctx, func(e journeys.Event) bool { return e.Name == fleetWorkSettled })
	if err != nil {
		return err
	}
	if settled.Outcome != "ok" {
		return errors.New("fleet-work: the Director could not complete the dependent work")
	}
	return fleetWorkQuiet(ctx, rec, settled.Attempt)
}

// fleetWorkReady waits through the product for both workers to answer.
func fleetWorkReady(ctx context.Context, rt *runtime) error {
	hosts := fleetv1connect.NewHostsClient(cli.SessionHTTPClient(rt.Socket()), cli.SessionBaseURL)
	for _, host := range fleetWorkHosts() {
		work := &fleetpb.Work{Kind: &fleetpb.Work_CheckFolder{CheckFolder: &fleetpb.CheckFolder{Dir: "/work/" + host}}}
		res, err := hosts.Call(ctx, connect.NewRequest(&fleetpb.HostsCallRequest{Host: host, Work: work}))
		if err != nil {
			return err
		}
		if !res.Msg.GetResult().GetOk() {
			return fmt.Errorf("%s did not answer", host)
		}
	}
	return nil
}

// fleetWorkQuiet waits until the Director's turn after settling has ended, a
// closure judgment that started after it has ended and no peer exchange is
// open, so cleanup cuts no model call short.
func fleetWorkQuiet(ctx context.Context, rec journeys.Recorder, director string) error {
	var settled, last, closed bool
	open, after := map[string]bool{}, map[string]bool{}
	_, err := rec.Await(ctx, func(e journeys.Event) bool {
		if e.Name == fleetWorkSettled {
			settled = true
		}
		if e.Source != "peer" || e.Kind != journeys.Prompt {
			return false
		}
		if e.Phase == "start" {
			open[e.ID] = true
			after[e.ID] = last && e.Role == "closure"
			return false
		}
		delete(open, e.Cause)
		closed = closed || after[e.Cause]
		last = last || (settled && e.Attempt == director && e.Name == "turn")
		return closed && len(open) == 0
	})
	return err
}

// fleetWorkDirectorTurns is the scripted Director. Its first turn starts one
// part on each worker. Each later turn, woken by a step's end, reads the steps
// through step_status and starts the dependent step once both parts are done.
type fleetWorkDirectorTurns struct {
	mu        sync.Mutex
	parts     []string
	dependent string
	settled   bool
}

func (d *fleetWorkDirectorTurns) turn(rec journeys.Recorder, repo string, t *turn) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	text, err := d.decide(rec, repo, t)
	if err != nil {
		rec.Emit(journeys.Event{Source: "peer", Kind: journeys.Tool, Name: fleetWorkSettled, Phase: "end",
			Outcome: "failed", Role: "director", Attempt: t.Attempt})
	}
	return text, err
}

func (d *fleetWorkDirectorTurns) decide(rec journeys.Recorder, repo string, t *turn) (string, error) {
	if d.parts == nil {
		if !strings.Contains(t.Prompt, fleetWorkAsk) {
			return "", errors.New("director turn before the owner's request")
		}
		for _, host := range fleetWorkHosts() {
			id, err := fleetWorkDispatch(rec, repo, t, fleetDispatch, host, fleetWorkPart, "")
			if err != nil {
				return "", err
			}
			d.parts = append(d.parts, id)
		}
		return "Both parts are running.", nil
	}
	if d.dependent == "" {
		for _, id := range d.parts {
			if done, err := fleetWorkStepDone(t, id); err != nil || !done {
				return "Waiting for both parts.", err
			}
		}
		id, err := fleetWorkDispatch(rec, repo, t, fleetDependent, fleetWorkHosts()[0], fleetWorkCombine, "")
		d.dependent = id
		return "Combining both results.", err
	}
	if !d.settled {
		if done, err := fleetWorkStepDone(t, d.dependent); err != nil || !done {
			return "Waiting for the combination.", err
		}
		d.settled = true
		rec.Emit(journeys.Event{Source: "peer", Kind: journeys.Tool, Name: fleetWorkSettled, Phase: "end",
			Outcome: "ok", Role: "director", Attempt: t.Attempt})
	}
	return "The combined result is ready.", nil
}

// fleetWorkDispatch starts a read-only step on host through the Director's
// scoped step_start tool and records the id it returned. A non-empty label is
// the Change label the step carries.
func fleetWorkDispatch(rec journeys.Recorder, repo string, t *turn, name, host, prompt, label string) (string, error) {
	start := map[string]any{
		"agent": fleetWorkAgent, "prompt": prompt, "workspace": repo, "readOnly": true, "host": host,
		"schema": json.RawMessage(fleetWorkSchema),
	}
	if label != "" {
		start["epic"] = label
	}
	input, err := json.Marshal(start)
	if err != nil {
		return "", err
	}
	e := journeys.Event{
		Source: "peer", Kind: journeys.Tool, Name: name, Phase: "start",
		Role: "director", Attempt: t.Attempt, Host: host,
	}
	e.Cause, e.Phase, e.Outcome = rec.Emit(e).ID, "end", "failed"
	out, err := t.call(input, "/bin/orrery", "tool", "step_start")
	var started struct {
		ID string `json:"id"`
	}
	if err == nil {
		err = json.Unmarshal(out, &started)
	}
	if err == nil && started.ID == "" {
		err = errors.New("step_start returned no step id")
	}
	if err == nil {
		e.Outcome, e.Data = "ok", []byte(started.ID)
	}
	rec.Emit(e)
	return started.ID, err
}

// fleetWorkStepDone reads a step's end through step_status. A step still
// running is not done; one that ended other than done fails the Director.
func fleetWorkStepDone(t *turn, id string) (bool, error) {
	input, err := json.Marshal(map[string]string{"id": id})
	if err != nil {
		return false, err
	}
	out, err := t.call(input, "/bin/orrery", "tool", "step_status")
	if err != nil {
		return false, err
	}
	var step struct {
		End string `json:"end"`
	}
	if err := json.Unmarshal(out, &step); err != nil {
		return false, err
	}
	switch step.End {
	case "", "running":
		return false, nil
	case "done":
		return true, nil
	}
	return false, fmt.Errorf("step ended %s", step.End)
}

// fleetWorkPartTurn runs in a part step's process on its worker. It holds
// until the owner releases both parts, then writes its host name to the shared
// results with a real command on that node.
func fleetWorkPartTurn(ctx context.Context, rec journeys.Recorder, t *turn) (string, error) {
	host, err := fleetWorkHost(t)
	if err != nil {
		return "", err
	}
	hold := rec.Emit(journeys.Event{Source: "peer", Kind: journeys.Barrier, Name: fleetStart, Phase: "hold",
		Attempt: t.Attempt, Host: host, Data: []byte(t.Caller)})
	if _, err = rec.Await(ctx, func(e journeys.Event) bool {
		return e.Kind == journeys.Barrier && e.Name == fleetStart && e.Phase == "release"
	}); err != nil {
		return "", err
	}
	out, err := t.call([]byte(host+"\n"), "tee", filepath.Join(fleetWorkResults, host))
	rec.Emit(fleetWorkEnd(hold.ID, fleetWorkDone, out, err))
	return fleetWorkReturn, err
}

// fleetWorkCombineTurn runs in the dependent step's process and reads what
// both parts wrote.
func fleetWorkCombineTurn(rec journeys.Recorder, t *turn) (string, error) {
	host, err := fleetWorkHost(t)
	if err != nil {
		return "", err
	}
	start := rec.Emit(journeys.Event{Source: "peer", Kind: journeys.Command, Name: fleetDependentWork,
		Phase: "start", Attempt: t.Attempt, Host: host, Data: []byte(t.Caller)})
	argv := []string{"cat"}
	for _, part := range fleetWorkHosts() {
		argv = append(argv, filepath.Join(fleetWorkResults, part))
	}
	out, err := t.run(argv...)
	rec.Emit(fleetWorkEnd(start.ID, fleetDependentWork, out, err))
	return fleetWorkReturn, err
}

// fleetWorkHost reads the host name of the node the step's process runs on.
func fleetWorkHost(t *turn) (string, error) {
	out, err := t.run("cat", "/proc/sys/kernel/hostname")
	host := strings.TrimSpace(string(out))
	if err == nil && host == "" {
		err = errors.New("empty host name")
	}
	return host, err
}

func fleetWorkEnd(cause, name string, out []byte, err error) journeys.Event {
	e := journeys.Event{Source: "peer", Kind: journeys.Command, Name: name, Phase: "end", Cause: cause,
		Outcome: "ok", Data: []byte(strings.TrimSpace(string(out)))}
	if err != nil {
		e.Outcome = "failed"
	}
	return e
}

func fleetWorkChecks(events []journeys.Event) []journeys.Check {
	var parts, dependent, holds, releases, works, starts, ends []int
	directed := true
	director := map[string]bool{}
	for i, e := range events {
		switch {
		case e.Kind == journeys.Tool && e.Phase == "end" && (e.Name == fleetDispatch || e.Name == fleetDependent):
			directed = directed && e.Source == "peer" && e.Role == "director" && e.Outcome == "ok" && len(e.Data) > 0
			director[e.Attempt] = true
			if e.Name == fleetDispatch {
				parts = append(parts, i)
			} else {
				dependent = append(dependent, i)
			}
		case e.Kind == journeys.Barrier && e.Name == fleetStart && e.Phase == "hold":
			holds = append(holds, i)
		case e.Kind == journeys.Barrier && e.Name == fleetStart && e.Phase == "release":
			releases = append(releases, i)
		case e.Kind == journeys.Command && e.Name == fleetWorkDone && e.Phase == "end":
			works = append(works, i)
		case e.Kind == journeys.Command && e.Name == fleetDependentWork && e.Phase == "start":
			starts = append(starts, i)
		case e.Kind == journeys.Command && e.Name == fleetDependentWork && e.Phase == "end":
			ends = append(ends, i)
		}
	}
	matching := func(among []int, match func(journeys.Event) bool) []journeys.Event {
		var out []journeys.Event
		for _, i := range among {
			if match(events[i]) {
				out = append(out, events[i])
			}
		}
		return out
	}

	// The Director asked for each worker once and for the dependent work on a
	// worker, and each request returned its own id.
	requested := make([]string, 0, len(parts))
	ids := map[string]bool{}
	for _, i := range slices.Concat(parts, dependent) {
		requested = append(requested, events[i].Host)
		ids[string(events[i].Data)] = true
	}
	slices.Sort(requested[:len(parts)])
	dispatched := directed && len(dependent) == 1 && slices.Equal(requested[:len(parts)], fleetWorkHosts()) &&
		slices.Contains(fleetWorkHosts(), requested[len(requested)-1]) && len(ids) == len(requested)

	// Each request ran exactly once, as a process other than the Director's,
	// on the node it named.
	placed := len(parts) == len(fleetWorkHosts()) && len(holds) == len(parts) && len(dependent) == 1 &&
		len(starts) == 1
	for _, pair := range [][2][]int{{parts, holds}, {dependent, starts}} {
		for _, d := range pair[0] {
			want := events[d]
			ran := matching(pair[1], func(e journeys.Event) bool { return string(e.Data) == string(want.Data) })
			placed = placed && len(ran) == 1 && ran[0].Source == "peer" && ran[0].Host == want.Host &&
				slices.Contains(fleetWorkHosts(), ran[0].Host) && ran[0].Attempt != "" && !director[ran[0].Attempt]
		}
	}

	// Both parts held in distinct processes before the one owner release, and
	// neither finished before it.
	overlap := len(releases) == 1 && events[releases[0]].Source == "owner" && len(holds) == len(fleetWorkHosts())
	processes := map[string]bool{}
	for _, h := range holds {
		e := events[h]
		overlap = overlap && len(releases) == 1 && h < releases[0] && e.Source == "peer" && e.Attempt != "" &&
			!processes[e.Attempt]
		processes[e.Attempt] = true
	}
	for _, w := range works {
		overlap = overlap && len(releases) == 1 && w > releases[0]
	}

	// Each held part produced exactly one result: its own host name.
	completed := len(holds) == len(fleetWorkHosts()) && len(works) == len(holds)
	for _, h := range holds {
		hold := events[h]
		done := matching(works, func(e journeys.Event) bool { return e.Cause == hold.ID })
		completed = completed && len(done) == 1 && done[0].Outcome == "ok" && string(done[0].Data) == hold.Host
	}

	// The dependent work was requested and began only after both results
	// existed, and consumed exactly those results.
	prerequisite := len(dependent) == 1 && len(starts) == 1 && len(ends) == 1 && len(works) == len(fleetWorkHosts())
	if prerequisite {
		first := min(dependent[0], starts[0])
		for _, w := range works {
			prerequisite = prerequisite && w < first && events[w].Outcome == "ok"
		}
		end := events[ends[0]]
		prerequisite = prerequisite && end.Cause == events[starts[0]].ID && end.Outcome == "ok" &&
			string(end.Data) == strings.Join(fleetWorkHosts(), "\n")
	}

	return []journeys.Check{
		{Name: "director-dispatch", Pass: dispatched},
		{Name: "remote-placement", Pass: placed},
		{Name: "overlap", Pass: overlap},
		{Name: "completion", Pass: completed},
		{Name: "prerequisite", Pass: prerequisite},
	}
}
