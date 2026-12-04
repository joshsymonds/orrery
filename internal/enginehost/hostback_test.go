package enginehost

import (
	"context"
	"os"
	"os/exec"
	"slices"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/store"
)

// The names the host-back tests give the controller, which runs no session, and the remote host whose reach the test
// sets.
const (
	hostBackHome = "home"
	hostBackFar  = "far"
	// hostBackReason is the body of the notice that tells the owner the far host went away during the turn, and
	// hostBackResumed the body of the notice that tells the owner the turn was resumed in its place.
	hostBackReason  = "the host far went away during the turn"
	hostBackResumed = "the host far went away during the turn; resumed it"
)

// hostBackHost is the remote host the host-back tests run sessions on. It is a holderhost.Local, so a session runs for
// real under its holder, and its reach is the test's to set: Flip sets it and closes the channel the last Reach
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

// hostBackRig is a manager named hostBackHome whose remote host hostBackFar runs sessions for real. Its writer applies
// to store, and the notices it sends go to sink.
type hostBackRig struct {
	manager *Manager
	applier *noExitApplier
	store   *store.Store
	path    string
	far     *hostBackHost
	sink    *hostBackSink
}

// newHostBackRig returns a rig whose far host reads reachable as reachable says.
func newHostBackRig(t *testing.T, reachable bool) hostBackRig {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	claude := fakeClaudePath(t)
	environ := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()}
	stateFar := holderRoot(t)
	far := &hostBackHost{
		Local: holderhost.NewLocal(holderhost.LocalConfig{
			Shell: sh, Claude: claude, Environ: environ, StateDir: stateFar, CronHook: true,
		}),
		reachable: reachable,
		changed:   make(chan struct{}),
	}
	s, path := openStore(t)
	applier := &noExitApplier{store: s, signal: make(chan struct{}, 1)}
	writer := NewWriter(WriterConfig{Applier: applier})
	startRun(t, writer)
	sink := &hostBackSink{fakeSink: &fakeSink{}, signal: make(chan struct{}, 1)}
	m := NewManager(Config{
		Shell:    sh,
		Claude:   claude,
		Environ:  environ,
		HostName: hostBackHome,
		Hosts:    map[string]holderhost.Host{hostBackFar: far},
		Writer:   writer,
		Now:      fixedClock,
		Notifier: sink,
		Store:    s,
	})
	t.Cleanup(m.Close)
	return hostBackRig{manager: m, applier: applier, store: s, path: path, far: far, sink: sink}
}

// noExit returns the applier and store path of the rig as the no-exit-record helpers read them.
func (r hostBackRig) noExit() noExitRig {
	return noExitRig{applier: r.applier, path: r.path}
}

// hostBackClaude is the Claude session the host-back rows run on.
const hostBackClaude = "session_1"

// addHostBackRow adds the working engine row of chosenID on the far host in dir, with the Claude session
// hostBackClaude, as a turn that runs there leaves it.
func addHostBackRow(t *testing.T, rig hostBackRig, dir string) {
	t.Helper()
	claude := hostBackClaude
	ops := []store.EngineOp{
		store.EngineAdd{ID: chosenID, Dir: dir, State: "working", Host: hostBackFar},
		store.EngineLaunch{ID: chosenID},
		store.EngineSet{ID: chosenID, Changes: store.EngineChanges{ClaudeSession: &claude}},
	}
	if err := rig.store.ApplyEngine(t.Context(), ops, fixedClock()); err != nil {
		t.Fatalf("add session %s: %v", chosenID, err)
	}
}

// addResumePrompt stores a prompt of the resume text for chosenID, sent after its launch, so the session's last prompt
// is resumePrompt.
func addResumePrompt(t *testing.T, rig hostBackRig) {
	t.Helper()
	ops := []store.EngineOp{store.EnginePrompt{ID: chosenID, Text: resumePrompt, WriteID: "resume-prompt"}}
	if err := rig.store.ApplyEngine(t.Context(), ops, fixedClock()); err != nil {
		t.Fatalf("store the resume prompt of session %s: %v", chosenID, err)
	}
}

// loseFar ends the process of live, the session of chosenID, with the exit error err, as its holder ends with no exit
// record. The line is recorded as the pump records it.
func loseFar(t *testing.T, rig hostBackRig, live *liveSession, err error) {
	t.Helper()
	exit := session.Line{Events: []session.Event{session.Exited{ExitErr: err}}}
	rig.manager.recordLine(t.Context(), live, newRecorder(chosenID), exit, "")
}

// isResumePrompt reports whether op is a prompt of resumePrompt sent to chosenID.
func isResumePrompt(op store.EngineOp) bool {
	prompt, ok := op.(store.EnginePrompt)
	return ok && prompt.ID == chosenID && prompt.Text == resumePrompt
}

// resumePromptsSent counts the prompts of resumePrompt the store holds for chosenID.
func resumePromptsSent(t *testing.T, rig hostBackRig) int {
	t.Helper()
	prompts, err := rig.store.HolderPrompts(t.Context(), chosenID)
	if err != nil {
		t.Fatalf("read prompts of session %s: %v", chosenID, err)
	}
	n := 0
	for _, p := range prompts {
		if p.Text == resumePrompt {
			n++
		}
	}
	return n
}

// hostPendingHas reports whether chosenID is pending on its host in m.
func hostPendingHas(m *Manager) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, pending := m.hostPending[chosenID]
	return pending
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

