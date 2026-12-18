package suite

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"
	"golang.org/x/sys/unix"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/fixture"
)

// The R8 connectivity cases. Each starts one conversation session on a worker through Control.Start, lets its first
// turn run there, takes the worker away one way, sends a second prompt through the public inbox while it is away, ends
// the disruption where one can be ended, and then reads the conversation and the worker's effects once.
//
//	fleet-partition     the worker's link drops and its node and holder live on; the link is restored
//	fleet-stopped-node  the worker's node process stops and its holder lives on; the node restarts
//	fleet-holder-loss   the holder dies while the session is idle; the node and its link stay up
//
// The verdict tells the three apart by what the product did: a kept holder answers the second prompt in the process
// that answered the first, a lost one is resumed in a new process, and in no case does any turn run anywhere but the
// worker the session started on.
//
// Vocabulary. The verdict reads these events and nothing else.
//
//	source    kind      name        phase       meaning
//	owner     Protocol  start       end         Control.Start answered; Host is the requested worker, Outcome ok
//	fleet     Recovery  <cut>       start, end  the disruption: before the call, and once it took effect; Host is the
//	                                            worker (partition: link dropped; stop: node exited; kill-holder: the
//	                                            holder process has exited)
//	fleet     Recovery  <mend>      start, end  restore or restart: before the call, and once it returned
//	owner     Protocol  send        end         Inbox.Send of the second prompt answered; Outcome ok
//	peer      Process   model       start       a model process launched (instrument); Role director for the session
//	peer      Barrier   placed      end         a director turn ran: Attempt is its process, Host what uname -n gave
//	                                            inside it, Outcome fresh or resume from its argv, Data the ordinal
//	peer      Recovery  resume-working  end     the controller's recovery turn ran after both placements: Attempt its
//	                                            process, Host the node it reported
//	owner     Protocol  state       start       the owner's read begins, before any wait on a recovery reply
//	owner     Protocol  reply       end         one reply item of a single conversation read from 0; Data its text
//	owner     Protocol  state       end         the session's state in that read
//	observer  Command   placements  end         the worker's placements file read once at the end; Data its content
//	fixture   Process   <worker>    start, exit the supervisor's record of the worker's node process
const (
	// recoveryPrompt is the prompt of the controller's recovery turn after a lost holder.
	recoveryPrompt   = "Resume working."
	partitionResumed = "Already recorded both turns."
	partitionSession = "fedcba9876543210fedcba9876543210"
	partitionFirst   = "Record where the first turn runs."
	partitionSecond  = "Record where the second turn runs."
	// partitionFile is appended once per turn in the session's directory on the worker.
	partitionFile = "placements"
	// partitionMessage is the id the device mints for the second prompt, and its prompt id.
	partitionMessage = "journey-partition-message"
	// partitionLimit asks a reset for every item of the short conversation.
	partitionLimit = 100
)

// Event labels of the vocabulary above.
const (
	partitionSource  = "fleet"
	partitionPlaced  = "placed"
	partitionSend    = "send"
	partitionReply   = "reply"
	partitionState   = "state"
	partitionEffects = "placements"
	partitionFresh   = "fresh"
	partitionResume  = "resume"
	// partitionSettled is the state a headless session records once its turn has ended.
	partitionSettled = "done"
)

// disruption is one way a worker goes away and what the product should make of it.
type disruption struct {
	name   string
	worker string
	// cut takes the worker away; mend brings it back, and is empty when nothing is brought back.
	cut, mend string
	// node is "kept" when the worker's node process lives through the case and "replaced" when it is restarted.
	node string
	// holder is "kept" when the first turn's process answers the second and "fresh" when a resumed process does.
	holder string
}

func cutLink() disruption {
	return disruption{
		name: "fleet-partition", worker: "worker-a", cut: "partition", mend: "restore", node: "kept", holder: "kept",
	}
}
func cutNode() disruption {
	return disruption{
		name: "fleet-stopped-node", worker: "worker-b", cut: "stop", mend: "restart", node: "replaced", holder: "kept",
	}
}
func cutHolder() disruption {
	return disruption{
		name: "fleet-holder-loss", worker: "worker-a", cut: "kill-holder", node: "kept", holder: "fresh",
	}
}

