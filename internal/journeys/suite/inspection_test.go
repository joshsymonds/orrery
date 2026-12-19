package suite

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/childproc"
	"github.com/joshsymonds/orrery/internal/cli"
	fleetpb "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/gitgate"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/stepmcp"
)

// The events the inspection hook emits and inspectionChecks reads. The hook runs inside a live verifier turn of the
// delivery, whose prompt pins a proof snapshot. It holds inspectionCount concurrent proof_get comparisons reads of
// that snapshot at the Git boundary, has the registered owner device read the delivery and the controller dispatch
// unrelated work while they are held, then releases them. The controller's proof context reader has one connection,
// so the gate holds a second inspection only when the store released the reader of the first before its Git call.
//
//   - inspectionExpected end: Command from "observer", recorded before the gate exists. Data is inspectionFacts as
//     JSON: the snapshot and receiver candidate the prompt pins, and the tree real git resolves for that candidate.
//   - inspectionAsk start: Tool from the verifier's peer (Role verifier and its Attempt), one per inspection, before
//     the reads begin. Data is the inspection's ordinal.
//   - inspectionGate hold, release and leave: Barrier events the gitgate.Gate records itself, Source and Name both
//     inspectionGate.
//   - inspectionHeld met: Barrier from "owner" once the gate holds every inspection. Data is the count held.
//     inspectionHeld unmet: the same when the barrier was not met, Data the count that was held. The hook then tries
//     no independent work, abandons the held inspections and fails, so the event trace names the unmet barrier.
//   - inspectionDeviceRead start and end: Protocol from "owner", the registered device's Delivery.Get of the
//     delivery's design. End's Cause is its start, Outcome ok or failed and Data the design of the record read.
//   - inspectionDispatch start and end: Protocol from "owner", work dispatched through the controller's Hosts route
//     to inspectionHost. End's Cause is its start, Outcome ok or failed and Host the host that answered.
//   - inspectionAsk end: Tool from the verifier's peer. Cause is its start, Outcome ok or failed and Data the
//     proof_get result, a ProofsGetResponse in protojson.
const (
	inspectionExpected   = "inspection-expected"
	inspectionAsk        = "proof-inspection"
	inspectionGate       = "gitgate"
	inspectionHeld       = "inspection-held"
	inspectionDeviceRead = "inspection-device-read"
	inspectionDispatch   = "inspection-dispatch"
	// inspectionHost is the controller's own node, which the unrelated dispatch reaches.
	inspectionHost = "controller"
	// inspectionCount is how many concurrent inspections the gate holds. It exceeds the one connection of the
	// controller's proof context reader.
	inspectionCount = 2
)

// The paths the hook uses inside the private world: the journey binary, which runs gitgate.Main when invoked as git,
// the link that puts it ahead of the real git on the world's PATH while the hook runs, and the production CLI whose
// tool entry is the session's own proof_get.
const (
	inspectionJourney = "/bin/journey"
	inspectionGitLink = "/work/bin/git"
	inspectionOrrery  = "/bin/orrery"
)

// inspectionFacts is what the hook establishes about the verifier's turn before any inspection runs, independently of
// the inspections' answers.
type inspectionFacts struct {
	Snapshot    string `json:"snapshot"`
	Stage       string `json:"stage,omitempty"`
	Candidate   string `json:"candidate"`
	Tree        string `json:"tree"`
	TaskVersion int64  `json:"taskVersion"`
	TaskTry     int64  `json:"taskTry"`
}

