package node

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/exectest"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/holderhost"
)

// followID is the id of the follow Work that the follow tests deliver.
const followID = "f1"

// echoScript is the child of the write tests. It reads the initialize request that the session writes to its stdin at launch,
// prints ready, and then echoes each line it reads from its stdin.
const echoScript = `read -r _; printf '%s\n' ready; while IFS= read -r line; do printf '%s\n' "$line"; done`

// capBurst is the number of zero bytes the cursor test's child writes once the test releases it. It is the holder's cap and more,
// so the holder must wait for a cursor's ack before it spools the line that follows the burst.
const capBurst = holder.DefaultCapBytes + 16<<20

// capReadyLine is the line the cursor test's child prints before the test releases it. The burst begins after it.
const capReadyLine = "ready\n"

// cappedScript returns the child of the cursor test. It reads the initialize request, prints ready, and waits on its stdin for
// the test's go. It then writes the burst, the line end, and waits on its stdin until the test stops it.
func cappedScript() string {
	return `read -r _; printf '%s\n' ready; read -r _; head -c ` + strconv.Itoa(capBurst) + ` /dev/zero; ` +
		`printf '%s\n' end; while IFS= read -r _; do :; done`
}

// followLocal returns the Local that the follow tests run their sessions on, whose claude is a shell script of script, and the
// state directory it keeps its holders in. Every session it holds is cleared when the test ends, as nodeLocal does.
func followLocal(t *testing.T, script string) (*holderhost.Local, string) {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	claude := filepath.Join(t.TempDir(), "claude")
	exectest.WriteFile(t, claude, []byte("#!/bin/sh\ntrap 'exit 0' QUIT\n"+script+"\n"), 0o700)
	stateDir := shortStateDir(t)
	local := holderhost.NewLocal(holderhost.LocalConfig{
		Shell:    sh,
		Claude:   claude,
		Environ:  []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()},
		StateDir: stateDir,
	})
	t.Cleanup(func() { clearSessions(t, local) })
	return local, stateDir
}

// followWork returns the follow Work of followID that follows the holder of session, from replay_from.
func followWork(session string, from int64) *fleetv1.Work {
	return &fleetv1.Work{Id: followID, Kind: &fleetv1.Work_Follow{Follow: &fleetv1.Follow{
		Session: session, ReplayFrom: from,
	}}}
}

// gateFollowWork returns the follow Work of followID that follows the gate whose holder directory is dir.
func gateFollowWork(dir string) *fleetv1.Work {
	return &fleetv1.Work{Id: followID, Kind: &fleetv1.Work_Follow{Follow: &fleetv1.Follow{Gate: true, HolderDir: dir}}}
}

// writeWork returns the write Work of answerID that writes data to the stdin of the follow of followID under the id write.
func writeWork(write, data string) *fleetv1.Work {
	return &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_Write{Write: &fleetv1.Write{
		Follow: followID, WriteId: write, Data: []byte(data),
	}}}
}

// cursorWork returns the cursor Work of answerID that tells the follow of followID what it has consumed.
func cursorWork(consumed, replayFrom int64) *fleetv1.Work {
	return &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_Cursor{Cursor: &fleetv1.Cursor{
		Follow: followID, Consumed: consumed, ReplayFrom: replayFrom,
	}}}
}

// followPushes is the push func of a follow test. It keeps each push in the order the follow made them, and answers the n-th
// push with reply, which a test sets. Without a reply each push is taken.
type followPushes struct {
	mu     sync.Mutex
	pushes []*fleetv1.Output
	waits  int
	reply  func(n int, out *fleetv1.Output) *fleetv1.ReportResponse
}

// push records out, and returns the response that reply gives it. An attach wait is a report, not a push of bytes, so it is only
// counted, and it is answered with nothing.
func (p *followPushes) push(_ context.Context, out *fleetv1.Output) (*fleetv1.ReportResponse, error) {
	if out.GetAttachWait() != nil {
		p.mu.Lock()
		p.waits++
		p.mu.Unlock()
		return &fleetv1.ReportResponse{}, nil
	}
	p.mu.Lock()
	n := len(p.pushes)
	p.pushes = append(p.pushes, out)
	p.mu.Unlock()
	if p.reply == nil {
		return &fleetv1.ReportResponse{}, nil
	}
	return p.reply(n, out), nil
}

