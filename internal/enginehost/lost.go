package enginehost

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// lossRoomInterval is how long a lost row waits between two readings of its host's load (see waitForRoom).
const lossRoomInterval = time.Minute

// lossStderrLines is how many lines of its stderr a loss's ended text keeps: the last ones, which say how the process
// failed (see endedOf).
const lossStderrLines = 20

// promptSenderOpener is the sender of the prompt a session starts with, which its start stores with no sender.
const promptSenderOpener = ""

// lossWait is a lost row that waits for its host to have room, as a LossJudge's verdict of resume_when_room says. It holds
// the row as the loss left it, the host it runs on, the verdict whose bounds the host's load must be at or under, and the
// stop of the timer that reads the load next (see armRoom).
type lossWait struct {
	place   placedHost
	lost    lostExit
	verdict LossVerdict
	stop    func() bool
}

// goneClass is how a session whose host reports no holder for it is recorded: lost, with a reason that says the host
// reported no holder. The host answered, so the session is not interrupted. A row with no turn and no background task
// running is quiet instead (see lossClass): its holder held an idle claude, as the idle stop would have stopped, so it
// keeps its state and reason.
func goneClass(row store.EngineRow) lossClass {
	if !turnRunning(row) && !row.Background {
		return lossClass{state: row.State, reason: row.Reason, quiet: true}
	}
	return lossClass{state: stateLost, reason: fmt.Sprintf("its host %s reported no holder", row.Host), absent: true}
}

// unattachableClass is how a session whose holder its host reports cannot be attached is recorded. The holder is stopped
// first (see stopUnattached). A turn that was running is interrupted; any other row keeps its state.
func unattachableClass(row store.EngineRow) lossClass {
	state := row.State
	if turnRunning(row) {
		state = stateInterrupted
	}
	return lossClass{state: state, reason: fmt.Sprintf("its holder on %s could not be attached", row.Host)}
}

// drainOrLose settles the session of row, whose holder the adoption found ended on its host, with holderErr, the word the
// adoption carries (see readoptHolder). A host that keeps its holders' spools on this machine (see spoolHost) drains its
// holder as drainGone drains it. On any other host the host's word decides, and nothing is read over a holder link: a
// holder the host reports gone, or with no exit record, is recorded lost, as lossOf says, and the loss is told (see
// tellLost). It reports whether the row was settled.
func (m *Manager) drainOrLose(ctx context.Context, row store.EngineRow, holderErr error) bool {
	place, err := m.hostOf(row)
	if err != nil || readsSpools(place.host) {
		return m.drainGone(ctx, row)
	}
	// The record path runs to the end. The adoption's ctx may have ended while the settled follow's lines were read, and a
	// canceled ctx would fail the write, leaving the row unrecorded with its holder cleared by the caller (see drain).
	recordCtx := context.WithoutCancel(ctx)
	class := lossOf(row, session.Exited{ExitErr: holderErr})
	if lostErr := m.writeLost(recordCtx, row, class); lostErr != nil {
		m.logger.WarnContext(ctx, "record session lost", "session", row.ID, "err", lostErr)
		return false
	}
	m.tellLost(ctx, row, class)
	return true
}

// writeLost writes the loss of the session of row as class says: its unfinished text is cleared, each prompt its holder had
// not started is discarded (see store.EngineUnstartedDiscard), its state and reason are set with no question unless class is
// quiet, and its row is untracked, since its holder is gone (see store.EngineUntrack). It returns the error of the write.
func (m *Manager) writeLost(ctx context.Context, row store.EngineRow, class lossClass) error {
	ops := []store.EngineOp{store.EngineTextClear{ID: row.ID}, store.EngineUnstartedDiscard{ID: row.ID}}
	if !class.quiet {
		state, reason, question := class.state, class.reason, ""
		ops = append(ops, store.EngineSet{ID: row.ID,
			Changes: store.EngineChanges{State: &state, Question: &question, Reason: &reason}})
	}
	ops = append(ops, store.EngineUntrack{ID: row.ID})
	if err := m.writer.Commit(ctx, row.ID, ops...); err != nil {
		return fmt.Errorf("record session %s lost: %w", row.ID, err)
	}
	return nil
}