// inspect holds real concurrent proof inspections of t, a live verifier turn with a pinned snapshot, at the Git
// boundary of rt's world and records on rec what happens while they are held, as the events above describe. It
// serves gitgate.Serve at gitgate.Socket and links /work/bin/git to the journey binary only while it runs. Each
// inspection is the session's own /bin/orrery tool proof_get, a comparisons read at the pinned snapshot. No store is
// read or written directly.
func inspect(ctx context.Context, rt *runtime, rec journeys.Recorder, t *turn) (err error) {
	facts, change, err := inspectionPinned(ctx, rt.Repo, t.Prompt)
	expected := journeys.Event{
		Source: "observer", Kind: journeys.Command, Name: inspectionExpected, Phase: "end", Outcome: "ok",
	}
	data, encodeErr := json.Marshal(facts)
	if err = errors.Join(err, encodeErr); err != nil {
		expected.Outcome = "failed"
	}
	expected.Data = data
	rec.Emit(expected)
	if err != nil {
		return err
	}
	input, err := json.Marshal(stepmcp.ProofQuery{Change: change, Snapshot: facts.Snapshot, Context: "comparisons"})
	if err != nil {
		return fmt.Errorf("inspection: encode proof_get input: %w", err)
	}
	gate, err := gitgate.Serve(ctx, gitgate.Socket, rec)
	if err != nil {
		return err
	}
	var asks sync.WaitGroup
	linked := false
	defer func() {
		// Abandon whatever is still held, so every inspection ends, then stop routing git through the gate.
		closeErr := gate.Close()
		asks.Wait()
		if linked {
			closeErr = errors.Join(closeErr, os.Remove(inspectionGitLink))
		}
		err = errors.Join(err, closeErr)
	}()
	if err = os.Symlink(inspectionJourney, inspectionGitLink); err != nil {
		return fmt.Errorf("inspection: route git through the gate: %w", err)
	}
	linked = true
	// An inspection that ends before every one is held means the barrier cannot be met; stop waiting for it.
	waiting, stopWaiting := context.WithCancel(ctx)
	defer stopWaiting()
	answers := make([]error, inspectionCount)
	for i := range inspectionCount {
		start := rec.Emit(journeys.Event{
			Source: "peer", Kind: journeys.Tool, Name: inspectionAsk, Phase: "start",
			Role: t.role, Attempt: t.Attempt, Host: t.Host, Data: []byte(strconv.Itoa(i + 1)),
		})
		asks.Go(func() {
			defer stopWaiting()
			answers[i] = inspectionProofGet(ctx, rec, t, start.ID, input)
		})
	}
	held := gate.Arrivals(waiting, inspectionCount)
	barrier := journeys.Event{
		Source: "owner", Kind: journeys.Barrier, Name: inspectionHeld, Phase: "met",
		Data: []byte(strconv.Itoa(inspectionHolding(rec.Snapshot()))),
	}
	if held != nil {
		barrier.Phase = "unmet"
		rec.Emit(barrier)
		return fmt.Errorf("inspection: barrier unmet: %w", held)
	}
	rec.Emit(barrier)
	var work sync.WaitGroup
	var readErr, dispatchErr error
	work.Go(func() { readErr = inspectionReadDelivery(ctx, rt, rec) })
	work.Go(func() { dispatchErr = inspectionDispatchWork(ctx, rt, rec) })
	work.Wait()
	gate.Release()
	asks.Wait()
	return errors.Join(readErr, dispatchErr, errors.Join(answers...))
}

// inspectionPinnedIndex matches the line in which ProofModel pins the review's snapshot and the index it read there.
var inspectionPinnedIndex = regexp.MustCompile(`Snapshot (\S+) index `)