func partitionCases() []journeys.Scenario {
	return []journeys.Scenario{partitionCase(cutLink()), partitionCase(cutNode()), partitionCase(cutHolder())}
}

// required names the checks of d. held-until-mended applies only where the disruption is ended.
func (d disruption) required() []string {
	checks := []string{"remote-start", "disrupted", "sent-while-away", "no-local-fallback"}
	if d.mend != "" {
		checks = append(checks, "held-until-mended")
	}
	return append(checks, "once", "effects-once", "settled", "node-"+d.node, "holder-"+d.holder)
}

func partitionCase(d disruption) journeys.Scenario {
	rt := new(runtime)
	return withIntervals(journeys.Scenario{
		Name: d.name, Sad: true, Groups: []string{"fleet"}, Required: d.required(),
		Setup: func(ctx context.Context, rec journeys.Recorder) error {
			return rt.open(ctx, rec, partitionScript(rec), fixture.StartFleet)
		},
		Actor: func(ctx context.Context, rec journeys.Recorder) error {
			return d.play(ctx, rt, rec)
		},
		Verdict: d.checks,
		Cleanup: rt.close,
	}, d.spans()...)
}

// spans reports the second prompt's wait from its send until its turn was placed, and the recovery until that turn
// from the mend's start or, where nothing is mended, from the moment the worker's loss took effect.
func (d disruption) spans() []interval {
	placed := func(e journeys.Event) bool {
		return partitionIs("peer", journeys.Barrier, partitionPlaced, "end")(e) && string(e.Data) == "2"
	}
	recovering := partitionIs(partitionSource, journeys.Recovery, d.cut, "end")
	if d.mend != "" {
		recovering = partitionIs(partitionSource, journeys.Recovery, d.mend, "start")
	}
	return []interval{
		{stage: stageQueue, from: partitionIs("owner", journeys.Protocol, partitionSend, "start"), to: placed},
		{stage: stageRecovery, from: recovering, to: placed},
	}
}

// partitionScript answers each director turn of the session from inside its process on the worker: it records the
// host the process runs on and how it was launched, appends the turn's ordinal to the placements file and replies with
// both.
func partitionScript(rec journeys.Recorder) script {
	return func(_ context.Context, t *turn) (string, error) {
		var ordinal string
		switch {
		case t.Caller != partitionSession:
			return "", errors.New("unexpected placement caller")
		case t.Prompt == recoveryPrompt && slices.Contains(t.Args, "--resume"):
			// The owner send can race with notice of the loss. If the queued
			// turn already ran, recovery must not do its work a second time.
			out, err := t.run("cat", partitionFile)
			if err != nil || string(out) != "1\n2\n" {
				return "", errors.New("unexpected recovery order")
			}
			rec.Emit(
				journeys.Event{
					Source:  "peer",
					Kind:    journeys.Recovery,
					Name:    "resume-working",
					Phase:   "end",
					Attempt: t.Attempt,
					Host:    t.Host,
				},
			)
			return partitionResumed, nil
		case strings.Contains(t.Prompt, partitionFirst):
			ordinal = "1"
		case strings.Contains(t.Prompt, partitionSecond):
			ordinal = "2"
		default:
			return "", errors.New("unexpected placement prompt")
		}
		out, err := t.run("uname", "-n")
		if err != nil {
			return "", err
		}
		host := strings.TrimSpace(string(out))
		launch := partitionFresh
		if slices.Contains(t.Args, "--resume") {
			launch = partitionResume
		}
		rec.Emit(journeys.Event{
			Source: "peer", Kind: journeys.Barrier, Name: partitionPlaced, Phase: "end",
			Attempt: t.Attempt, Host: host, Outcome: launch, Data: []byte(ordinal),
		})
		if _, err := t.call([]byte(ordinal+"\n"), "tee", "-a", partitionFile); err != nil {
			return "", err
		}
		return partitionReplyText(ordinal, host), nil
	}
}