// tellLost tells of the loss of row, which writeLost has written as class says. A quiet loss tells no one. An engine row
// whose turn was running is recovered as the pump's loss is (see resumeLost): resumed when resumableOf accepts it, with the
// owner told it was, and told of the loss otherwise. A pass that carries a resumeQueue has the recovery queued, since a
// resume takes the host lock the pass holds (see reconcileSessionOnReach). Any other row tells the owner now.
func (m *Manager) tellLost(ctx context.Context, row store.EngineRow, class lossClass) {
	if class.quiet {
		m.logger.InfoContext(
			ctx,
			"holder of an idle session is gone; untracked it",
			"session",
			row.ID,
			"host",
			row.Host,
		)
		return
	}
	if !turnRunning(row) || row.Kind != store.KindEngine {
		m.notify(ctx, row.ID, row.Dir, class.state, class.reason)
		return
	}
	if queue, ok := ctx.Value(resumeQueueKey{}).(*resumeQueue); ok {
		queue.lost = append(queue.lost, lostResume{row: row, class: class})
		return
	}
	m.resumeLost(context.WithoutCancel(ctx), row, class, false)
}

// holderAbsent reports whether place's host lists no holder directory for session id. A listing that fails is an error and
// not an absence: the host's word is not known, so the holder is neither taken for lost nor settled as ended.
func (m *Manager) holderAbsent(ctx context.Context, place placedHost, id string) (bool, error) {
	listCtx, cancel := context.WithTimeout(ctx, clearTimeout)
	defer cancel()
	ids, err := place.host.Sessions(listCtx)
	if err != nil {
		return false, fmt.Errorf("list the holders of %s: %w", place.name, err)
	}
	return !slices.Contains(ids, id), nil
}

// resumableOf reports whether row, an engine row whose turn was running, is resumed when its loss is told as class. A
// lost row is checked by lostResumable: the manager's own resume leaves resumePrompt as the row's last prompt, so
// resumable's check of that prompt would refuse every repeated loss before it could be judged. The manager's memory of
// its resumes (see lostResumed) decides instead. Any other row is checked by resumable.
func (m *Manager) resumableOf(ctx context.Context, row store.EngineRow, class lossClass) bool {
	if class.state == stateLost {
		return m.lostResumable(row) || m.lostOpener(ctx, row, class) != ""
	}
	return m.resumable(ctx, row)
}

// lostOpener returns the prompt that opened the session of the lost row when no process took it: the host has no holder of
// the session, and the row holds neither a thread nor a byte of output. orreryd ended between storing the session with
// that prompt and starting its holder. A holder that ran leaves its directory, so its host would have listed it. It
// returns "" for any other loss, including one whose first prompt is an owner message, which the next launch carries.
func (m *Manager) lostOpener(ctx context.Context, row store.EngineRow, class lossClass) string {
	if !class.absent || row.State != string(protocol.StateWorking) || savedThread(row) != "" || row.Consumed != 0 ||
		m.resumeHeld(row.ID) {
		return ""
	}
	var first []store.WritePrompt
	prompts, err := m.store.HolderPrompts(ctx, row.ID)
	if err == nil && len(prompts) > 0 {
		first, err = m.store.PromptsOfWrites(ctx, row.ID, []string{prompts[0].WriteID})
	}
	if err != nil {
		m.logger.WarnContext(ctx, "read first prompt of session", "session", row.ID, "err", err)
	}
	if len(first) == 0 || first[0].Sender != promptSenderOpener {
		return ""
	}
	return first[0].Text
}

// lostResumable reports whether the lost row is resumable: its turn was working, its session has a Claude id to resume,
// and Reconcile does not hold it from resume (see resumable).
func (m *Manager) lostResumable(row store.EngineRow) bool {
	return row.State == string(protocol.StateWorking) && savedThread(row) != "" && !m.resumeHeld(row.ID)
}

