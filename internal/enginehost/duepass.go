package enginehost

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/store"
)

// LedgerDueAccounts names the account of a due row from the ledger: the account of the newest request of the Claude
// session of the row's step, which Store reads (store.Store.DueClaudeSession) and Ledger looks up
// (ledger.Reader.SessionAccount).
type LedgerDueAccounts struct {
	Store interface {
		DueClaudeSession(ctx context.Context, row store.DueResume) (string, bool, error)
	}
	Ledger interface {
		SessionAccount(ctx context.Context, claudeSession string) (string, bool, error)
	}
}

// DueAccount returns the account the step of row last sent a request with, and whether it has one.
func (a *LedgerDueAccounts) DueAccount(ctx context.Context, row store.DueResume) (string, bool, error) {
	claude, ok, err := a.Store.DueClaudeSession(ctx, row)
	if err != nil {
		return "", false, fmt.Errorf("read the claude session of due row %s: %w", row.ID, err)
	}
	if !ok {
		return "", false, nil
	}
	account, ok, err := a.Ledger.SessionAccount(ctx, claude)
	if err != nil {
		return "", false, fmt.Errorf("read the account of claude session %s: %w", claude, err)
	}
	return account, ok, nil
}

// dueGrace is how long past a due row's reset a pass waits before it resumes the row.
const dueGrace = 60 * time.Second

// dueRetry is how long after a pass a row it leaves due for a gate or a logged error waits for the next pass.
const dueRetry = 5 * time.Second

// The kinds of due row, as the store names them.
const (
	dueKindStep = "step"
	dueKindEpic = "epic"
)

// DueStore reads the due rows and settles them, and reads the standing waits, checks each one that is due and reaches the
// deadline of each one that is due. *store.Store satisfies it.
type DueStore interface {
	DueResumes(ctx context.Context) ([]store.DueResume, error)
	CloseDueResume(ctx context.Context, id string) error
	ResumeDueEpic(ctx context.Context, id string) (bool, error)
	StandingWaits(ctx context.Context) ([]store.Wait, error)
	CheckWait(ctx context.Context, epic string, seq int64, at time.Time) (time.Time, bool, error)
	ReachWaitDeadline(ctx context.Context, epic string, seq int64, at time.Time) error
	MarkProbeBlind(ctx context.Context, id, account string) error
	RearmProbeDueResume(ctx context.Context, id string, at time.Time) (bool, error)
}

// DueSteps resumes a limited step. AutoResume resumes the step with id for the usage limit that resets at resets, and
// ProbeResume the step with id for the limit with no known reset stored at since. *Steps satisfies it.
type DueSteps interface {
	AutoResume(ctx context.Context, id string, resets time.Time) error
	ProbeResume(ctx context.Context, id string, since time.Time) error
}

// DueAccounts names the account whose usage a due row waits on, and whether it knows one. *LedgerDueAccounts satisfies
// it.
type DueAccounts interface {
	DueAccount(ctx context.Context, row store.DueResume) (string, bool, error)
}

// DuePassConfig configures DuePass. Store reads and settles the due rows, checks the standing waits and reaches their
// deadlines, Steps resumes the limited steps, Accounts and Readings say whether the account of a probe row is usable again
// (see probeMoment), Now is the clock, NewTimer arms a timer that sends on its channel once, after a duration, and returns
// the timer's stop, Checked is called with the epics whose waits a pass checked, and Logger logs a failed resume, close,
// check or deadline. A nil Accounts or Readings leaves every probe row to its backoff. A nil NewTimer wraps time.NewTimer,
// a nil Checked does nothing, and a nil Logger discards.
type DuePassConfig struct {
	Store    DueStore
	Steps    DueSteps
	Accounts DueAccounts
	Readings LimitProbeReadings
	Now      func() time.Time
	NewTimer func(time.Duration) (<-chan time.Time, func() bool)
	Checked  func(epics []string)
	Logger   *slog.Logger
}