// partitionReplyText is the reply to turn ordinal run on host.
func partitionReplyText(ordinal, host string) string {
	return "turn " + ordinal + " on " + host
}

// play runs one case of d in rt's world. Every wait is on an event: a conversation watch that reaches the wanted
// reply and state, a fixture call that returns once its effect holds, or the holder's pidfd.
func (d disruption) play(ctx context.Context, rt *runtime, rec journeys.Recorder) error {
	if err := d.start(ctx, rt, rec); err != nil {
		return err
	}
	// The first turn has ended before the worker goes away, so a lost holder is lost while the session is idle.
	if err := rt.partitionSettle(ctx, partitionReplyText("1", d.worker), true); err != nil {
		return err
	}
	if err := awaitClosures(ctx, rec, 1); err != nil {
		return err
	}
	if err := d.around(ctx, rt, rec, d.cut, d.disrupt); err != nil {
		return err
	}
	if err := rt.partitionSend(ctx, rec); err != nil {
		return err
	}
	if d.mend != "" {
		if err := d.around(ctx, rt, rec, d.mend, d.restore); err != nil {
			return err
		}
	}
	// A lost holder may leave the session failed until the second prompt resumes it, so only the wanted reply and a
	// settled state end this wait.
	if err := rt.partitionSettle(ctx, partitionReplyText("2", d.worker), false); err != nil {
		return err
	}
	if err := awaitClosures(ctx, rec, 2); err != nil {
		return err
	}
	// The recovery turn runs off this path. The read is marked as begun before the wakes are looked at, so a wake
	// recorded before the mark has its reply waited for and in the read, and the verdict judges any later one as late.
	rec.Emit(journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: partitionState, Phase: "start"})
	for _, e := range rec.Snapshot() {
		if e.Name == "resume-working" {
			if err := rt.partitionSettle(ctx, partitionResumed, false); err != nil {
				return err
			}
		}
	}
	if err := rt.partitionRead(ctx, rec); err != nil {
		return err
	}
	data, err := os.ReadFile(filepath.Join(rt.Repo, partitionFile))
	if err != nil {
		return fmt.Errorf("partition: read the placements: %w", err)
	}
	rec.Emit(journeys.Event{
		Source: "observer", Kind: journeys.Command, Name: partitionEffects, Phase: "end", Data: data,
	})
	return nil
}

// start starts the session on d's worker through Control.Start.
func (d disruption) start(ctx context.Context, rt *runtime, rec journeys.Recorder) error {
	begin := rec.Emit(journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: "start", Phase: "start"})
	res, err := rt.client.Control.Start(ctx, connect.NewRequest(&v1.StartRequest{
		Id: partitionSession, Dir: rt.Repo, Harness: "claude", Model: "fixture-claude", Prompt: partitionFirst,
		Host: d.worker,
	}))
	if err == nil && res.Msg.GetId() != partitionSession {
		err = fmt.Errorf("the answer names session %q", res.Msg.GetId())
	}
	end := journeys.Event{
		Source: "owner", Kind: journeys.Protocol, Name: "start", Phase: "end", Cause: begin.ID, Host: d.worker,
		Outcome: "ok",
	}
	if err != nil {
		end.Outcome = "failed"
		err = fmt.Errorf("partition: start the session on %s: %w", d.worker, err)
	}
	rec.Emit(end)
	return err
}

// around records the fleet event name around act on rt, the end only once act has returned without error.
func (d disruption) around(
	ctx context.Context, rt *runtime, rec journeys.Recorder, name string,
	act func(context.Context, *runtime) error,
) error {
	begin := rec.Emit(journeys.Event{
		Source: partitionSource, Kind: journeys.Recovery, Name: name, Phase: "start", Host: d.worker,
	})
	if err := act(ctx, rt); err != nil {
		return fmt.Errorf("partition: %s %s: %w", name, d.worker, err)
	}
	rec.Emit(journeys.Event{
		Source: partitionSource, Kind: journeys.Recovery, Name: name, Phase: "end", Host: d.worker, Cause: begin.ID,
	})
	return nil
}