// settleLost settles the loss of lost.row, an engine row whose turn was working and that resumableOf accepts, whose holder
// ended with no exit record. The first loss of a row, and a loss after a turn of its session has
// ended since the manager last resumed it, resumes the row at once, once live's pump has ended. Any other loss asks the
// LossJudge (see judgeAfterPump). Without a judge the owner is told of the loss now, with how it ended.
func (m *Manager) settleLost(ctx context.Context, live *liveSession, place placedHost, lost lostExit) {
	m.mu.Lock()
	turnEnded, resumed := m.lostResumed[lost.row.ID]
	m.mu.Unlock()
	if !resumed || turnEnded {
		m.resumes.Add(1)
		go m.resumeAfterPump(context.WithoutCancel(ctx), live.done, lost.row, lost.class)
		return
	}
	if m.lossJudge == nil {
		m.notifyNoVerdict(ctx, lost, errNoLossJudge)
		return
	}
	m.resumes.Add(1)
	go m.judgeAfterPump(context.WithoutCancel(ctx), live.done, place, lost)
}

// resumeAfterPump resumes row, a loss of class, once the pump of its session has ended, which closes done. Until then the
// session is still live, and a resume of it would reach the process that has ended. The wait ends too when the manager
// closes, so the owner is still told of the loss (see resumeLost), and Close waits for the resume (see resumes). The
// manager's ResumeHook, when set, is called with the session's id before the resume.
func (m *Manager) resumeAfterPump(ctx context.Context, done <-chan struct{}, row store.EngineRow, class lossClass) {
	defer m.resumes.Done()
	select {
	case <-done:
	case <-m.idleQuit:
	}
	if m.resumeHook != nil {
		m.resumeHook(row.ID)
	}
	m.resumeLost(ctx, row, class, false)
}

// resumeLost resumes row, an engine row whose turn was running when its session was lost. class is how the loss is
// told: the state and reason a row is noticed with, or those of a lost row. A row that resumableOf refuses, since its
// session is quiet or, when it is not lost, its last prompt is resumePrompt already, is left as it is, and the owner is
// told of class unless told says the owner has been told already. Otherwise the resume sends resumePrompt, or the first
// prompt again when no process took it (see lostOpener), and the owner is told the loss was resumed (see resumedBodyOf). A
// resume whose send fails leaves the row as the loss recorded it, and the owner is told of class, unless the failed send
// recorded the session failed, which notifies that failure itself.
func (m *Manager) resumeLost(ctx context.Context, row store.EngineRow, class lossClass, told bool) {
	if !m.resumableOf(ctx, row, class) {
		if !told {
			m.notify(ctx, row.ID, row.Dir, class.state, class.reason)
		}
		return
	}
	text, sender := m.lostOpener(ctx, row, class), promptSenderOpener
	if text == "" {
		text, sender = resumePrompt, store.PromptSenderEngine
	}
	m.markResumed(row.ID)
	err := m.sayPrompt(ctx, SayRequest{ID: row.ID, Text: text}, sender)
	if err == nil {
		m.wakeCron(row.ID)
		m.wakeEvent()
		m.notify(ctx, row.ID, row.Dir, class.state, resumedBodyOf(class.reason))
		return
	}
	m.logger.WarnContext(ctx, "resume session", "session", row.ID, "err", err)
	after, readErr := m.engineRow(ctx, row.ID)
	if readErr != nil {
		m.logger.WarnContext(ctx, "read session after resume", "session", row.ID, "err", readErr)
	}
	if readErr == nil && after.State == stateFailed {
		return
	}
	m.notify(ctx, row.ID, row.Dir, class.state, class.reason)
}

// resumedBodyOf is the body of the notice that tells the owner a loss, given by reason, was resumed in its place. It
// ends as resumedBody does.
func resumedBodyOf(reason string) string {
	return reason + "; resumed it"
}

// errNoLossJudge is why a loss that needs a judgement has none when Config.LossJudge is nil.
var errNoLossJudge = errors.New("no loss judge is configured")

