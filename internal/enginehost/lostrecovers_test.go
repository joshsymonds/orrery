package enginehost

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/store"
)

// The notices a lost row on the controller's own host, home, and on the remote host, far, are sent with.
const (
	lostHomeReason  = "its holder ended with no exit record on home"
	lostHomeResumed = lostHomeReason + "; resumed it"
	lostFarReason   = "its holder ended with no exit record on far"
	// lostHomeEnded is how the holder of a lost home row ended when its process wrote "boom" to stderr.
	lostHomeEnded = "exit error: holder: no exit record on home\nstderr tail:\nboom"
	// lostVerdictReason is the reason the fake judge gives for the verdicts that tell the owner or wait.
	lostVerdictReason = "the host is busy"
)

// fakeLossJudge is a LossJudge that answers with the verdict and error the test sets before the loss. Each call sends its
// facts on asked, so the test waits on the call rather than on a clock.
type fakeLossJudge struct {
	verdict LossVerdict
	err     error
	asked   chan LossFacts
}

// newFakeLossJudge returns a judge that has been asked nothing.
func newFakeLossJudge() *fakeLossJudge {
	return &fakeLossJudge{asked: make(chan LossFacts, 4)}
}

// JudgeLoss sends facts on asked, and returns the verdict and error the test set.
func (j *fakeLossJudge) JudgeLoss(_ context.Context, facts LossFacts) (LossVerdict, error) {
	j.asked <- facts
	return j.verdict, j.err
}

// loadReading is one answer of the fake host load: a load, or the error its read fails with.
type loadReading struct {
	load node.Load
	err  error
}

// fakeHostLoad answers each HostLoad call with the next reading the test queued. A call with none queued fails, so a call
// the test did not expect shows as a failed read rather than as a hang. It counts the calls.
type fakeHostLoad struct {
	mu       sync.Mutex
	readings []loadReading
	calls    int
}

// HostLoad answers with the next queued reading.
func (h *fakeHostLoad) HostLoad(_ context.Context, _ string) (node.Load, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.calls++
	if len(h.readings) == 0 {
		return node.Load{}, errors.New("no reading queued")
	}
	reading := h.readings[0]
	h.readings = h.readings[1:]
	return reading.load, reading.err
}

// queue adds readings to answer the calls after the ones queued before.
func (h *fakeHostLoad) queue(readings ...loadReading) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.readings = append(h.readings, readings...)
}

// count returns how many calls HostLoad has answered.
func (h *fakeHostLoad) count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.calls
}

// fakeTimer is a timer the manager armed on the fake clock: its duration, the function it calls once the duration passes,
// and whether the test has taken it.
type fakeTimer struct {
	d     time.Duration
	fire  func()
	taken bool
}

// fakeClock arms no timer by itself. Each AfterFunc call records its timer, and the test takes a timer of a duration and
// fires it when it chooses. The manager also arms each session's idle deadline on it, a timer of ten minutes that these
// tests never fire.
type fakeClock struct {
	mu     sync.Mutex
	timers []*fakeTimer
	armed  chan struct{}
}

// newFakeClock returns a clock with no timer armed.
func newFakeClock() *fakeClock {
	return &fakeClock{armed: make(chan struct{}, 1)}
}

// AfterFunc records a timer of d that calls f, and returns the stop of a timer that never runs.
func (c *fakeClock) AfterFunc(d time.Duration, f func()) func() bool {
	c.mu.Lock()
	c.timers = append(c.timers, &fakeTimer{d: d, fire: f})
	c.mu.Unlock()
	select {
	case c.armed <- struct{}{}:
	default:
	}
	return func() bool { return true }
}

// waitTimer waits until a timer of d is armed that the test has not taken, takes it, and returns it. It waits on the
// clock's signal, so it has no deadline of its own.
func (c *fakeClock) waitTimer(d time.Duration) *fakeTimer {
	for {
		c.mu.Lock()
		for _, timer := range c.timers {
			if timer.d == d && !timer.taken {
				timer.taken = true
				c.mu.Unlock()
				return timer
			}
		}
		c.mu.Unlock()
		<-c.armed
	}
}