// disrupt takes d's worker away as d.cut names.
func (d disruption) disrupt(ctx context.Context, rt *runtime) error {
	switch d.cut {
	case "partition":
		return rt.Partition(d.worker)
	case "stop":
		return rt.Stop(ctx, d.worker)
	case "kill-holder":
		return partitionKillHolder(ctx, d.worker)
	}
	return fmt.Errorf("no disruption %q", d.cut)
}

// restore brings d's worker back as d.mend names.
func (d disruption) restore(ctx context.Context, rt *runtime) error {
	switch d.mend {
	case "restore":
		return rt.Restore(d.worker)
	case "restart":
		return rt.Restart(ctx, d.worker)
	}
	return fmt.Errorf("no mend %q", d.mend)
}

// partitionSend sends the second prompt through Inbox.Send. Data of the end records the receipt the answer carried. A
// refused call or a failed receipt fails the send, since no turn can follow it.
func (rt *runtime) partitionSend(ctx context.Context, rec journeys.Recorder) error {
	begin := rec.Emit(journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: partitionSend, Phase: "start"})
	res, err := rt.client.Inbox.Send(ctx, connect.NewRequest(&v1.InboxSendRequest{Message: &v1.ClientMessage{
		Id: partitionMessage, DeviceSeq: 1,
		Body: &v1.ClientMessage_Say{Say: &v1.SayRequest{
			Id: partitionSession, Text: partitionSecond, PromptId: partitionMessage,
		}},
	}}))
	end := journeys.Event{
		Source: "owner", Kind: journeys.Protocol, Name: partitionSend, Phase: "end", Cause: begin.ID, Outcome: "ok",
	}
	if err == nil {
		receipt := res.Msg.GetReceipt()
		end.Data = fmt.Appendf(nil, "%s queued=%t", receipt.GetState(), receipt.GetQueued())
		if receipt.GetId() != partitionMessage || receipt.GetState() == v1.ReceiptState_RECEIPT_STATE_FAILED {
			err = fmt.Errorf("receipt of %q is %s: %s %s",
				receipt.GetId(), receipt.GetState(), receipt.GetCode(), receipt.GetReason())
		}
	}
	if err != nil {
		end.Outcome = "failed"
		err = fmt.Errorf("partition: send the second prompt: %w", err)
	}
	rec.Emit(end)
	return err
}

// partitionSettle watches the session's conversation from 0 until it holds the reply want and the session's turn has
// ended. strict fails the wait at a failed or interrupted state. Otherwise only ctx ends a wait that never settles, and
// the error names the last state seen.
func (rt *runtime) partitionSettle(ctx context.Context, want string, strict bool) (err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := rt.client.Sessions.WatchConversation(ctx, connect.NewRequest(
		&v1.SessionsWatchConversationRequest{Id: partitionSession, Limit: partitionLimit}))
	if err != nil {
		return fmt.Errorf("partition: watch the session: %w", err)
	}
	defer func() {
		if closeErr := stream.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("partition: close the watch: %w", closeErr))
		}
	}()
	replied, state := false, ""
	for stream.Receive() {
		msg := stream.Msg()
		if msg.GetReset_() {
			replied = false
		}
		replied = replied || slices.ContainsFunc(msg.GetItems(), func(it *v1.ConversationItem) bool {
			return it.GetKind() == partitionReply && it.GetText() == want
		})
		if s := msg.GetState(); s != nil {
			state = s.GetSession().GetState()
		}
		switch {
		case strict && (state == "failed" || state == "interrupted"):
			return fmt.Errorf("partition: the session is %s before %q", state, want)
		case replied && state == partitionSettled:
			return nil
		}
	}
	return fmt.Errorf("partition: the watch ended in state %q before %q: %w", state, want, stream.Err())
}