// count returns how many pushes the follow has made.
func (p *followPushes) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.pushes)
}

// waitCount returns how many attach-wait reports the follow has made.
func (p *followPushes) waitCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.waits
}

// all returns the pushes the follow has made, in order.
func (p *followPushes) all() []*fleetv1.Output {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]*fleetv1.Output(nil), p.pushes...)
}

// runFollow runs agent.Follow on work in a goroutine, which pushes through pushes, and returns the channel its Result arrives on.
func runFollow(t *testing.T, agent *Agent, work *fleetv1.Work, pushes *followPushes) <-chan *fleetv1.Result {
	t.Helper()
	done := make(chan *fleetv1.Result, 1)
	go func() { done <- agent.Follow(t.Context(), work, pushes.push) }()
	return done
}

// wantStream fails the test unless outs are a stream of the follow followID from offset from whose bytes are want: each push
// starts where the one before it ended.
func wantStream(t *testing.T, outs []*fleetv1.Output, from int64, want string) {
	t.Helper()
	var got []byte
	next := from
	for _, out := range outs {
		if out.GetFollow() != followID || out.GetOffset() != next {
			t.Fatalf("push of follow %q at offset %d, want follow %s at offset %d",
				out.GetFollow(), out.GetOffset(), followID, next)
		}
		got = append(got, out.GetData()...)
		next += int64(len(out.GetData()))
	}
	if string(got) != want {
		t.Fatalf("pushed %q, want %q", got, want)
	}
}

// stopSession stops session on agent, and fails the test unless the stop is answered ok.
func stopSession(t *testing.T, agent *Agent, session string) {
	t.Helper()
	if res := call(t, agent, sessionWork("stop", session)); !res.GetOk() {
		t.Fatalf("stop %s: %v", session, res)
	}
}

// echoFollow is the push of an echo test. Each push extends the stdout that the follow has pushed so far, which only the
// follow's goroutine touches, and sends that stdout on pushed, so the test reads a copy and never the shared text.
type echoFollow struct {
	stdout string
	pushed chan string
}

// newEchoFollow returns an echoFollow with no stdout yet.
func newEchoFollow() *echoFollow {
	return &echoFollow{pushed: make(chan string, 256)}
}

// reply extends stdout with the bytes of out, and sends the stdout so far on pushed.
func (e *echoFollow) reply(_ int, out *fleetv1.Output) *fleetv1.ReportResponse {
	e.stdout += string(out.GetData())
	e.pushed <- e.stdout
	return &fleetv1.ReportResponse{}
}

// awaitStdout returns once the stdout the follow has pushed is want, which it reaches on a push.
func (e *echoFollow) awaitStdout(t *testing.T, want string) {
	t.Helper()
	for {
		got := <-e.pushed
		if got == want {
			return
		}
		if len(want) < len(got) {
			t.Fatalf("stdout %q, want %q", got, want)
		}
	}
}

// TestSessionOutputPushedTender follows a launched session from offset 0. The pushes name the follow, start where the one before
// them ended, and carry every byte the child wrote. Ending the follow leaves the session running.
func TestSessionOutputPushedTender(t *testing.T) {
	local, stateDir := nodeLocal(t)
	agent := newKeptAgent(t, local, stateDir)
	launchKeptSession(t, agent, "pushed")

	want := firstLine + secondLine
	pushes := &followPushes{}
	seen := make(chan struct{})
	total := 0
	pushes.reply = func(_ int, out *fleetv1.Output) *fleetv1.ReportResponse {
		total += len(out.GetData())
		if total == len(want) {
			close(seen)
		}
		return &fleetv1.ReportResponse{}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan *fleetv1.Result, 1)
	go func() { done <- agent.Follow(ctx, followWork("pushed", 0), pushes.push) }()
	<-seen
	cancel()
	if res := <-done; res.GetOk() {
		t.Fatalf("follow ended by its cancel = %v, want a failed Result", res)
	}
	wantStream(t, pushes.all(), 0, want)
	if live, err := holder.Live(v2HolderDir(stateDir, "pushed")); err != nil || !live {
		t.Fatalf("holder live after its follow ended = %v, %v, want the session still running", live, err)
	}
}