// armedCount returns how many timers of d the manager has armed, taken or not. It does not wait.
func (c *fakeClock) armedCount(d time.Duration) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, timer := range c.timers {
		if timer.d == d {
			n++
		}
	}
	return n
}

// The names the lost-session tests give the controller, which runs no session, and the remote host whose reach the test
// sets, and the Claude session their rows run on.
const (
	hostBackHome   = "home"
	hostBackFar    = "far"
	hostBackClaude = "session_1"
)

// hostBackHost is the remote host the lost-session tests run sessions on. It is a holderhost.Local, so a session runs
// for real under its holder, and its reach is the test's to set: Flip sets it and closes the channel the last Reach
// returned, as a change of the host's reach does.
type hostBackHost struct {
	*holderhost.Local
	mu        sync.Mutex
	reachable bool
	changed   chan struct{}
}

// Reach reports the reach the test set, and the channel that closes at the next Flip.
func (h *hostBackHost) Reach() (bool, <-chan struct{}) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.reachable, h.changed
}

// Flip sets the reach of the host to reachable, and closes the channel the last Reach returned.
func (h *hostBackHost) Flip(reachable bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.reachable = reachable
	close(h.changed)
	h.changed = make(chan struct{})
}

// hostBackSink records the notices the owner is sent, and signals each one as it arrives, so a test waits on the signal
// rather than on a clock.
type hostBackSink struct {
	*fakeSink
	signal chan struct{}
}

// Notify records notice, and signals it.
func (s *hostBackSink) Notify(ctx context.Context, notice Notice) {
	s.fakeSink.Notify(ctx, notice)
	select {
	case s.signal <- struct{}{}:
	default:
	}
}

// waitNotice waits until the owner has been sent a notice whose body is body, and returns the notices sent so far.
func waitNotice(t *testing.T, sink *hostBackSink, body string) []Notice {
	t.Helper()
	for {
		sink.mu.Lock()
		notices := slices.Clone(sink.notices)
		sink.mu.Unlock()
		if slices.ContainsFunc(notices, func(n Notice) bool { return n.Body == body }) {
			return notices
		}
		<-sink.signal
	}
}

// noticesWithBody counts the notices whose body is body.
func noticesWithBody(notices []Notice, body string) int {
	n := 0
	for _, notice := range notices {
		if notice.Body == body {
			n++
		}
	}
	return n
}

// lostRig is a manager named hostBackHome whose remote host hostBackFar runs sessions for real, with the LossJudge,
// HostLoad and AfterFunc the test gives it. Its writer applies to store, and the notices it sends go to sink.
type lostRig struct {
	manager *Manager
	applier *noExitApplier
	store   *store.Store
	path    string
	far     *hostBackHost
	sink    *hostBackSink
	judge   *fakeLossJudge
	loads   *fakeHostLoad
	clock   *fakeClock
}

// newLostRig returns a rig whose far host reads reachable at the start.
func newLostRig(t *testing.T) lostRig {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	claude := fakeClaudePath(t)
	environ := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()}
	far := &hostBackHost{
		Local: holderhost.NewLocal(holderhost.LocalConfig{
			Shell: sh, Claude: claude, Environ: environ, StateDir: holderRoot(t), CronHook: true,
		}),
		reachable: true,
		changed:   make(chan struct{}),
	}
	s, path := openStore(t)
	applier := &noExitApplier{store: s, signal: make(chan struct{}, 1)}
	writer := NewWriter(WriterConfig{Applier: applier})
	startRun(t, writer)
	sink := &hostBackSink{fakeSink: &fakeSink{}, signal: make(chan struct{}, 1)}
	rig := lostRig{
		applier: applier, store: s, path: path, far: far, sink: sink,
		judge: newFakeLossJudge(), loads: &fakeHostLoad{}, clock: newFakeClock(),
	}
	rig.manager = newHostedManager(t, Config{
		Shell:     sh,
		Claude:    claude,
		Environ:   environ,
		HostName:  hostBackHome,
		Hosts:     map[string]holderhost.Host{hostBackFar: far},
		Writer:    writer,
		Now:       fixedClock,
		Notifier:  sink,
		Store:     s,
		LossJudge: rig.judge,
		HostLoad:  rig.loads.HostLoad,
		AfterFunc: rig.clock.AfterFunc,
	})
	t.Cleanup(rig.manager.Close)
	return rig
}

