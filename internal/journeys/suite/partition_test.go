package suite

import (
	"context"
	"errors"
	"slices"
	"strings"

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
//	owner     Protocol  reply       end         one reply item of a single conversation read from 0; Data its text
//	owner     Protocol  state       end         the session's state in that read
//	observer  Command   placements  end         the worker's placements file read once at the end; Data its content
//	fixture   Process   <worker>    start, exit the supervisor's record of the worker's node process
const (
	partitionSession = "fedcba9876543210fedcba9876543210"
	partitionFirst   = "Record where the first turn runs."
	partitionSecond  = "Record where the second turn runs."
	// partitionFile is appended once per turn in the session's directory on the worker.
	partitionFile = "placements"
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

var (
	cutLink = disruption{
		name: "fleet-partition", worker: "worker-a", cut: "partition", mend: "restore", node: "kept", holder: "kept",
	}
	cutNode = disruption{
		name: "fleet-stopped-node", worker: "worker-b", cut: "stop", mend: "restart", node: "replaced", holder: "kept",
	}
	cutHolder = disruption{
		name: "fleet-holder-loss", worker: "worker-a", cut: "kill-holder", node: "kept", holder: "fresh",
	}
)

func partitionCases() []journeys.Scenario {
	return []journeys.Scenario{partitionCase(cutLink), partitionCase(cutNode), partitionCase(cutHolder)}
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
	return journeys.Scenario{
		Name: d.name, Sad: true, Groups: []string{"fleet"}, Required: d.required(),
		Setup: func(ctx context.Context, rec journeys.Recorder) error {
			return rt.open(ctx, rec, partitionScript(rec), fixture.StartFleet)
		},
		Actor: func(context.Context, journeys.Recorder) error {
			return errors.New("partition actor: not implemented")
		},
		Verdict: d.checks,
		Cleanup: rt.close,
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

// checks judges one case of the disruption from the vocabulary above, by event position in the recorder's order:
//
//	remote-start       exactly one owner start, with Host the worker and Outcome ok
//	disrupted          exactly one cut start then one cut end; with a mend, exactly one mend start then one mend end,
//	                   after the cut end; no other fleet Recovery event
//	sent-while-away    exactly one owner send, Outcome ok, after the cut end and before any mend start
//	no-local-fallback  at least one placed event, each with Host the worker
//	held-until-mended  every placed 2 after the mend start
//	once               placed ordinals exactly 1 then 2; reply texts exactly turn 1 then turn 2 on the worker
//	effects-once       exactly one placements read, Data exactly "1\n2\n"
//	settled            exactly one state, Outcome waiting
//	node-kept          no fixture event of the worker from the cut start to the state
//	node-replaced      from the cut start to the state, the worker's fixture events are exactly an exit stopped
//	                   inside the cut and then a start inside the mend
//	holder-kept        exactly one director model start; every placed event in its Attempt, fresh
//	holder-fresh       exactly two director model starts with distinct Attempts, the second after the cut end;
//	                   placed 1 in the first, fresh; every placed 2 in the second, resume
func (disruption) checks([]journeys.Event) []journeys.Check {
	return nil
}