// TestSessionOutputPushedTenderGap answers the first push with need one byte past its offset. The follow re-attaches there, so the
// next push starts at that offset, and the bytes from it on are the child's.
func TestSessionOutputPushedTenderGap(t *testing.T) {
	local, stateDir := nodeLocal(t)
	agent := newKeptAgent(t, local, stateDir)
	launchKeptSession(t, agent, "gapped")

	want := firstLine + secondLine
	pushes := &followPushes{}
	var need int64
	seen := make(chan struct{})
	accepted := 0
	pushes.reply = func(n int, out *fleetv1.Output) *fleetv1.ReportResponse {
		if n == 0 {
			need = out.GetOffset() + 1
			return &fleetv1.ReportResponse{Need: need}
		}
		accepted += len(out.GetData())
		if accepted == len(want)-int(need) {
			close(seen)
		}
		return &fleetv1.ReportResponse{}
	}
	done := runFollow(t, agent, followWork("gapped", 0), pushes)
	<-seen
	stopSession(t, agent, "gapped")
	res := <-done
	if !res.GetOk() || !exitStopped(res.GetFollow()) {
		t.Fatalf("follow = %v, want ok with the exit record of a stopped child", res)
	}
	outs := pushes.all()
	wantStream(t, outs[1:], need, want[need:])
}

// A restarted node can push the whole tail to the old feed before its first
// cursor arrives. The replacement reader needs that tail even if the child
// never writes again. A flush or a reader already at the frontier needs none.
func TestFirstCursorAfterNodeRestart(t *testing.T) {
	for _, tc := range []struct {
		name       string
		consumed   int64
		replayFrom int64
		register   bool
		restart    bool
	}{
		{name: "replacement", consumed: 4, replayFrom: 4, register: true, restart: true},
		{name: "replacement at zero", register: true, restart: true},
		{name: "caught up", consumed: 12, replayFrom: 12, register: true},
		{name: "reader with buffered data", consumed: 8, replayFrom: 4, register: true},
		{name: "partial flush", consumed: 8, replayFrom: 4},
		{name: "ack at zero"},
		{name: "ack behind frontier", consumed: 4, replayFrom: 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stream := tender{changed: make(chan struct{})}
			stream.advance(12)
			spec := &fleetv1.Cursor{Consumed: tc.consumed, ReplayFrom: tc.replayFrom, Register: tc.register}
			if err := stream.cursor(spec); err != nil {
				t.Fatal(err)
			}
			from, restart := stream.takeRestart()
			if restart != tc.restart || (restart && from != tc.replayFrom) {
				t.Fatalf(
					"first cursor: restart %v at %d, want %v (replay from %d)",
					restart,
					from,
					tc.restart,
					tc.replayFrom,
				)
			}
			if _, again := stream.takeRestart(); again {
				t.Fatal("a single registration requested replay twice")
			}
		})
	}
}