// noExit returns the applier and store path of the rig as the no-exit-record helpers read them.
func (r lostRig) noExit() noExitRig {
	return noExitRig{applier: r.applier, path: r.path}
}

// addLostRow adds the working engine row of chosenID on host in dir, with the Claude session hostBackClaude, as a turn
// that runs there leaves it.
func addLostRow(t *testing.T, rig lostRig, host, dir string) {
	t.Helper()
	claude := hostBackClaude
	ops := []store.EngineOp{
		store.EngineAdd{ID: chosenID, Dir: dir, State: "working", Host: host},
		store.EngineLaunch{ID: chosenID},
		store.EngineSet{ID: chosenID, Changes: store.EngineChanges{ClaudeSession: &claude}},
	}
	if err := rig.store.ApplyEngine(t.Context(), ops, fixedClock()); err != nil {
		t.Fatalf("add session %s: %v", chosenID, err)
	}
}

// addReply stores the conversation chosenID's judge is shown from: the main conversation's reply, which is the row's
// latest reply, then a tool call and a subagent's text, which are not.
func addReply(t *testing.T, rig lostRig) {
	t.Helper()
	ops := []store.EngineOp{
		store.EngineBlock{ID: chosenID, Kind: "text", Role: "assistant", Text: "I will fix it"},
		store.EngineBlock{ID: chosenID, Kind: "tool_call", Role: "assistant", Name: "Bash", Input: "{}"},
		store.EngineBlock{ID: chosenID, Kind: "text", Role: "assistant", ParentToolUseID: "tool-1", Text: "subagent"},
	}
	if err := rig.store.ApplyEngine(t.Context(), ops, fixedClock()); err != nil {
		t.Fatalf("store the reply of session %s: %v", chosenID, err)
	}
}

// loseWith ends the process of live, the session of chosenID, with the exit error err and the stderr stderr, as the pump
// records the exit.
func loseWith(t *testing.T, m *Manager, live *liveSession, err error, stderr string) {
	t.Helper()
	exit := session.Line{Events: []session.Event{session.Exited{ExitErr: err, Stderr: stderr}}}
	m.recordLine(t.Context(), live, newRecorder(chosenID), exit, "")
}

// endedPump returns a channel that is closed, as the done channel of a session whose pump has ended is.
func endedPump() chan struct{} {
	done := make(chan struct{})
	close(done)
	return done
}

// seedResumed leaves chosenID in the state an earlier loss resume leaves it in: its resume prompt is the row's last prompt,
// and the manager remembers that it resumed the row, with no turn of its session ended since. The next loss of the row is
// then one the judge decides.
func seedResumed(t *testing.T, rig lostRig) {
	t.Helper()
	ops := []store.EngineOp{store.EnginePrompt{ID: chosenID, Text: resumePrompt, WriteID: "resume-seed"}}
	if err := rig.store.ApplyEngine(t.Context(), ops, fixedClock()); err != nil {
		t.Fatalf("store the resume prompt of session %s: %v", chosenID, err)
	}
	rig.manager.mu.Lock()
	defer rig.manager.mu.Unlock()
	rig.manager.lostResumed[chosenID] = false
}

// setWorking makes chosenID working again, as a turn that its Claude session starts by itself does, with no prompt of the
// owner's.
func setWorking(t *testing.T, rig lostRig) {
	t.Helper()
	working := "working"
	ops := []store.EngineOp{store.EngineSet{ID: chosenID, Changes: store.EngineChanges{State: &working}}}
	if err := rig.store.ApplyEngine(t.Context(), ops, fixedClock()); err != nil {
		t.Fatalf("set session %s working: %v", chosenID, err)
	}
}