// partitionRead records each reply item and the session state of the first settled snapshot from a watch from 0.
func (rt *runtime) partitionRead(ctx context.Context, rec journeys.Recorder) (err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := rt.client.Sessions.WatchConversation(ctx, connect.NewRequest(
		&v1.SessionsWatchConversationRequest{Id: partitionSession, Limit: partitionLimit}))
	if err != nil {
		return fmt.Errorf("partition: read the session: %w", err)
	}
	defer func() {
		if closeErr := stream.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("partition: close the read: %w", closeErr))
		}
	}()
	items, state, readErr := settledConversation(stream)
	if readErr != nil {
		return fmt.Errorf("partition: %w", readErr)
	}
	for _, it := range items {
		if it.GetKind() == partitionReply {
			rec.Emit(journeys.Event{
				Source: "owner", Kind: journeys.Protocol, Name: partitionReply, Phase: "end",
				Data: []byte(it.GetText()),
			})
		}
	}
	rec.Emit(journeys.Event{
		Source: "owner", Kind: journeys.Protocol, Name: partitionState, Phase: "end",
		Outcome: state,
	})
	return nil
}

// partitionKillHolder sends SIGKILL to the holder of the session on worker and returns once the holder has exited. The
// holder is the one the pids record in the worker's holder directory names. Its pidfd is opened first, and only then is
// its process confirmed as that record's, in this sandbox's PID namespace and holding this session under the worker's
// state directory, so the signal goes through the pidfd to exactly the confirmed process and never to a reused pid.
func partitionKillHolder(ctx context.Context, worker string) (err error) {
	home := filepath.Join("/work", worker)
	holders, err := holder.HoldersDir(func(key string) string {
		if key == "HOME" {
			return home
		}
		return ""
	})
	if err != nil {
		return err
	}
	dir, err := holder.SessionDir(holders, partitionSession)
	if err != nil {
		return err
	}
	pids, err := holder.ReadPids(dir)
	if err != nil {
		return err
	}
	fd, err := unix.PidfdOpen(pids.Holder, 0)
	if err != nil {
		return fmt.Errorf("open the holder %d: %w", pids.Holder, err)
	}
	defer func() {
		if closeErr := unix.Close(fd); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("close the holder's pidfd: %w", closeErr))
		}
	}()
	if confirmErr := partitionConfirmHolder(pids, filepath.Dir(holders)); confirmErr != nil {
		return confirmErr
	}
	if err = unix.PidfdSendSignal(fd, unix.SIGKILL, nil, 0); err != nil {
		return fmt.Errorf("kill the holder %d: %w", pids.Holder, err)
	}
	return partitionAwaitExit(ctx, fd)
}

// partitionConfirmHolder fails unless the recorded holder still runs as recorded, shares this process's PID namespace,
// which the sandbox made private, and is orrery holder of this session with stateDir as its state directory.
func partitionConfirmHolder(pids holder.Pids, stateDir string) error {
	running, err := holder.Running(pids.Holder, pids.HolderStart)
	if err != nil {
		return err
	}
	if !running {
		return fmt.Errorf("the recorded holder %d is not running", pids.Holder)
	}
	proc := filepath.Join("/proc", strconv.Itoa(pids.Holder))
	ours, err := os.Readlink("/proc/self/ns/pid")
	if err != nil {
		return fmt.Errorf("read this PID namespace: %w", err)
	}
	theirs, err := os.Readlink(filepath.Join(proc, "ns", "pid"))
	if err != nil {
		return fmt.Errorf("read the holder's PID namespace: %w", err)
	}
	if theirs != ours {
		return fmt.Errorf("the holder %d is outside this sandbox", pids.Holder)
	}
	cmdline, err := os.ReadFile(filepath.Join(proc, "cmdline"))
	if err != nil {
		return fmt.Errorf("read the holder's command line: %w", err)
	}
	argv := strings.Split(strings.TrimSuffix(string(cmdline), "\x00"), "\x00")
	want := []string{"holder", "--session", partitionSession, "--state-dir", stateDir}
	if len(argv) <= len(want) || !slices.Equal(argv[1:1+len(want)], want) {
		return fmt.Errorf("the process %d is not the session's holder under %s", pids.Holder, stateDir)
	}
	return nil
}