// TestSessionOutputPushedTenderHold answers the first push with hold. The follow pushes nothing more until a cursor arrives, and
// then pushes from the cursor's replay_from, which here is the offset of the held push, so the same bytes come again.
func TestSessionOutputPushedTenderHold(t *testing.T) {
	local, stateDir := nodeLocal(t)
	agent := newKeptAgent(t, local, stateDir)
	launchKeptSession(t, agent, "held")

	pushes := &followPushes{}
	held := make(chan struct{})
	resumed := make(chan struct{})
	pushes.reply = func(n int, _ *fleetv1.Output) *fleetv1.ReportResponse {
		switch n {
		case 0:
			close(held)
			return &fleetv1.ReportResponse{Hold: true}
		case 1:
			close(resumed)
		}
		return &fleetv1.ReportResponse{}
	}
	done := runFollow(t, agent, followWork("held", 0), pushes)
	<-held
	if got := pushes.count(); got != 1 {
		t.Fatalf("%d pushes while the follow holds, want 1", got)
	}
	first := pushes.all()[0]
	consumed := first.GetOffset() + int64(len(first.GetData()))
	if res := call(t, agent, cursorWork(consumed, first.GetOffset())); !res.GetOk() {
		t.Fatalf("cursor: %v", res)
	}
	<-resumed
	stopSession(t, agent, "held")
	res := <-done
	if !res.GetOk() || !exitStopped(res.GetFollow()) {
		t.Fatalf("follow = %v, want ok with the exit record of a stopped child", res)
	}
	again := pushes.all()[1]
	from := (firstLine + secondLine)[first.GetOffset():]
	if again.GetOffset() != first.GetOffset() || len(again.GetData()) == 0 ||
		!strings.HasPrefix(from, string(again.GetData())) {
		t.Fatalf("push after the cursor = offset %d %q, want the bytes from offset %d",
			again.GetOffset(), again.GetData(), first.GetOffset())
	}
}

// TestSessionOutputPushedTenderCursor runs a child that prints ready, and then writes a burst longer than the holder's cap once
// the test writes go to its stdin. The holder takes no more of the child's stdout until a cursor acks the bytes consumed, so the
// line after the burst is pushed only after the test's cursor, which acks everything pushed so far, has been answered.
func TestSessionOutputPushedTenderCursor(t *testing.T) {
	local, stateDir := followLocal(t, cappedScript())
	agent := newKeptAgent(t, local, stateDir)
	launchKeptSession(t, agent, "capped")

	markerOffset := int64(len(capReadyLine)) + capBurst
	var mu sync.Mutex
	acked := false
	early := false
	moved := false
	total := int64(0)
	readied := false
	capped := false
	ready := make(chan struct{})
	capReached := make(chan struct{})
	movedPast := make(chan struct{})
	pushes := &followPushes{}
	pushes.reply = func(_ int, out *fleetv1.Output) *fleetv1.ReportResponse {
		mu.Lock()
		defer mu.Unlock()
		total = out.GetOffset() + int64(len(out.GetData()))
		if !readied && total >= int64(len(capReadyLine)) {
			readied = true
			close(ready)
		}
		if !capped && total >= holder.DefaultCapBytes {
			capped = true
			close(capReached)
		}
		if total > markerOffset {
			if !acked {
				early = true
			} else if !moved {
				moved = true
				close(movedPast)
			}
		}
		return &fleetv1.ReportResponse{}
	}
	done := runFollow(t, agent, followWork("capped", 0), pushes)
	<-ready
	if res := call(t, agent, writeWork("go", "go\n")); !res.GetOk() {
		t.Fatalf("write go: %v", res)
	}
	<-capReached
	mu.Lock()
	acked = true
	pushed := total
	mu.Unlock()
	if res := call(t, agent, cursorWork(pushed, pushed)); !res.GetOk() {
		t.Fatalf("cursor: %v", res)
	}
	<-movedPast
	stopSession(t, agent, "capped")
	res := <-done
	mu.Lock()
	defer mu.Unlock()
	if early {
		t.Fatal("the holder pushed the line after its burst before a cursor acked the cap")
	}
	if !res.GetOk() || !exitStopped(res.GetFollow()) {
		t.Fatalf("follow = %v, want ok with the exit record of a stopped child", res)
	}
}