// resumesSent counts the prompts of resumePrompt the writer has stored for chosenID: the resumes the manager sent. A batch
// the store refused stores nothing, so it is not counted. A launch resets the holder's prompts, so the store's list would
// not show every resume; the writes do.
func resumesSent(rig lostRig) int {
	rig.applier.mu.Lock()
	defer rig.applier.mu.Unlock()
	n := 0
	for _, result := range rig.applier.results {
		if result.err != nil {
			continue
		}
		for _, op := range result.ops {
			if isPromptOf(resumePrompt)(op) {
				n++
			}
		}
	}
	return n
}

// waitResumePrompts waits until the writer has stored at least n resumes of chosenID. It waits on the applier's signal, so
// it has no deadline of its own.
func waitResumePrompts(rig lostRig, n int) {
	for resumesSent(rig) < n {
		<-rig.applier.signal
	}
}

// waitNoticeCount waits until the owner has been sent at least n notices whose body is body. It waits on the sink's
// signal, so it has no deadline of its own.
func waitNoticeCount(t *testing.T, sink *hostBackSink, body string, n int) {
	t.Helper()
	for {
		sink.mu.Lock()
		notices := slices.Clone(sink.notices)
		sink.mu.Unlock()
		if noticesWithBody(notices, body) >= n {
			return
		}
		<-sink.signal
	}
}

// isTurnEnd reports whether op ends a turn of chosenID.
func isTurnEnd(op store.EngineOp) bool {
	end, ok := op.(store.EngineTurnEnded)
	return ok && end.ID == chosenID
}

// isPromptOf reports whether op is a prompt of text sent to chosenID.
func isPromptOf(text string) func(store.EngineOp) bool {
	return func(op store.EngineOp) bool {
		prompt, ok := op.(store.EnginePrompt)
		return ok && prompt.ID == chosenID && prompt.Text == text
	}
}

// wantFacts fails unless the facts the judge was given are want.
func wantFacts(t *testing.T, got, want LossFacts) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("loss facts = %+v, want %+v", got, want)
	}
}

func TestLostRecoversResumesAtOnce(t *testing.T) {
	t.Parallel()
	rig := newLostRig(t)
	dir := t.TempDir()
	addLostRow(t, rig, hostBackHome, dir)
	live := readoptLive(t, &fakeProcess{})
	live.dir = dir
	// The pump is open until the test has seen the loss stored, so the resume that follows it starts from the lost row.
	live.done = make(chan struct{})

	loseWith(t, rig.manager, live, &holder.NoExitRecordError{Host: hostBackHome}, "")
	waitEnded(t, rig.noExit(), stateLost, lostHomeReason)
	close(live.done)

	waitApplied(t, rig.applier, "the resume prompt", isPromptOf(resumePrompt))
	waitNotice(t, rig.sink, lostHomeResumed)
	// The first loss is one notice, the resume's, and no judge is asked of it.
	onlyNotice(t, rig.sink.fakeSink, dir, stateLost, lostHomeResumed)
	if n := resumesSent(rig); n != 1 {
		t.Fatalf("resumes sent = %d, want 1", n)
	}
	if n := len(rig.judge.asked); n != 0 {
		t.Fatalf("the judge was asked %d times about a first loss, want none", n)
	}
}

func TestLostRecoversAgainAfterTurn(t *testing.T) {
	t.Parallel()
	rig := newLostRig(t)
	dir := t.TempDir()
	addLostRow(t, rig, hostBackHome, dir)
	live := readoptLive(t, &fakeProcess{})
	live.dir = dir
	// The pump is open until the test has seen the loss stored, so the resume that follows it starts from the lost row.
	live.done = make(chan struct{})

	loseWith(t, rig.manager, live, &holder.NoExitRecordError{Host: hostBackHome}, "")
	waitEnded(t, rig.noExit(), stateLost, lostHomeReason)
	close(live.done)

	waitResumePrompts(rig, 1)
	waitNoticeCount(t, rig.sink, lostHomeResumed, 1)

	// The resumed session answers its prompt, and the pump records the turn's end before the store holds it.
	waitApplied(t, rig.applier, "the turn end of the resumed session", isTurnEnd)
	// The session starts a turn of its own, so the row is working again when the second loss finds it. No prompt of the
	// owner's is sent, so the resume prompt is still the row's last.
	setWorking(t, rig)
	second := readoptLive(t, &fakeProcess{})
	second.dir = dir
	second.done = endedPump()

	loseWith(t, rig.manager, second, &holder.NoExitRecordError{Host: hostBackHome}, "")

	waitResumePrompts(rig, 2)
	waitNoticeCount(t, rig.sink, lostHomeResumed, 2)
	if n := len(rig.judge.asked); n != 0 {
		t.Fatalf("the judge was asked %d times, but a turn ended since the last resume, want none", n)
	}
}