// partitionAwaitExit blocks until the pidfd turns readable, which the kernel makes it once its process has exited.
// ctx's deadline bounds the wait as a hang guard; a passing run never reaches it.
func partitionAwaitExit(ctx context.Context, fd int) error {
	fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	for {
		timeout := -1
		if deadline, ok := ctx.Deadline(); ok {
			timeout = int(max(time.Until(deadline).Milliseconds(), 0))
		}
		n, err := unix.Poll(fds, timeout)
		switch {
		case errors.Is(err, unix.EINTR):
			continue
		case err != nil:
			return fmt.Errorf("wait for the holder to exit: %w", err)
		case n == 0:
			return fmt.Errorf("wait for the holder to exit: %w", context.DeadlineExceeded)
		}
		return nil
	}
}

// partitionView is the vocabulary's events of one case, by position in the recorder's order.
type partitionView struct {
	d      disruption
	events []journeys.Event
}

// at returns the position of the first event that matches, or -1.
func (v partitionView) at(match func(journeys.Event) bool) int {
	return slices.IndexFunc(v.events, match)
}

// all returns the positions of every event that matches.
func (v partitionView) all(match func(journeys.Event) bool) []int {
	var out []int
	for i, e := range v.events {
		if match(e) {
			out = append(out, i)
		}
	}
	return out
}

func partitionIs(source string, kind journeys.Kind, name, phase string) func(journeys.Event) bool {
	return func(e journeys.Event) bool {
		return e.Source == source && e.Kind == kind && e.Name == name && e.Phase == phase
	}
}

func (v partitionView) fleet(name, phase string) int {
	return v.at(partitionIs(partitionSource, journeys.Recovery, name, phase))
}

func (v partitionView) placed() []int {
	return v.all(partitionIs("peer", journeys.Barrier, partitionPlaced, "end"))
}

func (v partitionView) directors() []int {
	start := partitionIs("peer", journeys.Process, "model", "start")
	return v.all(func(e journeys.Event) bool { return start(e) && e.Role == "director" })
}

func (v partitionView) ordinal(i int) string { return string(v.events[i].Data) }

// checks judges one case of the disruption from the vocabulary above, by event position in the recorder's order:
//
//	remote-start       exactly one owner start, with Host the worker and Outcome ok
//	disrupted          exactly one cut start then one cut end; with a mend, exactly one mend start then one mend end,
//	                   after the cut end; no other fleet Recovery event
//	sent-while-away    exactly one owner send, Outcome ok, after the cut end and before any mend start
//	no-local-fallback  at least one placed event, each with Host the worker
//	held-until-mended  every placed 2 after the mend start
//	once               placed ordinals exactly 1 then 2; reply texts exactly turn 1 then turn 2 on the worker, then the
//	                   recovery reply when a wake precedes the read start, and with or without it when the wake
//	                   follows; at most one wake, after placed 2, on the worker in the second director process
//	effects-once       exactly one placements read, Data exactly "1\n2\n"
//	settled            exactly one state, Outcome done
//	node-kept          no fixture event of the worker from the cut start to the state
//	node-replaced      from the cut start to the state, the worker's fixture events are exactly an exit stopped
//	                   inside the cut and then a start inside the mend
//	holder-kept        exactly one director model start; every placed event in its Attempt, fresh
//	holder-fresh       exactly two director model starts with distinct Attempts, the second after the cut end;
//	                   placed 1 in the first, fresh; every placed 2 in the second, resume
func (d disruption) checks(events []journeys.Event) []journeys.Check {
	v := partitionView{d: d, events: events}
	checks := []journeys.Check{
		{Name: "remote-start", Pass: v.remoteStart()},
		{Name: "disrupted", Pass: v.disrupted()},
		{Name: "sent-while-away", Pass: v.sentWhileAway()},
		{Name: "no-local-fallback", Pass: v.noLocalFallback()},
	}
	if d.mend != "" {
		checks = append(checks, journeys.Check{Name: "held-until-mended", Pass: v.heldUntilMended()})
	}
	checks = append(checks,
		journeys.Check{Name: "once", Pass: v.once()},
		journeys.Check{Name: "effects-once", Pass: v.effectsOnce()},
		journeys.Check{Name: "settled", Pass: v.settled()},
	)
	switch d.node {
	case "kept":
		checks = append(checks, journeys.Check{Name: "node-kept", Pass: v.nodeKept()})
	case "replaced":
		checks = append(checks, journeys.Check{Name: "node-replaced", Pass: v.nodeReplaced()})
	}
	switch d.holder {
	case "kept":
		checks = append(checks, journeys.Check{Name: "holder-kept", Pass: v.holderKept()})
	case "fresh":
		checks = append(checks, journeys.Check{Name: "holder-fresh", Pass: v.holderFresh()})
	}
	return checks
}

