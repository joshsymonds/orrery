package suite

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fleetpb "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/owner"
	"github.com/joshsymonds/orrery/internal/journeys/project"
)

// The R8 remote-only case. A Change on the controller records placement: remote-only, so every command its steps run
// must leave the requesting host (docs/contract.md, Remote-only verification). worker-a is the only remote capacity.
// Its link is cut, and then a step of the Change submits one command through command_start. The broker holds the
// command awaiting capacity and wakes the Warden, whose warden_board shows it waiting. Nothing runs on the controller.
// The link is restored, the command runs once on worker-a, and its accounting names one attempt there.
//
// The route is the product's own: a real Director session commits the project and proposes its one-Change Plan, the
// registered owner begins it, and the Director records the owner's restriction as the placement-remote-only note on
// the executing Change (stepmcp/stage_guide.md) and starts one writable step of it through step_start. Every tool is
// called from inside the session's own process through t.call. No product state is written by the test.
//
// The verdict also checks the Director's session metadata and rejects a separate closure judgment.
//
//	source    kind      name                 phase       meaning
//	fleet     Recovery  partition, restore   start, end  worker-a's link dropped and reopened; Host the
//	                                                     worker
//	peer      Tool      remote-submit        end         the step's command_start answered: Role step,
//	                                                     Attempt its process, Host the name read inside
//	                                                     it, Data the command id, Outcome ok
//	peer      Tool      remote-board         end         the woken Warden's warden_board read: Role
//	                                                     warden, Attempt its process, Data the command
//	                                                     id it lists, Outcome that wait's reason
//	observer  Command   remote-effects-away  end         the shared effects file read before the restore;
//	                                                     Data its content
//	peer      Tool      remote-wait          end         the step's command_wait answered: Data the id,
//	                                                     Outcome state:exit
//	peer      Tool      remote-attempt       end         one attempt of the step's command_result
//	                                                     accounting, read after the wait: Cause the
//	                                                     wait, Host its machine, Data its attempt id,
//	                                                     Outcome its FleetOutcome
//	observer  Command   remote-effects       end         the effects file read once at the end; Data its
//	                                                     content
const (
	remoteName   = "fleet-remote-only"
	remoteWorker = "worker-a"
	remoteOrigin = "controller"
	remoteCut    = "partition"
	remoteMend   = "restore"

	remoteSubmit  = "remote-submit"
	remoteBoard   = "remote-board"
	remoteAway    = "remote-effects-away"
	remoteWait    = "remote-wait"
	remoteAttempt = "remote-attempt"
	remoteEffects = "remote-effects"

	remoteStepRole   = "step"
	remoteWardenRole = "warden"
	// remoteDone is command_wait's state and exit for a command that exited 0.
	remoteDone = "exited:0"
)

func remoteRequired() []string {
	return []string{
		"capacity-withdrawn", "submitted", "waited-for-capacity", "no-local-fallback", "held-until-restored",
		"completed-once", "effect-once", "grant-accounted", metadataCheck, "contract-closure",
	}
}

// The private world's pieces for this case. The controller's own configuration, written before orreryd starts, is
// the role file (Wardens, step and a held Codex planner), the classes file (worker-a reachable from the controller)
// and the machine pool file (the gate pool a command run needs). The project's runner is committed by the Director
// itself. It is the world's stand-in for ssh: it enters the user and UTS namespaces of the member node the broker
// placed the run on, named by REMOTE_WORKER, and runs the command there. The effects file is the one place the command
// writes, the host name it ran on, and is empty until it runs.
const (
	remoteDirector     = "e3307e3307e3307e3307e3307e3307e3"
	remoteEffectsFile  = "/work/remote-effects"
	remoteClassesFile  = "/work/home/.config/orrery/classes.toml"
	remotePoolsFile    = "/work/home/.config/orrery/pools.toml"
	remoteDesignTitle  = "Greeting says hello"
	remoteProposal     = "Review the proposed agreement and plan."
	remoteNoted        = "Noted."
	remoteStepAsk      = "remote-only check: write this machine's name to the effects file through command_start."
	remoteFleetWarden  = "You are the fleet warden"
	remoteHostWarden   = "You are the warden of host "
	remotePlacementID  = "placement-remote-only"
	remoteLimit        = 60
	remotePlacementWhy = "Owner: verify this Change only away from the requesting host; run none of its commands " +
		"on the controller."
)