func TestLostRecoversJudgeResumeNow(t *testing.T) {
	t.Parallel()
	rig := newLostRig(t)
	dir := t.TempDir()
	addLostRow(t, rig, hostBackHome, dir)
	addReply(t, rig)
	seedResumed(t, rig)
	rig.judge.verdict = LossVerdict{Choice: LossResumeNow, Reason: "the holder lost only its child"}
	load := node.Load{LoadPercent: 70, MemoryPercent: 20}
	rig.loads.queue(loadReading{load: load})
	live := readoptLive(t, &fakeProcess{})
	live.dir = dir
	live.done = endedPump()

	loseWith(t, rig.manager, live, &holder.NoExitRecordError{Host: hostBackHome}, "boom\n")

	wantFacts(t, <-rig.judge.asked, LossFacts{
		Session: chosenID, Host: hostBackHome, Ended: lostHomeEnded, Load: load, Tail: []string{"I will fix it"},
	})
	waitApplied(t, rig.applier, "the resume prompt", isPromptOf(resumePrompt))
	waitNotice(t, rig.sink, lostHomeResumed)
	onlyNotice(t, rig.sink.fakeSink, dir, stateLost, lostHomeResumed)
	if n := resumesSent(rig); n != 1 {
		t.Fatalf("resumes sent = %d, want 1: the verdict's one resume", n)
	}
}

func TestLostRecoversJudgeWhenRoom(t *testing.T) {
	t.Parallel()
	rig := newLostRig(t)
	dir := t.TempDir()
	addLostRow(t, rig, hostBackHome, dir)
	seedResumed(t, rig)
	rig.judge.verdict = LossVerdict{
		Choice: LossResumeWhenRoom, MaxLoadPercent: 50, MaxMemoryPercent: 60, Reason: lostVerdictReason,
	}
	// The first reading is the judge's facts; then the room timer reads the host. The first reading is above the bounds,
	// the second is under both.
	rig.loads.queue(
		loadReading{load: node.Load{LoadPercent: 95, MemoryPercent: 40}},
		loadReading{load: node.Load{LoadPercent: 95, MemoryPercent: 40}},
		loadReading{load: node.Load{LoadPercent: 30, MemoryPercent: 40}},
	)
	live := readoptLive(t, &fakeProcess{})
	live.dir = dir
	live.done = endedPump()

	loseWith(t, rig.manager, live, &holder.NoExitRecordError{Host: hostBackHome}, "")
	<-rig.judge.asked
	waitNotice(t, rig.sink, lostVerdictReason)
	onlyNotice(t, rig.sink.fakeSink, dir, stateLost, lostVerdictReason)
	first := rig.clock.waitTimer(time.Minute)
	if first.d != time.Minute {
		t.Fatalf("room timer armed for %v, want one minute", first.d)
	}

	// The first reading is above the bounds, so the row stays lost and the next reading is taken one interval on.
	first.fire()
	second := rig.clock.waitTimer(time.Minute)
	if n := resumesSent(rig); n != 0 {
		t.Fatalf("resumes sent = %d while the host is above its bounds, want none", n)
	}

	second.fire()
	waitApplied(t, rig.applier, "the resume prompt", isPromptOf(resumePrompt))
	notices := waitNotice(t, rig.sink, lostHomeResumed)
	if n := noticesWithBody(notices, lostHomeResumed); n != 1 {
		t.Fatalf("resumed notices = %d, want exactly 1 in %+v", n, notices)
	}
	if n := rig.loads.count(); n != 3 {
		t.Fatalf("host load reads = %d, want 3: the judge's facts and two room readings", n)
	}
}