func (v partitionView) remoteStart() bool {
	starts := v.all(partitionIs("owner", journeys.Protocol, "start", "end"))
	return len(starts) == 1 && v.events[starts[0]].Host == v.d.worker && v.events[starts[0]].Outcome == "ok"
}

func (v partitionView) disrupted() bool {
	want := []string{v.d.cut + " start", v.d.cut + " end"}
	if v.d.mend != "" {
		want = append(want, v.d.mend+" start", v.d.mend+" end")
	}
	var got []string
	for _, e := range v.events {
		if e.Source != partitionSource || e.Kind != journeys.Recovery {
			continue
		}
		if e.Host != v.d.worker {
			return false
		}
		got = append(got, e.Name+" "+e.Phase)
	}
	return slices.Equal(got, want)
}

func (v partitionView) sentWhileAway() bool {
	sends := v.all(partitionIs("owner", journeys.Protocol, partitionSend, "end"))
	if len(sends) != 1 || v.events[sends[0]].Outcome != "ok" {
		return false
	}
	cutEnd, mendStart := v.fleet(v.d.cut, "end"), v.fleet(v.d.mend, "start")
	return cutEnd >= 0 && sends[0] > cutEnd && (v.d.mend == "" || (mendStart >= 0 && sends[0] < mendStart))
}

func (v partitionView) noLocalFallback() bool {
	placed := v.placed()
	return len(placed) > 0 && !slices.ContainsFunc(placed, func(i int) bool { return v.events[i].Host != v.d.worker })
}

func (v partitionView) heldUntilMended() bool {
	mendStart := v.fleet(v.d.mend, "start")
	return mendStart >= 0 && !slices.ContainsFunc(v.placed(), func(i int) bool {
		return v.ordinal(i) == "2" && i < mendStart
	})
}

func (v partitionView) once() bool {
	ordinals := make([]string, 0, len(v.placed()))
	answered := v.all(partitionIs("owner", journeys.Protocol, partitionReply, "end"))
	replies := make([]string, 0, len(answered))
	for _, i := range v.placed() {
		ordinals = append(ordinals, v.ordinal(i))
	}
	for _, i := range answered {
		replies = append(replies, string(v.events[i].Data))
	}
	if !slices.Equal(ordinals, []string{"1", "2"}) {
		return false
	}
	want := []string{partitionReplyText("1", v.d.worker), partitionReplyText("2", v.d.worker)}
	recovered := append(slices.Clone(want), partitionResumed)
	wakes := v.all(partitionIs("peer", journeys.Recovery, "resume-working", "end"))
	if len(wakes) == 0 {
		return slices.Equal(replies, want)
	}
	reading := v.at(partitionIs("owner", journeys.Protocol, partitionState, "start"))
	if !v.wakeInPlace(wakes) || reading < 0 {
		return false
	}
	if wakes[0] < reading {
		return slices.Equal(replies, recovered)
	}
	return slices.Equal(replies, want) || slices.Equal(replies, recovered)
}

// wakeInPlace reports whether wakes is a single recovery wake that follows the owner's queued turn and ran in the
// resumed process on the worker.
func (v partitionView) wakeInPlace(wakes []int) bool {
	starts := v.directors()
	queued := v.at(func(e journeys.Event) bool {
		return partitionIs("peer", journeys.Barrier, partitionPlaced, "end")(e) && string(e.Data) == "2"
	})
	if v.d.holder != "fresh" || len(wakes) != 1 || len(starts) != 2 || queued < 0 || wakes[0] < queued {
		return false
	}
	wake := v.events[wakes[0]]
	return wake.Host == v.d.worker && wake.Attempt == v.events[starts[1]].Attempt
}