// judgeAfterPump asks the LossJudge what happens to lost.row once live's pump has ended, which closes done: until then the
// session is still live. It carries out the verdict. A resume_now resumes the row as a first loss does (see
// resumeLost). A resume_when_room tells the owner the verdict's reason and waits (see waitForRoom). A tell_owner tells
// the owner the reason. A judge that fails, or names a choice the engine does not carry out, tells the owner so, with the
// loss. When the manager closes first, the owner is told of the loss as it stands.
func (m *Manager) judgeAfterPump(ctx context.Context, done <-chan struct{}, place placedHost, lost lostExit) {
	defer m.resumes.Done()
	row, class := lost.row, lost.class
	select {
	case <-done:
	case <-m.idleQuit:
		m.notify(ctx, row.ID, row.Dir, class.state, class.reason)
		return
	}
	verdict, err := m.lossJudge.JudgeLoss(ctx, m.lossFacts(ctx, place, lost))
	if err != nil {
		m.notifyNoVerdict(ctx, lost, err)
		return
	}
	switch verdict.Choice {
	case LossResumeNow:
		m.logger.InfoContext(ctx, "loss judge chose immediate resume", "session", row.ID, "reason", verdict.Reason)
		m.resumeLost(ctx, row, class, false)
	case LossResumeWhenRoom:
		m.notify(ctx, row.ID, row.Dir, class.state, verdict.Reason)
		m.waitForRoom(ctx, place, lost, verdict)
	case LossTellOwner:
		m.notify(ctx, row.ID, row.Dir, class.state, verdict.Reason)
	default:
		m.notifyNoVerdict(ctx, lost, fmt.Errorf("loss verdict names unknown choice %q", verdict.Choice))
	}
}

// notifyNoVerdict tells the owner of lost, when the LossJudge gives no verdict the engine can carry out (or there is no
// judge), its state, how its holder ended, and why there is no verdict: the error the judge returned, or why it is absent.
func (m *Manager) notifyNoVerdict(ctx context.Context, lost lostExit, why error) {
	m.logger.WarnContext(ctx, "loss judge gave no verdict", "session", lost.row.ID, "err", why)
	m.notify(ctx, lost.row.ID, lost.row.Dir, lost.class.state,
		fmt.Sprintf("%s; %s; the loss judge gave no verdict: %v", lost.class.reason, lost.ended, why))
}

// lossFacts returns what the LossJudge is shown of lost: how its holder ended, the latest load and memory of its host or
// why they could not be read, and the newest conversation text of its row, which is the row's latest reply.
func (m *Manager) lossFacts(ctx context.Context, place placedHost, lost lostExit) LossFacts {
	facts := LossFacts{Session: lost.row.ID, Host: place.name, Ended: lost.ended}
	load, err := m.readLoad(ctx, place.name)
	if err != nil {
		facts.LoadErr = err.Error()
	} else {
		facts.Load = load
	}
	if lost.row.LatestReply != "" {
		facts.Tail = []string{lost.row.LatestReply}
	}
	return facts
}

// readLoad returns the latest load and memory of host, as Config.HostLoad reads them. With no HostLoad configured, none can
// be read.
func (m *Manager) readLoad(ctx context.Context, host string) (node.Load, error) {
	if m.hostLoad == nil {
		return node.Load{}, errors.New("no host load reader is configured")
	}
	load, err := m.hostLoad(ctx, host)
	if err != nil {
		return node.Load{}, fmt.Errorf("read load of host %s: %w", host, err)
	}
	return load, nil
}

// lossNone is what endedOf writes for an exit error or stderr that is empty.
const lossNone = "(none)"