// inspectionPinned reads the pinned snapshot, the Change and the receiver candidate from a verifier prompt and
// resolves the candidate's tree with real git in repo, as the proof context does, before any gate exists. It returns
// what it established even when it fails.
func inspectionPinned(ctx context.Context, repo, prompt string) (inspectionFacts, string, error) {
	var facts inspectionFacts
	var request *v1.ProofRecord
	for _, line := range slices.Backward(strings.Split(prompt, "\n")) {
		if m := inspectionPinnedIndex.FindStringSubmatch(line); m != nil && facts.Snapshot == "" {
			facts.Snapshot = m[1]
		}
		if text, found := strings.CutPrefix(line, "Request "); found && request == nil {
			request = new(v1.ProofRecord)
			if err := prototext.Unmarshal([]byte(text), request); err != nil {
				return facts, "", fmt.Errorf("inspection: the verifier prompt's request: %w", err)
			}
		}
	}
	change := request.GetScope().GetChange()
	receiver := request.GetRequest().GetReceiver()
	facts.Candidate = receiver.GetScope().GetCandidate()
	// Integration and release can have the same candidate and no task.
	// The inventory ID starts with the immutable stage key.
	facts.Stage, _, _ = strings.Cut(receiver.GetConsumerId(), "/")
	facts.TaskVersion, facts.TaskTry = receiver.GetTaskVersion(), receiver.GetTaskTry()
	if facts.Snapshot == "" || change == "" || facts.Candidate == "" {
		return facts, change, errors.New("inspection: the verifier prompt pins no snapshot, Change and receiver")
	}
	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, "git", "rev-parse", "--verify", facts.Candidate+"^{tree}")
	cmd.Dir = repo
	cmd.Env = append(os.Environ(), "GIT_NO_REPLACE_OBJECTS=1")
	cmd.Stdout = &out
	if err := childproc.Run(cmd); err != nil {
		return facts, change, fmt.Errorf("inspection: resolve the candidate's tree: %w", err)
	}
	facts.Tree = strings.TrimSpace(out.String())
	return facts, change, nil
}

// inspectionProofGet runs one inspection: the session's own proof_get, under t's session, with input. It records the
// answer as the end of the ask started.
func inspectionProofGet(ctx context.Context, rec journeys.Recorder, t *turn, started string, input []byte) error {
	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, inspectionOrrery, "tool", "proof_get")
	cmd.Env = append(os.Environ(), protocol.EnvSession+"="+t.Caller)
	cmd.Stdin = bytes.NewReader(input)
	cmd.Stdout = &out
	err := childproc.Run(cmd)
	end := journeys.Event{
		Source: "peer", Kind: journeys.Tool, Name: inspectionAsk, Phase: "end", Cause: started, Outcome: "ok",
		Role: t.role, Attempt: t.Attempt, Host: t.Host, Data: bytes.TrimSpace(out.Bytes()),
	}
	if err != nil {
		end.Outcome = "failed"
	}
	rec.Emit(end)
	if err != nil {
		return fmt.Errorf("inspection: proof_get: %w", err)
	}
	return nil
}

// inspectionHolding counts the inspections the gate holds in events.
func inspectionHolding(events []journeys.Event) int {
	n := 0
	for _, e := range events {
		if e.Source != inspectionGate || e.Kind != journeys.Barrier {
			continue
		}
		switch e.Phase {
		case "hold":
			n++
		case "leave":
			n--
		}
	}
	return n
}

// inspectionReadDelivery has the registered owner device read the delivery's design over the public API.
func inspectionReadDelivery(ctx context.Context, rt *runtime, rec journeys.Recorder) error {
	e := journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: inspectionDeviceRead, Phase: "start"}
	e.Cause, e.Phase, e.Outcome = rec.Emit(e).ID, "end", "failed"
	res, err := rt.client.Delivery.Get(ctx, connect.NewRequest(&v1.DeliveryGetRequest{Design: director.DesignID}))
	if err == nil {
		e.Outcome, e.Data = "ok", []byte(res.Msg.GetRecord().GetDesign())
	}
	rec.Emit(e)
	if err != nil {
		return fmt.Errorf("inspection: device read: %w", err)
	}
	return nil
}