// TestStdinWriteOnceTender delivers the same write twice. The child reads it once: the holder answers the second write as a
// duplicate, so the child echoes the line one time.
func TestStdinWriteOnceTender(t *testing.T) {
	local, stateDir := followLocal(t, echoScript)
	agent := newKeptAgent(t, local, stateDir)
	launchKeptSession(t, agent, "typed")

	echo := newEchoFollow()
	done := runFollow(t, agent, followWork("typed", 0), &followPushes{reply: echo.reply})
	echo.awaitStdout(t, "ready\n")
	if res := call(t, agent, writeWork("w1", "one\n")); !res.GetOk() || res.GetWrite().GetDuplicate() {
		t.Fatalf("first write = %v, want ok and not a duplicate", res)
	}
	if res := call(t, agent, writeWork("w1", "one\n")); !res.GetOk() || !res.GetWrite().GetDuplicate() {
		t.Fatalf("second write = %v, want ok and a duplicate", res)
	}
	if res := call(t, agent, writeWork("w2", "two\n")); !res.GetOk() || res.GetWrite().GetDuplicate() {
		t.Fatalf("write of two = %v, want ok and not a duplicate", res)
	}
	echo.awaitStdout(t, "ready\none\ntwo\n")
	stopSession(t, agent, "typed")
	if res := <-done; !res.GetOk() || !exitStopped(res.GetFollow()) {
		t.Fatalf("follow = %v, want ok with the exit record of a stopped child", res)
	}
}

// TestStdinWriteSettledForgotten settles a write once its Result is reported, and acks the holder with a cursor after that. The
// holder forgets the id, but the node does not write the same id again: a write under it is answered as a duplicate, and the child
// echoes nothing for it.
func TestStdinWriteSettledForgotten(t *testing.T) {
	local, stateDir := followLocal(t, echoScript)
	agent := newKeptAgent(t, local, stateDir)
	launchKeptSession(t, agent, "settled")

	echo := newEchoFollow()
	done := runFollow(t, agent, followWork("settled", 0), &followPushes{reply: echo.reply})
	echo.awaitStdout(t, "ready\n")
	if res := call(t, agent, writeWork("w1", "one\n")); !res.GetOk() || res.GetWrite().GetDuplicate() {
		t.Fatalf("first write = %v, want ok and not a duplicate", res)
	}
	agent.SettleWrite(followID, "w1")
	if res := call(t, agent, cursorWork(0, 0)); !res.GetOk() {
		t.Fatalf("cursor: %v", res)
	}
	if res := call(t, agent, writeWork("w1", "one\n")); !res.GetOk() || !res.GetWrite().GetDuplicate() {
		t.Fatalf("write after the settle = %v, want ok and a duplicate", res)
	}
	if res := call(t, agent, writeWork("w2", "two\n")); !res.GetOk() || res.GetWrite().GetDuplicate() {
		t.Fatalf("write of two = %v, want ok and not a duplicate", res)
	}
	echo.awaitStdout(t, "ready\none\ntwo\n")
	stopSession(t, agent, "settled")
	if res := <-done; !res.GetOk() || !exitStopped(res.GetFollow()) {
		t.Fatalf("follow = %v, want ok with the exit record of a stopped child", res)
	}
}

// TestHolderEndMessageTender follows a launched session until the child ends. The follow pushes every byte the child wrote before its
// Result, and the Result settles ok with the exit record.
func TestHolderEndMessageTender(t *testing.T) {
	local, stateDir := nodeLocal(t)
	agent := newKeptAgent(t, local, stateDir)
	launchKeptSession(t, agent, "ending")

	want := firstLine + secondLine
	pushes := &followPushes{}
	seen := make(chan struct{})
	total := 0
	pushes.reply = func(_ int, out *fleetv1.Output) *fleetv1.ReportResponse {
		total += len(out.GetData())
		if total == len(want) {
			close(seen)
		}
		return &fleetv1.ReportResponse{}
	}
	done := runFollow(t, agent, followWork("ending", 0), pushes)
	<-seen
	stopSession(t, agent, "ending")
	res := <-done
	if !res.GetOk() || !exitStopped(res.GetFollow()) {
		t.Fatalf("follow = %v, want ok with the exit record of a stopped child", res)
	}
	wantStream(t, pushes.all(), 0, want)
}