// endedOf returns how the holder of ev, an exit with no exit record, ended, as a LossJudge is told it: the exit error, and
// the last lines the process wrote to stderr.
func endedOf(ev session.Exited) string {
	exit := lossNone
	if err := errors.Join(ev.ExitErr, ev.StreamErr); err != nil {
		exit = err.Error()
	}
	lines := strings.Split(strings.TrimSpace(ev.Stderr), "\n")
	if len(lines) > lossStderrLines {
		lines = lines[len(lines)-lossStderrLines:]
	}
	stderr := strings.Join(lines, "\n")
	if stderr == "" {
		stderr = lossNone
	}
	return "exit error: " + exit + "\nstderr tail:\n" + stderr
}

// waitForRoom makes lost wait for its host to have room, as the verdict of resume_when_room says: the host's load and
// memory at or under the verdict's bounds. The wait reads the load once each lossRoomInterval (see lossRoomTick), until an
// owner's Say or Resume ends it (see endLossWait).
func (m *Manager) waitForRoom(ctx context.Context, place placedHost, lost lostExit, verdict LossVerdict) {
	wait := &lossWait{place: place, lost: lost, verdict: verdict}
	m.mu.Lock()
	m.lossWaits[lost.row.ID] = wait
	m.mu.Unlock()
	m.armRoom(ctx, wait)
}

// armRoom arms the timer that reads the load of wait's host once lossRoomInterval passes (see lossRoomTick), and keeps its
// stop for endLossWait. A wait that ends before its timer is armed has the timer stopped at once.
func (m *Manager) armRoom(ctx context.Context, wait *lossWait) {
	stop := m.afterFunc(lossRoomInterval, func() { m.lossRoomTick(ctx, wait) })
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.lossWaits[wait.lost.row.ID] != wait {
		stop()
		return
	}
	wait.stop = stop
}

// lossRoomTick is the timer of wait. It reads the load of wait's host and, when the load is at or under both of the
// verdict's bounds, resumes the row as a loss that the owner has been told of (see resumeLost). Any other reading, or a
// failed one, arms the next interval. It does nothing once the wait has ended or the manager has closed.
func (m *Manager) lossRoomTick(ctx context.Context, wait *lossWait) {
	select {
	case <-m.idleQuit:
		return
	default:
	}
	if !m.waiting(wait) {
		return
	}
	load, err := m.readLoad(ctx, wait.place.name)
	if err != nil {
		m.logger.WarnContext(ctx, "read load of host waited on", "session", wait.lost.row.ID, "err", err)
	}
	bounds := wait.verdict
	if err == nil && load.LoadPercent <= bounds.MaxLoadPercent && load.MemoryPercent <= bounds.MaxMemoryPercent {
		if m.takeLossWait(wait) {
			m.resumeLost(ctx, wait.lost.row, wait.lost.class, true)
		}
		return
	}
	m.armRoom(ctx, wait)
}

// waiting reports whether wait is still the wait of its row, which no owner's call has ended.
func (m *Manager) waiting(wait *lossWait) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.lossWaits[wait.lost.row.ID] == wait
}

// takeLossWait takes wait out of the waits when it is still one, and reports whether it was. A timer resumes its row only
// while its wait stands.
func (m *Manager) takeLossWait(wait *lossWait) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.lossWaits[wait.lost.row.ID] != wait {
		return false
	}
	delete(m.lossWaits, wait.lost.row.ID)
	return true
}

// endLossWait ends the wait of the lost row id, when it has one, and stops its timer. An owner's Say or Resume acts on the
// row itself (see Say), so the wait must not resume it as well.
func (m *Manager) endLossWait(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	found, ok := m.lossWaits[id]
	if !ok {
		return
	}
	delete(m.lossWaits, id)
	if found.stop != nil {
		found.stop()
	}
}

// markResumed records that the manager resumes the row id, so that a loss of it is judged unless a turn of its session
// ends first (see lostResumed). It is called before the resume's prompt is sent, so a turn that the prompt starts is one
// that ends after it.
func (m *Manager) markResumed(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lostResumed[id] = false
}

// noteTurnEnded records that the pump of session id recorded a turn's end. It does so for a row the manager resumed, and
// for no other (see lostResumed).
func (m *Manager) noteTurnEnded(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, resumed := m.lostResumed[id]; resumed {
		m.lostResumed[id] = true
	}
}