func TestLostRecoversJudgeTellsOwner(t *testing.T) {
	t.Parallel()
	rig := newLostRig(t)
	dir := t.TempDir()
	addLostRow(t, rig, hostBackHome, dir)
	seedResumed(t, rig)
	rig.judge.verdict = LossVerdict{Choice: LossTellOwner, Reason: "nothing on the machine explains the loss"}
	rig.loads.queue(loadReading{err: errors.New("the host does not report")})
	live := readoptLive(t, &fakeProcess{})
	live.dir = dir
	live.done = endedPump()

	loseWith(t, rig.manager, live, &holder.NoExitRecordError{Host: hostBackHome}, "")

	// The host's load could not be read, so the judge is told why.
	wantFacts(t, <-rig.judge.asked, LossFacts{
		Session: chosenID,
		Host:    hostBackHome,
		Ended:   "exit error: holder: no exit record on home\nstderr tail:\n(none)",
		LoadErr: "read load of host home: the host does not report",
	})
	const reason = "nothing on the machine explains the loss"
	waitNotice(t, rig.sink, reason)
	onlyNotice(t, rig.sink.fakeSink, dir, stateLost, reason)
	if n := rig.clock.armedCount(time.Minute); n != 0 {
		t.Fatalf("room timers armed = %d, want none: the owner was told, nothing waits", n)
	}
	if n := resumesSent(rig); n != 0 {
		t.Fatalf("resumes sent = %d, want none: the owner is told, and the row is not resumed", n)
	}
}

func TestLostRecoversJudgeErrorTellsOwner(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		// judged is whether the rig has a judge; a judge that is asked fails with judgeErr.
		judged   bool
		judgeErr error
		// why is the error the owner's notice gives for the missing verdict.
		why string
	}{
		{name: "failed judge call", judged: true, judgeErr: errors.New("the judge is unreachable"),
			why: "the judge is unreachable"},
		{name: "no judge", judged: false, why: "no loss judge is configured"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rig := newLostRig(t)
			dir := t.TempDir()
			addLostRow(t, rig, hostBackHome, dir)
			seedResumed(t, rig)
			rig.judge.err = tc.judgeErr
			if !tc.judged {
				rig.manager.lossJudge = nil
			}
			live := readoptLive(t, &fakeProcess{})
			live.dir = dir
			live.done = endedPump()

			loseWith(t, rig.manager, live, &holder.NoExitRecordError{Host: hostBackHome}, "boom\n")

			// The owner is told the loss with how its holder ended, and why there is no verdict.
			body := lostHomeReason + "; " + lostHomeEnded + "; the loss judge gave no verdict: " + tc.why
			waitNotice(t, rig.sink, body)
			onlyNotice(t, rig.sink.fakeSink, dir, stateLost, body)
			if n := resumesSent(rig); n != 0 {
				t.Fatalf("resumes sent = %d, want none: no verdict resumes nothing", n)
			}
		})
	}
}

// TestLostRecoversResumesOnUnreachableHost checks that the first loss of a session whose host reads unreachable by the end
// of its pump is resumed: the resume is not refused for the host's reach, since its host work waits for the host. The
// owner is told the loss was resumed.
func TestLostRecoversResumesOnUnreachableHost(t *testing.T) {
	t.Parallel()
	rig := newLostRig(t)
	dir := t.TempDir()
	addLostRow(t, rig, hostBackFar, dir)
	live := readoptLive(t, &fakeProcess{})
	live.dir = dir
	live.done = make(chan struct{})

	loseWith(t, rig.manager, live, &holder.NoExitRecordError{Host: hostBackFar}, "")
	waitEnded(t, rig.noExit(), stateLost, lostFarReason)
	// The host reads unreachable before the pump ends, and the resume goes ahead all the same.
	rig.far.Flip(false)
	close(live.done)

	waitApplied(t, rig.applier, "the resume prompt", isPromptOf(resumePrompt))
	notices := waitNotice(t, rig.sink, resumedBodyOf(lostFarReason))
	if n := noticesWithBody(notices, resumedBodyOf(lostFarReason)); n != 1 {
		t.Fatalf("resumed notices = %d, want exactly 1 in %+v", n, notices)
	}
}