// TestHolderEndMessageTenderEnded follows a holder that has ended, from the offset past its first line. The follow pushes the spool
// from there, and settles ok with the exit record.
func TestHolderEndMessageTenderEnded(t *testing.T) {
	local, stateDir := nodeLocal(t)
	agent := newKeptAgent(t, local, stateDir)
	launchKeptSession(t, agent, "spooled")

	// A live follow that ends once the output is spooled, so the stop below comes after the child has written it.
	want := firstLine + secondLine
	seen := make(chan struct{})
	total := 0
	live := &followPushes{reply: func(_ int, out *fleetv1.Output) *fleetv1.ReportResponse {
		total += len(out.GetData())
		if total == len(want) {
			close(seen)
		}
		return &fleetv1.ReportResponse{}
	}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	liveDone := make(chan *fleetv1.Result, 1)
	go func() { liveDone <- agent.Follow(ctx, followWork("spooled", 0), live.push) }()
	<-seen
	cancel()
	<-liveDone
	stopSession(t, agent, "spooled")

	pushes := &followPushes{}
	res := agent.Follow(t.Context(), followWork("spooled", int64(len(firstLine))), pushes.push)
	if !res.GetOk() || !exitStopped(res.GetFollow()) {
		t.Fatalf("follow of the ended holder = %v, want ok with the exit record of a stopped child", res)
	}
	wantStream(t, pushes.all(), int64(len(firstLine)), secondLine)
}

// TestHolderEndMessageTenderGate follows a gate until its child ends. A gate's follow pushes no output, and settles with the gate's
// exit record, whose stdout tail is the child's last words.
func TestHolderEndMessageTenderGate(t *testing.T) {
	agent, dirs := startV2Agent(t)
	g := newV2Gate(t)
	const session = "gate-follow"
	v2Launch(t, agent, v2GateSpec(dirs.root, dirs.state, g, session, v2HeldScript))
	g.awaitStarted(t)

	pushes := &followPushes{}
	done := runFollow(t, agent, gateFollowWork(v2HolderDir(dirs.state, session)), pushes)
	g.releaseChild(t)
	res := <-done
	exit := res.GetFollow().GetExit()
	if !res.GetOk() || !res.GetFollow().GetWritten() || exit.GetExitReason() != fleetv1.ExitReason_EXIT_REASON_EXITED ||
		exit.GetStdout() != "done\n" {
		t.Fatalf("gate follow = %v, want ok with the exited record of the gate's stdout done", res)
	}
	if n := pushes.count(); n != 0 {
		t.Fatalf("gate follow pushed %d times, want none", n)
	}
}

// TestHolderEndMessageTenderGone follows a session and a gate that the host does not have. Each settles GONE, and pushes nothing.
func TestHolderEndMessageTenderGone(t *testing.T) {
	local, stateDir := nodeLocal(t)
	agent := newKeptAgent(t, local, stateDir)
	pushes := &followPushes{}
	wantCode(t, agent.Follow(t.Context(), followWork("never", 0), pushes.push), fleetv1.ResultCode_RESULT_CODE_GONE)
	gate := filepath.Join(stateDir, holdersName, "never-gate")
	wantCode(t, agent.Follow(t.Context(), gateFollowWork(gate), pushes.push), fleetv1.ResultCode_RESULT_CODE_GONE)
	if n := pushes.count(); n != 0 {
		t.Fatalf("follows of holders the host does not have pushed %d times, want none", n)
	}
}

// TestHolderWireProtobufTenderOtherVersion follows a live holder whose wire file names another version. The follow settles
// UNATTACHABLE with the holder's version named, and pushes nothing.
func TestHolderWireProtobufTenderOtherVersion(t *testing.T) {
	local, stateDir := nodeLocal(t)
	agent := newKeptAgent(t, local, stateDir)
	launchKeptSession(t, agent, "older")

	wire := filepath.Join(v2HolderDir(stateDir, "older"), holder.WireName)
	if err := os.WriteFile(wire, []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.WriteFile(wire, []byte(strconv.Itoa(holder.WireVersion)), 0o600); err != nil {
			t.Errorf("restore the wire file: %v", err)
		}
	})
	pushes := &followPushes{}
	res := agent.Follow(t.Context(), followWork("older", 0), pushes.push)
	wantCode(t, res, fleetv1.ResultCode_RESULT_CODE_UNATTACHABLE)
	if !strings.Contains(res.GetDetail(), "speaks wire version 1") {
		t.Fatalf("detail = %q, want the holder's wire version named", res.GetDetail())
	}
	if n := pushes.count(); n != 0 {
		t.Fatalf("follow of an unattachable holder pushed %d times, want none", n)
	}
}