const remoteRoles = wardenRoles + `[planner]
harness="codex"
model="fixture-codex"
[implementer]
harness="claude"
model="fixture-implementer"
writer_guide="Write a greeting."
[verifier]
harness="claude"
model="fixture-verifier"
[reviewer]
harness="claude"
model="fixture-reviewer"
[judge]
harness="claude"
model="fixture-judge"
[integrator]
harness="claude"
model="fixture-integrator"
` + "[" + remoteStepRole + "]\nharness = \"claude\"\nmodel = \"fixture-claude\"\n"

const remoteClasses = `[[classes]]
name = "remote"
address = "{name}"
reach = ["controller"]
hosts = ["worker-a"]
`

const remotePools = `[pools.gate]
host = "controller"
cap = 1
members = ["slot-a"]
wake = ["/bin/bash", "-c", "exit 0"]
wake_limit = 10
status = ["/bin/bash", "-c", "exit 0"]
status_limit = 10
admit = ["/bin/bash", "-c", "exit 0"]
admit_limit = 10
`

// remoteRunner is the project's runner to the remote class, appended to the greeting project's file. The broker sets
// REMOTE_WORKER to the placed member's address, which is its name; the runner finds that member's node process and
// runs the command in its user and UTS namespaces, so the command reads the member's host name.
const remoteRunner = `
[[release.runners]]
name = "remote"
argv = ["/bin/bash", "-c", '''
set -euo pipefail
node=$(pgrep -n -f "^/bin/orrery -L ${REMOTE_WORKER} node ") || { echo "no node of ${REMOTE_WORKER}" >&2; exit 1; }
exec nsenter --target "$node" --user --uts --preserve-credentials -- "$@"
''', "remote"]
note = "Runs the command on the member REMOTE_WORKER names, inside that member node's namespaces."
machines = ["remote"]
machine_env = "REMOTE_WORKER"
`

func remoteCase() journeys.Scenario {
	rt := &runtime{nativeStepRole: "planner"}
	run := &remoteRun{rt: rt}
	return withIntervals(journeys.Scenario{
		Name: remoteName, Sad: true, Groups: []string{"fleet"}, Required: remoteRequired(),
		Setup: func(ctx context.Context, rec journeys.Recorder) error {
			if err := remoteConfigure(); err != nil {
				return err
			}
			return rt.startFleet(ctx, rec, run.play)
		},
		Actor:   func(ctx context.Context, rec journeys.Recorder) error { return run.act(ctx, rec) },
		Verdict: remoteChecks,
		Cleanup: rt.close,
	}, remoteSpans()...)
}

// remoteSpans reports the command's wait from its submission until command_wait answered, and the recovery from the
// restore's start until that answer.
func remoteSpans() []interval {
	submitted := partitionIs("peer", journeys.Tool, remoteSubmit, "end")
	restoring := partitionIs(partitionSource, journeys.Recovery, remoteMend, "start")
	answered := partitionIs("peer", journeys.Tool, remoteWait, "end")
	return []interval{
		{stage: stageQueue, from: submitted, to: answered},
		{stage: stageRecovery, from: restoring, to: answered},
	}
}