// inspectionDispatchWork dispatches unrelated work, resolving the project folder, through the controller's Hosts
// route to inspectionHost.
func inspectionDispatchWork(ctx context.Context, rt *runtime, rec journeys.Recorder) error {
	e := journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: inspectionDispatch, Phase: "start"}
	e.Cause, e.Phase, e.Outcome = rec.Emit(e).ID, "end", "failed"
	hosts := fleetv1connect.NewHostsClient(cli.SessionHTTPClient(rt.Socket()), cli.SessionBaseURL)
	work := &fleetpb.Work{Kind: &fleetpb.Work_CheckFolder{CheckFolder: &fleetpb.CheckFolder{Dir: rt.Repo}}}
	res, err := hosts.Call(ctx, connect.NewRequest(&fleetpb.HostsCallRequest{Host: inspectionHost, Work: work}))
	if err == nil && !res.Msg.GetResult().GetOk() {
		err = fmt.Errorf("%s did not run the work", inspectionHost)
	}
	if err == nil {
		e.Outcome, e.Host = "ok", inspectionHost
	}
	rec.Emit(e)
	if err != nil {
		return fmt.Errorf("inspection: dispatch: %w", err)
	}
	return nil
}

// inspectionRequired names the checks inspectionChecks reports, each exactly once.
func inspectionRequired() []string {
	return []string{inspectionHeldCheck, inspectionReadCheck, inspectionDispatchCheck, inspectionCurrentCheck}
}

// inspectionChecks judges the inspection events among a delivery's events.
func inspectionChecks(events []journeys.Event) []journeys.Check {
	s := inspectionScan(events)
	return []journeys.Check{
		{Name: inspectionHeldCheck, Pass: s.held()},
		{Name: inspectionReadCheck, Pass: s.independent(s.reads, func(e journeys.Event) bool {
			return string(e.Data) == director.DesignID
		})},
		{Name: inspectionDispatchCheck, Pass: s.independent(s.dispatches, func(e journeys.Event) bool {
			return e.Host == inspectionHost
		})},
		{Name: inspectionCurrentCheck, Pass: s.current()},
	}
}

// inspectionSpans are the positions of one kind of start and end events.
type inspectionSpans struct{ starts, ends []int }

// add records the event at i. Any phase but start counts as an end, so a phase the hook never records is a stray end
// that fails the check it belongs to.
func (s *inspectionSpans) add(i int, phase string) {
	if phase == "start" {
		s.starts = append(s.starts, i)
		return
	}
	s.ends = append(s.ends, i)
}

// inspectionEvents is the positions of the inspection events in a delivery's events, in order.
type inspectionEvents struct {
	events              []journeys.Event
	asks                inspectionSpans
	reads, dispatches   inspectionSpans
	holds, releases     []int
	strayGate, barriers []int
	facts               []int
}

func inspectionScan(events []journeys.Event) inspectionEvents {
	s := inspectionEvents{events: events}
	for i, e := range events {
		switch e.Name {
		case inspectionAsk:
			s.asks.add(i, e.Phase)
		case inspectionGate:
			switch {
			case e.Source != inspectionGate || e.Kind != journeys.Barrier:
				s.strayGate = append(s.strayGate, i)
			case e.Phase == "hold":
				s.holds = append(s.holds, i)
			case e.Phase == "release":
				s.releases = append(s.releases, i)
			default:
				// A leave, or any other gate event, means a held inspection did not stay held until the release.
				s.strayGate = append(s.strayGate, i)
			}
		case inspectionHeld:
			s.barriers = append(s.barriers, i)
		case inspectionDeviceRead:
			s.reads.add(i, e.Phase)
		case inspectionDispatch:
			s.dispatches.add(i, e.Phase)
		case inspectionExpected:
			s.facts = append(s.facts, i)
		}
	}
	return s
}

// met is the position of the owner's met barrier, or -1.
func (s inspectionEvents) met() int {
	for _, i := range s.barriers {
		if e := s.events[i]; e.Source == "owner" && e.Kind == journeys.Barrier && e.Phase == "met" {
			return i
		}
	}
	return -1
}

// released is the position of the gate's first release, or -1.
func (s inspectionEvents) released() int {
	if len(s.releases) == 0 {
		return -1
	}
	return s.releases[0]
}