func TestLostRecoversResumeAndSay(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		act  func(ctx context.Context, m *Manager) error
		// sent is the prompt the owner's call stores, and resumes the number of resume prompts it adds.
		sent    string
		resumes int
	}{
		{name: "say", act: func(ctx context.Context, m *Manager) error {
			return m.Say(ctx, SayRequest{ID: chosenID, Text: "again"})
		}, sent: "again", resumes: 0},
		{name: "resume", act: func(ctx context.Context, m *Manager) error {
			return m.Resume(ctx, chosenID)
		}, sent: resumePrompt, resumes: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rig := newLostRig(t)
			dir := t.TempDir()
			addLostRow(t, rig, hostBackHome, dir)
			seedResumed(t, rig)
			rig.judge.verdict = LossVerdict{
				Choice: LossResumeWhenRoom, MaxLoadPercent: 50, MaxMemoryPercent: 60, Reason: lostVerdictReason,
			}
			rig.loads.queue(loadReading{load: node.Load{LoadPercent: 95, MemoryPercent: 40}})
			live := readoptLive(t, &fakeProcess{})
			live.dir = dir
			live.done = endedPump()

			loseWith(t, rig.manager, live, &holder.NoExitRecordError{Host: hostBackHome}, "")
			<-rig.judge.asked
			waitNotice(t, rig.sink, lostVerdictReason)
			timer := rig.clock.waitTimer(time.Minute)
			waitEnded(t, rig.noExit(), stateLost, lostHomeReason)

			// The owner's call ends the wait, and the call itself acts on the lost row.
			if err := tc.act(t.Context(), rig.manager); err != nil {
				t.Fatalf("owner's %s of lost session %s: %v", tc.name, chosenID, err)
			}
			waitApplied(t, rig.applier, "the owner's prompt", isPromptOf(tc.sent))

			// The ended wait's timer reads no load, so nothing resumes the row again.
			timer.fire()
			if n := rig.loads.count(); n != 1 {
				t.Fatalf("host load reads = %d after the owner's %s, want 1: the judge's facts only", n, tc.name)
			}
			if n := resumesSent(rig); n != tc.resumes {
				t.Fatalf("resumes sent = %d, want %d", n, tc.resumes)
			}
		})
	}
}

func TestLostRecoversStepNoJudge(t *testing.T) {
	t.Parallel()
	rig := newLostRig(t)
	dir := t.TempDir()
	addLostRow(t, rig, hostBackHome, dir)
	// The judge would be asked of this row if it were an engine session: its row was resumed before, and no turn ended.
	seedResumed(t, rig)
	rig.judge.verdict = LossVerdict{Choice: LossResumeNow, Reason: "resume"}
	live := readoptLive(t, &fakeProcess{})
	live.dir = dir
	live.done = endedPump()
	live.step = true
	observer := &stepObserver{}
	live.observer = observer

	loseWith(t, rig.manager, live, &holder.NoExitRecordError{Host: hostBackHome}, "")
	// Close waits for each judgement and resume the manager started, so the checks below see every one of them.
	rig.manager.Close()

	// The step's observer gets the loss as a stopped step does, and the planner judges it.
	observer.mu.Lock()
	exits := slices.Clone(observer.exits)
	observer.mu.Unlock()
	if want := []string{lostHomeReason}; !slices.Equal(exits, want) {
		t.Fatalf("step observer exits = %q, want %q", exits, want)
	}
	if n := len(rig.judge.asked); n != 0 {
		t.Fatalf("the judge was asked %d times about a step's loss, want none", n)
	}
	if got := rig.sink.got(); len(got) != 0 {
		t.Fatalf("notices of a step's loss = %+v, want none", got)
	}
	if n := rig.loads.count(); n != 0 {
		t.Fatalf("host load reads = %d for a step's loss, want none", n)
	}
}