// remoteConfigure writes the controller's configuration and the empty effects file. Each must not exist yet.
func remoteConfigure() error {
	for _, file := range []struct{ path, content string }{
		{roleFile, remoteRoles},
		{remoteClassesFile, remoteClasses},
		{remotePoolsFile, remotePools},
		{remoteEffectsFile, ""},
	} {
		if err := os.MkdirAll(filepath.Dir(file.path), 0o700); err != nil {
			return err
		}
		f, err := os.OpenFile(file.path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		_, err = f.WriteString(file.content)
		if err := errors.Join(err, f.Close()); err != nil {
			return err
		}
	}
	return nil
}

// remoteRun is the case's scripted peers. The Director's turns are serial; the Wardens' may overlap them.
type remoteRun struct {
	rt       *runtime
	mu       sync.Mutex
	proposed bool
	started  bool
}

func (r *remoteRun) play(ctx context.Context, t *turn) (string, error) {
	switch {
	case t.role == "planner" && strings.Contains(t.Prompt, "You are the planner for one Change."):
		// Hold the unrelated planning turn at its model boundary while the step runs.
		t.Hold = true
		return "", nil
	case t.Caller == remoteDirector:
		return r.director(ctx, t)
	case strings.Contains(t.Prompt, remoteFleetWarden):
		return r.fleetWarden(ctx, t)
	case strings.Contains(t.Prompt, remoteHostWarden):
		return remoteHostWait(t)
	case strings.Contains(t.Prompt, remoteStepAsk):
		return remoteStep(t)
	}
	return "", fmt.Errorf("%s: unexpected %s turn", remoteName, t.role)
}

// director is the scripted Director. Its first turn commits the greeting project with the remote runner and proposes
// the one-Change Plan. When the owner has begun it, the Director records the owner's remote-only restriction on the
// executing Change and starts one writable step of that Change.
func (r *remoteRun) director(ctx context.Context, t *turn) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch {
	case r.proposed && !r.started && strings.Contains(t.Prompt, remotePlacementWhy):
		r.started = true
		return "The Change runs remote-only; its step is checking it.", r.restrict(t)
	case !r.proposed && strings.Contains(t.Prompt, director.Prompt):
		r.proposed = true
		if err := remoteCommit(t, r.rt.Repo); err != nil {
			return "", err
		}
		if err := director.Propose(ctx, t.call, r.rt.Repo, remoteOrigin, time.Now()); err != nil {
			return "", err
		}
		return remoteProposal, nil
	case r.started && routeWake.MatchString(t.Prompt):
		return remoteNoted, nil
	}
	return "", errors.New("unexpected remote Director turn")
}

// remoteCommit writes the greeting project and its runner to the checkout at repo and publishes it to origin's main.
func remoteCommit(t *turn, repo string) error {
	files := project.Files()
	files[".orrery/project.toml"] += remoteRunner
	for _, name := range slices.Sorted(maps.Keys(files)) {
		path := filepath.Join(repo, name)
		if _, err := t.call([]byte(files[name]),
			"/bin/bash", "-c", `mkdir -p -- "$(dirname -- "$1")" && cat >"$1"`, "write", path); err != nil {
			return fmt.Errorf("write %s: %w", name, err)
		}
		if strings.HasPrefix(files[name], "#!") {
			if _, err := t.run("chmod", "+x", path); err != nil {
				return fmt.Errorf("mark %s executable: %w", name, err)
			}
		}
	}
	for _, argv := range [][]string{
		{"git", "-C", repo, "add", "-A"},
		{"git", "-C", repo, "commit", "-q", "-m", "Add the greeting project and its remote runner"},
		{"git", "-C", repo, "push", "-q", "origin", "main"},
	} {
		if _, err := t.run(argv...); err != nil {
			return fmt.Errorf("%s: %w", strings.Join(argv[3:], " "), err)
		}
	}
	return nil
}