// held passes when the verifier asked inspectionCount inspections from one process, the gate held each of them
// before the owner's barrier counted them, nothing left the gate, and one release came after the barrier and before
// any answer.
func (s inspectionEvents) held() bool {
	if len(s.asks.starts) != inspectionCount || len(s.holds) != inspectionCount || len(s.releases) != 1 ||
		len(s.strayGate) != 0 || len(s.barriers) != 1 {
		return false
	}
	m, r := s.barriers[0], s.releases[0]
	if barrier := s.events[m]; barrier.Source != "owner" || barrier.Kind != journeys.Barrier ||
		barrier.Phase != "met" || string(barrier.Data) != strconv.Itoa(len(s.holds)) || r < m {
		return false
	}
	attempt := s.events[s.asks.starts[0]].Attempt
	ordinals := map[string]bool{}
	for _, i := range s.asks.starts {
		e := s.events[i]
		if e.Source != "peer" || e.Kind != journeys.Tool || e.Role != "verifier" || e.Attempt == "" ||
			e.Attempt != attempt || len(e.Data) == 0 || ordinals[string(e.Data)] || i > m {
			return false
		}
		ordinals[string(e.Data)] = true
	}
	for _, i := range s.holds {
		if i > m {
			return false
		}
	}
	for _, i := range s.asks.ends {
		if i < r {
			return false
		}
	}
	return true
}

// independent passes when the owner's one span started after the barrier was met and ended, as answered wants and
// caused by that start, before the gate released.
func (s inspectionEvents) independent(span inspectionSpans, answered func(journeys.Event) bool) bool {
	m, r := s.met(), s.released()
	if m < 0 || r < 0 || len(span.starts) != 1 || len(span.ends) != 1 {
		return false
	}
	i, j := span.starts[0], span.ends[0]
	start, end := s.events[i], s.events[j]
	return start.Source == "owner" && end.Source == "owner" && start.Kind == journeys.Protocol &&
		end.Kind == journeys.Protocol && start.ID != "" && end.Cause == start.ID && end.Outcome == "ok" &&
		m < i && i < j && j < r && answered(end)
}

// current passes when the facts were recorded before the first ask, every ask has exactly one successful answer in
// its own process, each answer is the current comparisons page at the pinned snapshot, and the concurrent answers
// agree.
func (s inspectionEvents) current() bool {
	facts, pages, ok := s.answers()
	if !ok {
		return false
	}
	for _, page := range pages {
		if !inspectionCurrent(page, facts) || !proto.Equal(pages[0], page) {
			return false
		}
	}
	return true
}

// stale passes when every ask was answered as current requires, and each answer holds at least one receiver the
// delivery moved past beside the pinned receiver's own entries, every such receiver unavailable with no project data.
func (s inspectionEvents) stale() bool {
	facts, pages, ok := s.answers()
	if !ok {
		return false
	}
	for _, page := range pages {
		var pinned, past int
		for _, entry := range page.GetContext().GetEntries() {
			if inspectionPinnedReceiver(entry, facts) {
				pinned++
				continue
			}
			if entry.GetAvailability() != v1.ProofRecord_OUTCOME_UNAVAILABLE || entry.GetFact() != nil {
				return false
			}
			past++
		}
		if pinned == 0 || past == 0 {
			return false
		}
	}
	return true
}