func (v partitionView) effectsOnce() bool {
	reads := v.all(partitionIs("observer", journeys.Command, partitionEffects, "end"))
	return len(reads) == 1 && string(v.events[reads[0]].Data) == "1\n2\n"
}

func (v partitionView) settled() bool {
	states := v.all(partitionIs("owner", journeys.Protocol, partitionState, "end"))
	return len(states) == 1 && v.events[states[0]].Outcome == partitionSettled
}

// nodeEvents returns the positions of the worker's fixture events from the cut start to the state, and whether both
// bounds were recorded.
func (v partitionView) nodeEvents() ([]int, bool) {
	lo, hi := v.fleet(v.d.cut, "start"), v.at(partitionIs("owner", journeys.Protocol, partitionState, "end"))
	if lo < 0 || hi < lo {
		return nil, false
	}
	var out []int
	for i := lo; i <= hi; i++ {
		if e := v.events[i]; e.Source == "fixture" && e.Kind == journeys.Process && e.Name == v.d.worker {
			out = append(out, i)
		}
	}
	return out, true
}

func (v partitionView) nodeKept() bool {
	got, ok := v.nodeEvents()
	return ok && len(got) == 0
}

func (v partitionView) nodeReplaced() bool {
	got, ok := v.nodeEvents()
	if !ok || len(got) != 2 {
		return false
	}
	cutStart, cutEnd := v.fleet(v.d.cut, "start"), v.fleet(v.d.cut, "end")
	mendStart, mendEnd := v.fleet(v.d.mend, "start"), v.fleet(v.d.mend, "end")
	exit, start := v.events[got[0]], v.events[got[1]]
	return exit.Phase == "exit" && exit.Outcome == "stopped" && cutStart < got[0] && got[0] < cutEnd &&
		start.Phase == "start" && mendStart < got[1] && got[1] < mendEnd
}

func (v partitionView) holderKept() bool {
	starts := v.directors()
	if len(starts) != 1 {
		return false
	}
	attempt := v.events[starts[0]].Attempt
	return !slices.ContainsFunc(v.placed(), func(i int) bool {
		return v.events[i].Attempt != attempt || v.events[i].Outcome != partitionFresh
	})
}

func (v partitionView) holderFresh() bool {
	starts := v.directors()
	if len(starts) != 2 {
		return false
	}
	first, second := v.events[starts[0]].Attempt, v.events[starts[1]].Attempt
	cutEnd := v.fleet(v.d.cut, "end")
	if first == second || cutEnd < 0 || starts[1] < cutEnd {
		return false
	}
	for _, i := range v.placed() {
		e := v.events[i]
		switch v.ordinal(i) {
		case "1":
			if e.Attempt != first || e.Outcome != partitionFresh {
				return false
			}
		case "2":
			if e.Attempt != second || e.Outcome != partitionResume {
				return false
			}
		}
	}
	return true
}

// A session can briefly say done between an owner send and the automatic
// recovery turn. Wait for the corresponding closure before reading it.
func awaitClosures(ctx context.Context, rec journeys.Recorder, n int) error {
	_, err := rec.Await(ctx, func(e journeys.Event) bool {
		if e.Kind == journeys.Prompt && e.Phase == "end" && e.Role == "closure" && e.Outcome == "ok" {
			n--
		}
		return n == 0
	})
	return err
}

// A recovery turn may already be working when the owner opens the watch,
// before the peer sees its prompt. Follow the stream through that turn.
func settledConversation(stream interface {
	Receive() bool
	Msg() *v1.SessionsWatchConversationResponse
	Err() error
}) ([]*v1.ConversationItem, string, error) {
	var items []*v1.ConversationItem
	var state string
	for stream.Receive() {
		msg := stream.Msg()
		if msg.GetReset_() {
			items = nil
			state = ""
		}
		items = append(items, msg.GetItems()...)
		if msg.GetState() != nil {
			state = msg.GetState().GetSession().GetState()
		}
		if state != "" && state != "working" && len(msg.GetQueued()) == 0 {
			return items, state, nil
		}
	}
	return nil, "", errors.Join(errors.New("watch ended before the session settled"), stream.Err())
}