// restrict records the remote-only note on the executing Change and starts its step.
func (r *remoteRun) restrict(t *turn) error {
	note, err := json.Marshal(map[string]string{
		"changeId": director.ChangeID, "id": remotePlacementID, "text": remotePlacementWhy,
	})
	if err != nil {
		return err
	}
	if _, err = t.call(note, "/bin/orrery", "tool", "change_answer"); err != nil {
		return fmt.Errorf("record %s: %w", remotePlacementID, err)
	}
	workspace := "/work/home/remote-check"
	if _, err := t.run("git", "-C", r.rt.Repo, "worktree", "add", "--detach", workspace, "HEAD"); err != nil {
		return err
	}
	start, err := json.Marshal(map[string]any{
		"agent":     remoteStepRole,
		"prompt":    remoteStepAsk,
		"workspace": workspace,
		"epic":      director.ChangeID,
		"schema": json.RawMessage(
			`{"type":"object","properties":{"status":{"type":"string"},"commit":{"type":"string"}},"required":["status","commit"]}`,
		),
		"ownedPaths": []string{"remote-check.txt"},
	})
	if err != nil {
		return err
	}
	if _, err = t.call(start, "/bin/orrery", "tool", "step_start"); err != nil {
		return fmt.Errorf("start the Change's step: %w", err)
	}
	return nil
}