// DuePass resumes each due row whose reset has passed by dueGrace. It keeps nothing between passes: the rows are the
// state a pass reads.
type DuePass struct {
	cfg DuePassConfig
	// calls counts the passes under way (see callsInFlight).
	calls callsInFlight
	// wakes holds one pending wake, so a wake that comes while one is pending is absorbed (see Wake).
	wakes chan struct{}
}

// NewDuePass returns a DuePass for cfg.
func NewDuePass(cfg DuePassConfig) *DuePass {
	if cfg.NewTimer == nil {
		cfg.NewTimer = func(d time.Duration) (<-chan time.Time, func() bool) {
			timer := time.NewTimer(d)
			return timer.C, timer.Stop
		}
	}
	if cfg.Checked == nil {
		cfg.Checked = func([]string) {}
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	return &DuePass{cfg: cfg, wakes: make(chan struct{}, 1)}
}

// dueTimer is the one timer Run arms: the moment it is armed for, the channel it fires on, and its stop.
type dueTimer struct {
	at   time.Time
	fire <-chan time.Time
	stop func() bool
}

// Run passes once at start, then once on each Wake and each time its timer fires, until ctx ends. After each pass it
// arms one timer for the earliest moment a pass is next needed (see pass). It stops that timer when the moment changes
// and when it returns. A timer that fires before anything is due passes, finds nothing due, and arms the time left.
func (d *DuePass) Run(ctx context.Context) {
	var timer dueTimer
	defer func() {
		if timer.stop != nil {
			timer.stop()
		}
	}()
	next, due := d.pass(ctx)
	d.rearm(&timer, next, due)
	for {
		select {
		case <-ctx.Done():
			return
		case <-d.wakes:
		case <-timer.fire:
			timer.fire = nil
		}
		next, due = d.pass(ctx)
		d.rearm(&timer, next, due)
	}
}

// rearm leaves timer as it is when it is armed for next already, and when next is due. Otherwise it stops timer, and arms
// a timer for next, measured from the clock's time now, or arms none when nothing is due.
func (d *DuePass) rearm(timer *dueTimer, next time.Time, due bool) {
	if due && timer.fire != nil && next.Equal(timer.at) {
		return
	}
	if timer.stop != nil {
		timer.stop()
	}
	*timer = dueTimer{}
	if !due {
		return
	}
	fire, stop := d.cfg.NewTimer(next.Sub(d.cfg.Now()))
	*timer = dueTimer{at: next, fire: fire, stop: stop}
}

// Wake asks Run for a pass, without blocking. A wake that comes while one is pending is absorbed by that one. It takes no
// lock, so it is safe from any goroutine, including under a lock the caller holds.
func (d *DuePass) Wake() {
	select {
	case d.wakes <- struct{}{}:
	default:
	}
}

// Pass resumes each due row whose reset is at least dueGrace before the clock's time, oldest reset first. A row before
// its time is left alone. A failed read is logged and the pass changes nothing.
func (d *DuePass) Pass(ctx context.Context) {
	d.pass(ctx)
}

// pass is Pass. It also returns the earliest moment a pass is next needed, and whether there is one: the moment of each
// row still before its time, the next check and the deadline of each standing wait (see checkWaits), and now plus dueRetry
// for each row it leaves due on a gate or a logged error, or when the read fails.
func (d *DuePass) pass(ctx context.Context) (time.Time, bool) {
	defer d.calls.enter()()
	now := d.cfg.Now()
	rows, err := d.cfg.Store.DueResumes(ctx)
	if err != nil {
		d.cfg.Logger.ErrorContext(ctx, "read due resumes", "error", err)
		return now.Add(dueRetry), true
	}
	var next dueMoment
	readings := d.probeReadings(ctx, rows)
	for _, row := range rows {
		moment, blind, account := row.Resets.Add(dueGrace), false, ""
		if row.Probe {
			moment, blind, account = d.probeMoment(ctx, row, readings, now)
		}
		if now.Before(moment) {
			next.add(moment)
			continue
		}
		if blind && !d.markBlind(ctx, row, account) {
			next.add(now.Add(dueRetry))
			continue
		}
		var retry bool
		switch row.Kind {
		case dueKindStep:
			retry = d.resumeStep(ctx, row, now, &next)
		case dueKindEpic:
			retry = d.resumeEpic(ctx, row)
		default:
			d.cfg.Logger.ErrorContext(ctx, "due resume of unknown kind", "id", row.ID, "kind", row.Kind)
			retry = true
		}
		if retry {
			next.add(now.Add(dueRetry))
		}
	}
	d.checkWaits(ctx, now, &next)
	return next.at, next.set
}

// checkWaits settles each standing wait whose deadline question is not yet recorded. A wait whose deadline is not after
// now has its deadline reached (reachDeadline), and a wait not yet due for a check adds its next check and its deadline to
// next. A wait due for a check is checked, and adds its next check and its deadline. A check that the store makes is
// reported to Checked with its epic, once for the pass. A wait that ended or was replaced before its check is not
// standing, so no check is made and nothing is added for it. A failed read or write is logged, and adds now plus dueRetry,
// so the wait is settled again on the next pass.
func (d *DuePass) checkWaits(ctx context.Context, now time.Time, next *dueMoment) {
	waits, readErr := d.cfg.Store.StandingWaits(ctx)
	if readErr != nil {
		d.cfg.Logger.ErrorContext(ctx, "read standing waits", "error", readErr)
		next.add(now.Add(dueRetry))
		return
	}
	var checked []string
	for _, wait := range waits {
		if wait.DeadlineQuestion != 0 {
			continue
		}
		if !now.Before(wait.Deadline) {
			d.reachDeadline(ctx, wait, now, next)
			continue
		}
		if now.Before(wait.NextCheck) {
			next.add(wait.NextCheck)
			next.add(wait.Deadline)
			continue
		}
		moment, fired, err := d.cfg.Store.CheckWait(ctx, wait.Epic, wait.Seq, now)
		switch {
		case err != nil:
			d.cfg.Logger.ErrorContext(ctx, "check wait", "epic", wait.Epic, "seq", wait.Seq, "error", err)
			next.add(now.Add(dueRetry))
			next.add(wait.Deadline)
		case fired:
			next.add(moment)
			next.add(wait.Deadline)
			checked = append(checked, wait.Epic)
		}
	}
	if len(checked) > 0 {
		d.cfg.Checked(checked)
	}
}

// reachDeadline reaches the deadline of wait at now, which asks the owner (ReachWaitDeadline), or restarts the wait when
// its epic verifies (restartedWait). A failed write is logged, and adds now plus dueRetry, so the deadline is reached
// again on the next pass.
func (d *DuePass) reachDeadline(ctx context.Context, wait store.Wait, now time.Time, next *dueMoment) {
	if err := d.cfg.Store.ReachWaitDeadline(ctx, wait.Epic, wait.Seq, now); err != nil {
		d.cfg.Logger.ErrorContext(ctx, "reach wait deadline", "epic", wait.Epic, "seq", wait.Seq, "error", err)
		next.add(now.Add(dueRetry))
		return
	}
	d.restartedWait(ctx, wait, now, next)
}

// restartedWait adds the next check and the deadline of wait to next when reaching its deadline restarted it: the wait is
// standing, with no deadline question and a deadline after now, as ReachWaitDeadline leaves a verifying epic's wait. Its
// checks must go on, so its next check is a moment the pass needs. A deadline that asked the owner adds nothing. A read
// the end of ctx cut short adds nothing either, since the pass is over. A failed read is logged, and adds now plus
// dueRetry, so the wait is read again on the next pass.
func (d *DuePass) restartedWait(ctx context.Context, wait store.Wait, now time.Time, next *dueMoment) {
	waits, err := d.cfg.Store.StandingWaits(ctx)
	switch {
	case ctx.Err() != nil:
		return
	case err != nil:
		d.cfg.Logger.ErrorContext(ctx, "read standing waits", "error", err)
		next.add(now.Add(dueRetry))
		return
	}
	for _, standing := range waits {
		if standing.Epic == wait.Epic && standing.Seq == wait.Seq && standing.DeadlineQuestion == 0 &&
			standing.Deadline.After(now) {
			next.add(standing.NextCheck)
			next.add(standing.Deadline)
		}
	}
}

// dueMoment is the earliest moment a pass is next needed, once one is added.
type dueMoment struct {
	at  time.Time
	set bool
}

// add makes moment the earliest when none is held, or when it is before the one held.
func (m *dueMoment) add(moment time.Time) {
	if !m.set || moment.Before(m.at) {
		m.at, m.set = moment, true
	}
}

// markBlind records that the probe row row is resumed with no reading showing account usable, before the resume, so a
// limit the resume meets again is stuck (store.Store.MarkProbeBlind). A failed write is logged and reported false, and
// the row waits for the next pass.
func (d *DuePass) markBlind(ctx context.Context, row store.DueResume, account string) bool {
	if err := d.cfg.Store.MarkProbeBlind(ctx, row.ID, account); err != nil {
		d.cfg.Logger.ErrorContext(ctx, "mark probe row blind", "id", row.ID, "error", err)
		return false
	}
	return true
}

// probeReadings returns the limit readings a pass reads for its probe rows, or nil when rows holds none, the pass has
// no Readings, or the read fails, which is logged: each probe row then waits for its backoff.
func (d *DuePass) probeReadings(ctx context.Context, rows []store.DueResume) []ledger.Reading {
	if d.cfg.Readings == nil || !slices.ContainsFunc(rows, func(row store.DueResume) bool { return row.Probe }) {
		return nil
	}
	readings, err := d.cfg.Readings.Readings(ctx)
	if err != nil {
		d.cfg.Logger.ErrorContext(ctx, "read limit readings for probe rows", "error", err)
		return nil
	}
	return readings
}

// probeMoment returns the moment the probe row row is resumed, a row for a limit with no known reset, whether that
// resume is blind, made with nothing showing the account usable, and the account read for it. Its account is read
// through cfg.Accounts, and its readings from readings, the latest reading of each claim. A reading refuses the account
// when it is rejected and its reset, if it names one, has not passed. When at least one of them was observed after the
// limit was stored and none refuses the account, the account is usable again, and the moment is now, as it is when no
// reading refuses the account and one that rejected it named a reset that has since passed. When a reading refuses the
// account and names a reset to come, whenever it was observed, the moment is the latest such reset plus dueGrace, as a
// row with that reset would wait. Otherwise, with no account, no reading since the limit, or a refusal with no reset,
// the moment is the limit's time plus callRetryWait of the row's chain, the backoff of a call that failed that many
// times in a row, and that resume is blind. A failed account read is logged and leaves the row to its backoff.
func (d *DuePass) probeMoment(
	ctx context.Context,
	row store.DueResume,
	readings []ledger.Reading,
	now time.Time,
) (time.Time, bool, string) {
	backoff := probeBackoff(row.Since, row.Chain)
	if d.cfg.Accounts == nil || readings == nil {
		return backoff, true, ""
	}
	account, ok, err := d.cfg.Accounts.DueAccount(ctx, row)
	if err != nil {
		d.cfg.Logger.ErrorContext(ctx, "read the account of a probe row", "id", row.ID, "error", err)
		return backoff, true, ""
	}
	if !ok {
		return backoff, true, ""
	}
	switch usable, reset, cleared := accountReadings(readings, account, row.Since, now); {
	case usable, cleared:
		return now, false, account
	case reset != 0:
		return time.Unix(reset, 0).Add(dueGrace), false, account
	}
	return backoff, true, account
}

// probeBackoff returns the moment a probe row stored at since with chain is resumed without a reading: since plus
// callRetryWait of its chain, the backoff of a call that failed that many times in a row.
func probeBackoff(since time.Time, chain int64) time.Time {
	return since.Add(callRetryWait(int(max(chain, 1))))
}

// accountReadings reads what readings say of account since the limit stored at since: usable when at least one of its
// readings was observed after since and none refuses it; reset, the latest reset to come that a reading refusing the
// account names, fresh or not, or 0 for none; and cleared, when no reading refuses the account and one that rejected it
// named a reset that has passed, so its limit has reset. A reading refuses the account when it is rejected and its
// reset, if it names one, has not passed at now.
func accountReadings(
	readings []ledger.Reading, account string, since, now time.Time,
) (usable bool, reset int64, cleared bool) {
	var fresh, rejected, passed bool
	for _, reading := range readings {
		if reading.Account != account {
			continue
		}
		refuses := reading.Status == rateLimitRejected && (reading.Reset == nil || *reading.Reset > now.Unix())
		rejected = rejected || refuses
		if refuses && reading.Reset != nil {
			reset = max(reset, *reading.Reset)
		}
		if reading.Status == rateLimitRejected && reading.Reset != nil && *reading.Reset <= now.Unix() {
			passed = true
		}
		if reading.Observed > since.Unix() {
			fresh = true
		}
	}
	return fresh && !rejected, reset, passed && !rejected
}

// resumeStep resumes the limited step of row: a probe row's step for the limit stored at row's since, and any other
// row's for the reset row names. A refusal by the step's gate leaves the row due for a retry, which it reports, and so
// does any other error, which is logged. A probe row whose step the resume finds not running or not limited is kept
// for its next backoff (rearmProbeRow). Any other step that is not limited at that reset, has ended, or has no row is
// closed with no resume. A successful resume is closed by its own write.
func (d *DuePass) resumeStep(ctx context.Context, row store.DueResume, now time.Time, next *dueMoment) (retry bool) {
	var err error
	if row.Probe {
		err = d.cfg.Steps.ProbeResume(ctx, row.Target, row.Since)
	} else {
		err = d.cfg.Steps.AutoResume(ctx, row.Target, row.Resets)
	}
	switch {
	case err == nil:
	case errors.Is(err, ErrStepGating), errors.Is(err, store.ErrChangePaused):
		return true
	case row.Probe && (errors.Is(err, ErrStepNotLimited) || errors.Is(err, ErrStepNotRunning)):
		return d.rearmProbeRow(ctx, row, now, next)
	case errors.Is(err, ErrStepNotLimited), errors.Is(err, ErrStepNotRunning), errors.Is(err, store.ErrNoStep):
		return d.closeRow(ctx, row)
	default:
		d.cfg.Logger.ErrorContext(ctx, "resume due step", "step", row.Target, "error", err)
		return true
	}
	return false
}

// rearmProbeRow keeps the probe row open when the store holds its step still limited with no known reset, which a
// resume that found the step not running or not limited leaves to the backoff (store.Store.RearmProbeDueResume). The
// row's since becomes now and its chain one higher, so the moment the pass next needs is the backoff of that chain from
// now, which next takes. A row the store does not rearm, because its step has ended or is not limited with no reset, is
// closed. A failed write is logged and leaves the row due, which it reports as a retry.
func (d *DuePass) rearmProbeRow(ctx context.Context, row store.DueResume, now time.Time, next *dueMoment) (retry bool) {
	rearmed, err := d.cfg.Store.RearmProbeDueResume(ctx, row.ID, now)
	switch {
	case err != nil:
		d.cfg.Logger.ErrorContext(ctx, "rearm probe due resume", "id", row.ID, "error", err)
		return true
	case !rearmed:
		return d.closeRow(ctx, row)
	}
	next.add(probeBackoff(time.Unix(now.Unix(), 0), max(row.Chain, 1)+1))
	return false
}

// resumeEpic resumes the epic of row through ResumeDueEpic, which closes the row whether or not it resumed. A failed
// write is logged and leaves the row due, which it reports as a retry.
func (d *DuePass) resumeEpic(ctx context.Context, row store.DueResume) (retry bool) {
	if _, err := d.cfg.Store.ResumeDueEpic(ctx, row.ID); err != nil {
		d.cfg.Logger.ErrorContext(ctx, "resume due epic", "epic", row.Target, "error", err)
		return true
	}
	return false
}

// closeRow marks row done without resuming anything. A failed close is logged, and leaves the row due, which it reports
// as a retry.
func (d *DuePass) closeRow(ctx context.Context, row store.DueResume) (retry bool) {
	if err := d.cfg.Store.CloseDueResume(ctx, row.ID); err != nil {
		d.cfg.Logger.ErrorContext(ctx, "close due resume", "id", row.ID, "error", err)
		return true
	}
	return false
}