func TestHostBackResumesOnReach(t *testing.T) {
	t.Parallel()
	rig := newHostBackRig(t, false)
	dir := t.TempDir()
	addHostBackRow(t, rig, dir)
	live := readoptLive(t, &fakeProcess{})
	live.dir = dir

	loseFar(t, rig, live, &holder.NoExitRecordError{Host: hostBackFar})
	waitEnded(t, rig.noExit(), "interrupted", hostBackReason)
	// The owner is told of the interruption once the row is held on its host, so the host's return is watched by then.
	waitNotice(t, rig.sink, hostBackReason)

	rig.far.Flip(true)

	waitApplied(t, rig.applier, "the resume prompt", isResumePrompt)
	notices := waitNotice(t, rig.sink, hostBackResumed)
	if n := noticesWithBody(notices, hostBackResumed); n != 1 {
		t.Fatalf("resumed notices = %d, want exactly 1 in %+v", n, notices)
	}
	if n := resumePromptsSent(t, rig); n != 1 {
		t.Fatalf("resume prompts stored = %d, want 1", n)
	}
}

func TestHostBackResumesNotQuietOrRepeated(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		quiet    bool
		prompted bool
	}{
		{name: "quiet session", quiet: true},
		{name: "last prompt already the resume", prompted: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rig := newHostBackRig(t, false)
			dir := t.TempDir()
			addHostBackRow(t, rig, dir)
			if tc.prompted {
				addResumePrompt(t, rig)
			}
			if tc.quiet {
				rig.manager.mu.Lock()
				rig.manager.quiet[chosenID] = struct{}{}
				rig.manager.mu.Unlock()
			}
			live := readoptLive(t, &fakeProcess{})
			live.dir = dir

			loseFar(t, rig, live, &holder.NoExitRecordError{Host: hostBackFar})
			waitEnded(t, rig.noExit(), "interrupted", hostBackReason)
			notices := waitNotice(t, rig.sink, hostBackReason)

			if hostPendingHas(rig.manager) {
				t.Fatalf("session %s is pending on its host; it is not resumable, so it must stay interrupted",
					chosenID)
			}
			wantPrompts := 0
			if tc.prompted {
				wantPrompts = 1
			}
			if n := resumePromptsSent(t, rig); n != wantPrompts {
				t.Fatalf("resume prompts stored = %d, want %d", n, wantPrompts)
			}
			if n := noticesWithBody(notices, hostBackResumed); n != 0 {
				t.Fatalf("resumed notices = %d, want none in %+v", n, notices)
			}
		})
	}
}

func TestHostBackOwnerCallOnDownHostNotRefused(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		act  func(ctx context.Context, m *Manager) error
	}{
		{name: "say", act: func(ctx context.Context, m *Manager) error {
			return m.Say(ctx, SayRequest{ID: chosenID, Text: "again"})
		}},
		{name: "resume", act: func(ctx context.Context, m *Manager) error {
			return m.Resume(ctx, chosenID)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rig := newHostBackRig(t, false)
			dir := t.TempDir()
			addHostBackRow(t, rig, dir)
			live := readoptLive(t, &fakeProcess{})
			live.dir = dir

			loseFar(t, rig, live, &holder.NoExitRecordError{Host: hostBackFar})
			waitEnded(t, rig.noExit(), "interrupted", hostBackReason)
			waitNotice(t, rig.sink, hostBackReason)
			if !hostPendingHas(rig.manager) {
				t.Fatalf("session %s is not pending on its host after its loss", chosenID)
			}

			// The host reads unreachable, but the owner's call is not refused: its host work waits for the host, and the
			// call completes once the host answers. The owner's call then acts on the row, so it is no longer interrupted
			// and no longer pending on its host.
			if err := tc.act(t.Context(), rig.manager); err != nil {
				t.Fatalf("owner's %s on session %s while its host reads unreachable = %v, want it not refused",
					tc.name, chosenID, err)
			}
			if h := historyOf(t, rig.path, chosenID); h.State == stateInterrupted {
				t.Fatalf("row of %s after the owner's %s is still interrupted, want the call to act on it",
					chosenID, tc.name)
			}
			if hostPendingHas(rig.manager) {
				t.Fatalf("owner's %s left session %s pending on its host, want it dropped", tc.name, chosenID)
			}
		})
	}
}

// TestHostBackResumeNotRefusedWhileUnreachable checks that a resume held until the session's pump ends is not refused when
// its host reads unreachable by then: the resume's host work waits for the host, so the resume goes ahead, the owner is told
// it was resumed, and the row is not held pending on its host.
func TestHostBackResumeNotRefusedWhileUnreachable(t *testing.T) {
	t.Parallel()
	rig := newHostBackRig(t, true)
	dir := t.TempDir()
	addHostBackRow(t, rig, dir)
	live := readoptLive(t, &fakeProcess{})
	live.dir = dir
	// The session is live until its pump ends, so the test ends the pump by closing done. Until then the resume waits.
	live.done = make(chan struct{})

	// The host reads reachable when the exit is recorded, and unreachable once the pump has ended.
	loseFar(t, rig, live, &holder.NoExitRecordError{Host: hostBackFar, HostGone: true})
	waitEnded(t, rig.noExit(), "interrupted", hostBackReason)
	rig.far.Flip(false)
	close(live.done)

	waitApplied(t, rig.applier, "the resume prompt", isResumePrompt)
	notices := waitNotice(t, rig.sink, hostBackResumed)
	if n := noticesWithBody(notices, hostBackResumed); n != 1 {
		t.Fatalf("resumed notices = %d, want exactly 1 in %+v", n, notices)
	}
	if hostPendingHas(rig.manager) {
		t.Fatalf("session %s is pending on its host after its resume went ahead, want it resumed", chosenID)
	}
}