// TestFollowCursorAndWriteWithoutFollow answers a cursor for no live follow ok, and a write for none NOT_FOUND.
func TestFollowCursorAndWriteWithoutFollow(t *testing.T) {
	local, stateDir := nodeLocal(t)
	agent := newKeptAgent(t, local, stateDir)
	if res := call(t, agent, cursorWork(0, 0)); !res.GetOk() {
		t.Fatalf("cursor for no follow = %v, want ok", res)
	}
	wantCode(t, call(t, agent, writeWork("w1", "one\n")), fleetv1.ResultCode_RESULT_CODE_NOT_FOUND)
}

// takeLaterLock makes the lock file of the holder in dir one that the test holds, as the lock of a later holder of the
// session would be: the file is replaced by a new one that holds the session's lock until the test ends.
func takeLaterLock(t *testing.T, dir string) {
	t.Helper()
	next := filepath.Join(dir, "later.lock")
	lock, err := holder.Lock(next)
	if err != nil {
		t.Fatalf("take a later holder's lock: %v", err)
	}
	t.Cleanup(func() {
		if err := lock.Close(); err != nil {
			t.Errorf("release the later holder's lock: %v", err)
		}
	})
	if err = os.Rename(next, filepath.Join(dir, holder.LockName)); err != nil {
		t.Fatalf("replace the holder's lock with the later one: %v", err)
	}
}

// awaitTenderAttached blocks until the follow of followID that run runs has attached its holder, which is when its tender has
// a connection. It fails the test if the follow settles first. The follow's tender is registered before its first attach
// attempt, and that attempt arms its bound on the agent's clock, so the caller waits for that timer before it looks for the
// tender.
func awaitTenderAttached(t *testing.T, agent *Agent, run *followRun) {
	t.Helper()
	follower := agent.tenderOf(followID)
	if follower == nil {
		t.Fatalf("follow %s has no live tender after its first attempt began", followID)
	}
	for {
		follower.mu.Lock()
		if follower.conn != nil {
			follower.mu.Unlock()
			return
		}
		changed := follower.changed
		follower.mu.Unlock()
		select {
		case <-changed:
		case <-run.settled:
			t.Fatalf("the follow settled before it attached its holder: %v", run.await())
		}
	}
}

// TestHolderEndFollowSettlesUnderLaterLock follows a gate whose holder's directory is taken over by a later holder: the
// holder's lock file is replaced by one a later holder holds, so the holder stops its child and ends. The follow is attached
// when that later lock is taken, so the holder's exit record reaches it on its connection, and the follow settles with that
// record while the later lock is held, rather than waiting on it to be released.
func TestHolderEndFollowSettlesUnderLaterLock(t *testing.T) {
	agent, dirs := startV2Agent(t)
	// The agent times its attach attempts on a fake clock, which the test does not move, so the first attempt's bound
	// shows that the follow has begun its attach.
	clock := newFollowClock()
	agent.cfg.Clock = clock
	g := newV2Gate(t)
	const session = "taken-over"
	v2Launch(t, agent, v2GateSpec(dirs.root, dirs.state, g, session, v2HeldScript))
	g.awaitStarted(t)

	dir := v2HolderDir(dirs.state, session)
	run := startFollow(t, agent, gateFollowWork(dir), &followPushes{})
	run.awaitTimers(t, clock, 1)
	awaitTenderAttached(t, agent, run)
	takeLaterLock(t, dir)
	res := run.await()
	if !res.GetOk() || !res.GetFollow().GetWritten() {
		t.Fatalf("follow under a later holder's lock = %v, want ok with the holder's exit record", res)
	}
}