// answers returns the recorded facts and each ask's answer page, in ask order. ok is false unless the facts were
// recorded before the first ask with a snapshot, candidate and tree, and every ask has exactly one successful answer
// in its own process that decodes as a proof page.
func (s inspectionEvents) answers() (inspectionFacts, []*v1.ProofsGetResponse, bool) {
	var facts inspectionFacts
	if len(s.facts) != 1 || len(s.asks.starts) == 0 || len(s.asks.ends) != len(s.asks.starts) ||
		s.facts[0] > s.asks.starts[0] {
		return facts, nil, false
	}
	recorded := s.events[s.facts[0]]
	if recorded.Source != "observer" || recorded.Kind != journeys.Command || recorded.Phase != "end" ||
		recorded.Outcome != "ok" || json.Unmarshal(recorded.Data, &facts) != nil ||
		facts.Snapshot == "" || facts.Candidate == "" || facts.Tree == "" {
		return facts, nil, false
	}
	answered := map[string]int{}
	for _, j := range s.asks.ends {
		cause := s.events[j].Cause
		if _, again := answered[cause]; again {
			return facts, nil, false
		}
		answered[cause] = j
	}
	pages := make([]*v1.ProofsGetResponse, 0, len(s.asks.starts))
	for _, i := range s.asks.starts {
		ask := s.events[i]
		j, found := answered[ask.ID]
		if !found || ask.ID == "" {
			return facts, nil, false
		}
		answer := s.events[j]
		if j < i || answer.Source != ask.Source || answer.Kind != journeys.Tool || answer.Attempt != ask.Attempt ||
			answer.Outcome != "ok" {
			return facts, nil, false
		}
		page := new(v1.ProofsGetResponse)
		if protojson.Unmarshal(answer.Data, page) != nil {
			return facts, nil, false
		}
		pages = append(pages, page)
	}
	return facts, pages, true
}

// inspectionPinnedReceiver reports whether entry is the pinned receiver's: its candidate at the pinned task version
// and try. Replanning a failed baseline can leave an older task at the same commit, which is a receiver moved past.
func inspectionPinnedReceiver(entry *v1.ProofsGetResponse_Entry, facts inspectionFacts) bool {
	c := entry.GetConsumer()
	stage, _, _ := strings.Cut(c.GetConsumerId(), "/")
	return (facts.Stage == "" || stage == facts.Stage) && c.GetScope().GetCandidate() == facts.Candidate &&
		c.GetTaskVersion() == facts.TaskVersion &&
		c.GetTaskTry() == facts.TaskTry
}

// inspectionStaleChecked judges inspectionStaleCheck among a delivery's events, for a case whose delivery really
// replaces an attempt before its live inspection.
func inspectionStaleChecked(events []journeys.Event) journeys.Check {
	return journeys.Check{Name: inspectionStaleCheck, Pass: inspectionScan(events).stale()}
}

// inspectionCurrent passes a comparisons page at the pinned snapshot that compares the receiver candidate, at the tree
// real git resolved, against both the original and the stored base with a diff each. A receiver the delivery moved
// past may appear beside it only as unavailable, with no project data.
func inspectionCurrent(page *v1.ProofsGetResponse, facts inspectionFacts) bool {
	if page.GetSnapshot() != facts.Snapshot ||
		page.GetContext().GetAvailability() != v1.ProofRecord_OUTCOME_SUCCEEDED {
		return false
	}
	var original, stored int
	for _, entry := range page.GetContext().GetEntries() {
		if !inspectionPinnedReceiver(entry, facts) {
			if entry.GetAvailability() != v1.ProofRecord_OUTCOME_UNAVAILABLE || entry.GetFact() != nil {
				return false
			}
			continue
		}
		var cmp *v1.ProofsGetResponse_Comparison
		switch fact := entry.GetFact().(type) {
		case *v1.ProofsGetResponse_Entry_OriginalBase:
			cmp = fact.OriginalBase
			original++
		case *v1.ProofsGetResponse_Entry_StoredBase:
			cmp = fact.StoredBase
			stored++
		default:
			return false
		}
		if entry.GetAvailability() != v1.ProofRecord_OUTCOME_SUCCEEDED || cmp.GetBase() == "" || cmp.Diff == nil ||
			cmp.GetHead().GetCandidate() != facts.Candidate || cmp.GetHead().GetTree() != facts.Tree {
			return false
		}
	}
	return original > 0 && stored > 0
}