// remoteStep runs in the Change's step process. It submits one command, blocks on its end, then reads its accounting.
func remoteStep(t *turn) (string, error) {
	cwd, err := t.run("pwd")
	if err != nil {
		return "", err
	}
	input, err := json.Marshal(map[string]any{
		"argv":  []string{"/bin/bash", "-c", "cat /proc/sys/kernel/hostname >>" + remoteEffectsFile},
		"dir":   strings.TrimSpace(string(cwd)),
		"limit": remoteLimit,
	})
	if err != nil {
		return "", err
	}
	id, err := remoteSubmitted(t, input)
	if err != nil {
		return "", err
	}
	query, err := json.Marshal(map[string]string{"id": id})
	if err != nil {
		return "", err
	}
	wait, err := remoteWaited(t, query)
	if err != nil {
		return "", err
	}
	out, err := t.call(query, "/bin/orrery", "tool", "command_result")
	if err != nil {
		return "", fmt.Errorf("command_result: %w", err)
	}
	var result enginev1.ReadCommandResponse
	if err = protojson.Unmarshal(bytes.TrimSpace(out), &result); err != nil {
		return "", fmt.Errorf("command_result: %w", err)
	}
	for _, a := range result.GetAccounting().GetAttempts() {
		t.rec.Emit(journeys.Event{
			Source: "peer", Kind: journeys.Tool, Name: remoteAttempt, Phase: "end", Role: t.role, Attempt: t.Attempt,
			Host: a.GetMachine(), Data: []byte(a.GetAttemptId()), Outcome: a.GetOutcome().String(), Cause: wait.ID,
		})
	}
	if _, err := t.run(
		"/bin/bash",
		"-ec",
		"cp /work/remote-effects remote-check.txt && git add remote-check.txt && git commit -qm 'Record the remote check'",
	); err != nil {
		return "", err
	}
	raw, err := t.run("git", "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	t.Structured, err = json.Marshal(map[string]string{"status": "done", "commit": strings.TrimSpace(string(raw))})
	return string(t.Structured), err
}

// remoteSubmitted calls command_start and records its answer. Host is the controller name the step's process read.
func remoteSubmitted(t *turn, input []byte) (string, error) {
	e := journeys.Event{
		Source: "peer", Kind: journeys.Tool, Name: remoteSubmit, Phase: "start", Role: t.role, Attempt: t.Attempt,
		Host: t.Host,
	}
	e.Cause, e.Phase, e.Outcome = t.rec.Emit(e).ID, "end", "failed"
	out, err := t.call(input, "/bin/orrery", "tool", "command_start")
	var started struct {
		ID string `json:"id"`
	}
	if err == nil {
		err = json.Unmarshal(out, &started)
	}
	if err == nil && started.ID == "" {
		err = errors.New("command_start returned no id")
	}
	if err == nil {
		e.Outcome, e.Data = "ok", []byte(started.ID)
	}
	t.rec.Emit(e)
	if err != nil {
		return "", fmt.Errorf("command_start: %w", err)
	}
	return started.ID, nil
}

// remoteWaited blocks on command_wait and records the id and state:exit it answered.
func remoteWaited(t *turn, query []byte) (journeys.Event, error) {
	e := journeys.Event{
		Source: "peer", Kind: journeys.Tool, Name: remoteWait, Phase: "start", Role: t.role, Attempt: t.Attempt,
	}
	e.Cause, e.Phase, e.Outcome = t.rec.Emit(e).ID, "end", "failed"
	out, err := t.call(query, "/bin/orrery", "tool", "command_wait")
	var ended struct {
		ID    string `json:"id"`
		State string `json:"state"`
		Exit  *int64 `json:"exit"`
	}
	if err == nil {
		err = json.Unmarshal(out, &ended)
	}
	if err == nil {
		exit := "none"
		if ended.Exit != nil {
			exit = strconv.FormatInt(*ended.Exit, 10)
		}
		e.Outcome, e.Data = ended.State+":"+exit, []byte(ended.ID)
	}
	e = t.rec.Emit(e)
	if err != nil {
		return e, fmt.Errorf("command_wait: %w", err)
	}
	return e, nil
}

// fleetWarden is the scripted fleet Warden. Its launch is held until the step's submission is answered, so it reads
// the board only once there is a command to look for. The first board read that lists the submitted command is
// recorded with the reason the board gives it. Every turn leaves capacity as it is.
func (r *remoteRun) fleetWarden(ctx context.Context, t *turn) (string, error) {
	submit, err := t.rec.Await(ctx, partitionIs("peer", journeys.Tool, remoteSubmit, "end"))
	if err != nil {
		return "", err
	}
	if submit.Outcome != "ok" {
		return "", errors.New("the step's submission was refused")
	}
	out, err := t.call(nil, "/bin/orrery", "tool", "warden_board")
	if err != nil {
		return "", fmt.Errorf("warden_board: %w", err)
	}
	board, ok := parseBoard(out)
	if !ok {
		return "", errors.New("warden_board printed no board")
	}
	i := slices.IndexFunc(board.GetEntries(), func(e *enginev1.WardenEntry) bool {
		return e.GetRequest() == string(submit.Data)
	})
	if i >= 0 {
		entry := board.GetEntries()[i]
		t.rec.Emit(journeys.Event{
			Source: "peer", Kind: journeys.Tool, Name: remoteBoard, Phase: "end", Role: t.role, Attempt: t.Attempt,
			Data: []byte(entry.GetRequest()), Outcome: entry.GetReason(),
		})
	}
	t.Structured, err = json.Marshal(map[string]any{
		"status": "done", "choice": "wait", "nextLook": holdSeconds,
		"reason": "The remote-only command waits for its remote member; there is no managed capacity to change.",
	})
	return "Left capacity unchanged.", err
}

// remoteHostWait is the controller's host Warden: nothing on the host needs a ruling.
func remoteHostWait(t *turn) (string, error) {
	var err error
	t.Structured, err = json.Marshal(map[string]string{
		"status": "done", "choice": "wait", "reason": "Nothing on this host needs a ruling.",
	})
	return "Nothing to rule on.", err
}

// act withdraws worker-a, has the owner begin a Change the Director then restricts to remote-only, holds until the
// Warden has seen the command waiting and the effects file is still empty, restores worker-a, and reads the effects
// once the step has ended.
func (r *remoteRun) act(ctx context.Context, rec journeys.Recorder) error {
	rt := r.rt
	if err := memberReady(ctx, rec, rt); err != nil {
		return err
	}
	if err := remoteAround(rec, remoteCut, func() error { return rt.Partition(remoteWorker) }); err != nil {
		return err
	}
	if _, err := rt.client.Control.Start(ctx, connect.NewRequest(&orreryv1.StartRequest{
		Id: remoteDirector, Dir: rt.Repo, Harness: "claude", Model: "fixture-claude", Prompt: director.Prompt,
	})); err != nil {
		return err
	}
	if _, err := remoteAwait(ctx, rec, func(e journeys.Event) bool {
		return e.Source == "peer" && e.Kind == journeys.Prompt && e.Name == "turn" && e.Phase == "end" &&
			e.Role == "director"
	}); err != nil {
		return err
	}
	proposed, err := owner.Read(ctx, rt.client, director.DesignID)
	if err != nil {
		return err
	}
	if err := owner.Begin(ctx, rt.client, rt.URL, proposed, rec); err != nil {
		return err
	}
	// Acceptance starts planning without prompting the Director. The owner
	// supplies the placement restriction once the Change is executing.
	if _, err := remoteAwait(ctx, rec, func(e journeys.Event) bool {
		return e.Source == "peer" && e.Kind == journeys.Prompt && e.Phase == "start" && e.Role == "planner"
	}); err != nil {
		return err
	}
	if err := readSessionMetadata(ctx, rt.client, rec, remoteDirector); err != nil {
		return err
	}
	if _, err := rt.client.Control.Say(ctx, connect.NewRequest(&orreryv1.SayRequest{
		Id: remoteDirector, Text: remotePlacementWhy, PromptId: remotePlacementID,
	})); err != nil {
		return err
	}
	submit, err := remoteAwait(ctx, rec, partitionIs("peer", journeys.Tool, remoteSubmit, "end"))
	if err != nil {
		return err
	}
	if submit.Outcome != "ok" {
		return errors.New("the step's command_start was refused")
	}
	stepEnd := func(e journeys.Event) bool {
		return e.Source == "peer" && e.Kind == journeys.Prompt && e.Name == "turn" && e.Phase == "end" &&
			e.Role == remoteStepRole
	}
	seen, err := remoteAwait(ctx, rec, func(e journeys.Event) bool {
		return partitionIs("peer", journeys.Tool, remoteBoard, "end")(e) || stepEnd(e)
	})
	if err != nil {
		return err
	}
	if seen.Name != remoteBoard {
		return errors.New("the step ended before the Warden read its command on the board")
	}
	if err := remoteRead(rec, remoteAway); err != nil {
		return err
	}
	if err := remoteAround(rec, remoteMend, func() error { return rt.Restore(remoteWorker) }); err != nil {
		return err
	}
	ended, err := remoteAwait(ctx, rec, stepEnd)
	if err != nil {
		return err
	}
	if err := remoteRead(rec, remoteEffects); err != nil {
		return err
	}
	if err := remoteQuiet(ctx, rec, ended); err != nil {
		return err
	}
	return rt.awaitReply(ctx, remoteDirector, remoteNoted, true)
}

// remoteAround records the fleet event name around act, the end only once act has succeeded.
func remoteAround(rec journeys.Recorder, name string, act func() error) error {
	begin := rec.Emit(journeys.Event{
		Source: partitionSource, Kind: journeys.Recovery, Name: name, Phase: "start", Host: remoteWorker,
	})
	if err := act(); err != nil {
		return fmt.Errorf("%s %s: %w", name, remoteWorker, err)
	}
	rec.Emit(journeys.Event{
		Source: partitionSource, Kind: journeys.Recovery, Name: name, Phase: "end", Host: remoteWorker,
		Cause: begin.ID,
	})
	return nil
}

// remoteAwait waits for want, and fails as soon as any model turn has failed, since the case cannot then progress.
func remoteAwait(ctx context.Context, rec journeys.Recorder, want func(journeys.Event) bool) (journeys.Event, error) {
	failed := func(e journeys.Event) bool {
		return e.Source == "peer" && e.Kind == journeys.Prompt && e.Phase == "end" && e.Outcome == "failed"
	}
	e, err := rec.Await(ctx, func(e journeys.Event) bool { return want(e) || failed(e) })
	if err != nil {
		return e, err
	}
	if failed(e) {
		return e, fmt.Errorf("a %s turn failed", e.Role)
	}
	return e, nil
}

// remoteRead records the effects file's content as the observer read it.
func remoteRead(rec journeys.Recorder, name string) error {
	start := rec.Emit(journeys.Event{Source: "observer", Kind: journeys.Command, Name: name, Phase: "start"})
	data, err := os.ReadFile(remoteEffectsFile)
	e := journeys.Event{
		Source: "observer", Kind: journeys.Command, Name: name, Phase: "end", Cause: start.ID, Outcome: "ok",
		Data: data,
	}
	if err != nil {
		e.Outcome, e.Data = "failed", nil
	}
	rec.Emit(e)
	return err
}

// remoteQuiet waits for the Director's response to the step end and every
// open peer exchange. This session works a Contract, so closure calls no model.
func remoteQuiet(ctx context.Context, rec journeys.Recorder, stepEnd journeys.Event) error {
	var after, answered bool
	open, notice := map[string]bool{}, map[string]bool{}
	_, err := remoteAwait(ctx, rec, func(e journeys.Event) bool {
		if e.ID == stepEnd.ID {
			after = true
		}
		if e.Source != "peer" || e.Kind != journeys.Prompt {
			return false
		}
		if e.Phase == "start" {
			open[e.ID] = true
			notice[e.ID] = after && e.Role == "director" && e.Name == "turn"
			return false
		}
		delete(open, e.Cause)
		answered = answered || notice[e.Cause]
		return answered && len(open) == 0
	})
	return err
}

// remoteChecks judges the case from the vocabulary above, by event position in the recorder's order:
//
//	capacity-withdrawn   the fleet events are exactly partition start, end, restore start, end, all on worker-a
//	submitted            exactly one submit, ok, by a step process on the controller, with an id, while
//	                     worker-a is away
//	waited-for-capacity  exactly one board read after the submit while worker-a is away, by a Warden process
//	                     other than the step's, listing the submitted id with the broker's awaiting-capacity
//	                     reason
//	no-local-fallback    exactly one away read after the submit while worker-a is away, empty; every attempt
//	                     on worker-a
//	held-until-restored  at least one wait end, every one after the restore ended
//	completed-once       exactly one wait end, of the submitted id, exited 0
//	effect-once          exactly one final effects read after the first wait end, exactly worker-a's one line
//	grant-accounted      exactly one attempt, with an id, succeeded, caused by an earlier wait end
func remoteChecks(events []journeys.Event) []journeys.Check {
	v := remoteView{events: events}
	return []journeys.Check{
		{Name: "capacity-withdrawn", Pass: v.capacityWithdrawn()},
		{Name: "submitted", Pass: v.submitted()},
		{Name: "waited-for-capacity", Pass: v.waitedForCapacity()},
		{Name: "no-local-fallback", Pass: v.noLocalFallback()},
		{Name: "held-until-restored", Pass: v.heldUntilRestored()},
		{Name: "completed-once", Pass: v.completedOnce()},
		{Name: "effect-once", Pass: v.effectOnce()},
		{Name: "grant-accounted", Pass: v.grantAccounted()},
		// The Director created the Design before the first turn ended.
		checkSessionMetadata(events, remoteDirector, remoteDesignTitle, remoteProposal),
		{Name: "contract-closure", Pass: !slices.ContainsFunc(events, func(e journeys.Event) bool {
			return e.Source == "peer" && e.Phase == "start" && e.Role == "closure"
		})},
	}
}

type remoteView struct{ events []journeys.Event }

func (v remoteView) all(source string, kind journeys.Kind, name, phase string) []int {
	match := partitionIs(source, kind, name, phase)
	var out []int
	for i, e := range v.events {
		if match(e) {
			out = append(out, i)
		}
	}
	return out
}

// one returns the position of the only end event of name, and false unless exactly one was recorded.
func (v remoteView) one(source string, kind journeys.Kind, name string) (int, bool) {
	got := v.all(source, kind, name, "end")
	if len(got) != 1 {
		return -1, false
	}
	return got[0], true
}

// fleet returns the position of the first fleet event name at phase, or -1.
func (v remoteView) fleet(name, phase string) int {
	if got := v.all(partitionSource, journeys.Recovery, name, phase); len(got) > 0 {
		return got[0]
	}
	return -1
}

// away reports whether position i lies after the cut took effect and before the restore began.
func (v remoteView) away(i int) bool {
	cut, mend := v.fleet(remoteCut, "end"), v.fleet(remoteMend, "start")
	return cut >= 0 && mend > cut && i > cut && i < mend
}

func (v remoteView) submission() (journeys.Event, int, bool) {
	i, ok := v.one("peer", journeys.Tool, remoteSubmit)
	if !ok {
		return journeys.Event{}, -1, false
	}
	return v.events[i], i, true
}

func (v remoteView) waits() []int { return v.all("peer", journeys.Tool, remoteWait, "end") }

func (v remoteView) attempts() []int { return v.all("peer", journeys.Tool, remoteAttempt, "end") }

func (v remoteView) capacityWithdrawn() bool {
	want := []string{remoteCut + " start", remoteCut + " end", remoteMend + " start", remoteMend + " end"}
	var got []string
	for _, e := range v.events {
		if e.Source != partitionSource || e.Kind != journeys.Recovery {
			continue
		}
		if e.Host != remoteWorker {
			return false
		}
		got = append(got, e.Name+" "+e.Phase)
	}
	return slices.Equal(got, want)
}

func (v remoteView) submitted() bool {
	e, i, ok := v.submission()
	return ok && v.away(i) && e.Outcome == "ok" && e.Role == remoteStepRole && e.Attempt != "" &&
		e.Host == remoteOrigin && len(e.Data) > 0
}

func (v remoteView) waitedForCapacity() bool {
	sub, s, ok := v.submission()
	b, found := v.one("peer", journeys.Tool, remoteBoard)
	if !ok || !found {
		return false
	}
	board := v.events[b]
	return b > s && v.away(b) && board.Role == remoteWardenRole && board.Attempt != "" &&
		board.Attempt != sub.Attempt && string(board.Data) == string(sub.Data) &&
		board.Outcome == string(grants.WaitCapacity)
}

func (v remoteView) noLocalFallback() bool {
	_, s, ok := v.submission()
	a, found := v.one("observer", journeys.Command, remoteAway)
	if !ok || !found || a < s || !v.away(a) || len(v.events[a].Data) != 0 {
		return false
	}
	return !slices.ContainsFunc(v.attempts(), func(i int) bool { return v.events[i].Host != remoteWorker })
}

func (v remoteView) heldUntilRestored() bool {
	waits, mended := v.waits(), v.fleet(remoteMend, "end")
	return len(waits) > 0 && mended >= 0 && !slices.ContainsFunc(waits, func(i int) bool { return i < mended })
}

func (v remoteView) completedOnce() bool {
	sub, _, ok := v.submission()
	waits := v.waits()
	return ok && len(waits) == 1 && string(v.events[waits[0]].Data) == string(sub.Data) &&
		v.events[waits[0]].Outcome == remoteDone
}

func (v remoteView) effectOnce() bool {
	waits := v.waits()
	e, ok := v.one("observer", journeys.Command, remoteEffects)
	return ok && len(waits) > 0 && e > waits[0] && string(v.events[e].Data) == remoteWorker+"\n"
}

func (v remoteView) grantAccounted() bool {
	attempts := v.attempts()
	if len(attempts) != 1 {
		return false
	}
	a := v.events[attempts[0]]
	return len(a.Data) > 0 && a.Outcome == fleetpb.FleetOutcome_FLEET_OUTCOME_SUCCEEDED.String() &&
		slices.ContainsFunc(v.waits(), func(i int) bool { return v.events[i].ID == a.Cause && i < attempts[0] })
}
