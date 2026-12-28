package enginehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/deskstream"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/push"
	"github.com/joshsymonds/orrery/internal/route"
	"github.com/joshsymonds/orrery/internal/schedule"
	"github.com/joshsymonds/orrery/internal/store"
)

const (
	// scheduleRecheck is the longest the scheduler waits before it reads its due times again. It tries a held-up run again
	// that often. A machine's sleep stops a timer, so without it a run due during a sleep would start late by the sleep.
	scheduleRecheck = time.Minute
	// scheduledPlaceWait and manualPlaceWait bound the look at a run's host and directory before the run starts, which
	// includes the wait for a host that is away. The first is over twice the longest a node waits between two dials, so a
	// run that is due when orreryd restarts finds its host back. The second leaves the page time to hear the answer.
	scheduledPlaceWait = 15 * time.Second
	manualPlaceWait    = 5 * time.Second
)

// ScheduleStore is what Schedules keeps its records in. *store.Store satisfies it.
type ScheduleStore interface {
	HostReports(ctx context.Context) ([]store.HostReport, error)
	CreateSchedule(ctx context.Context, row store.Schedule) (bool, error)
	SaveSchedule(ctx context.Context, row store.Schedule) error
	Schedule(ctx context.Context, id string) (store.Schedule, error)
	ScheduleWorktreeDirs(ctx context.Context, host string) ([]string, error)
	ProjectSchedules(ctx context.Context, host string, dirs []string) ([]store.Schedule, error)
	AllSchedules(ctx context.Context) ([]store.Schedule, error)
	RecentSchedules(ctx context.Context, recent int32) ([]store.Schedule, error)
	ScheduleIndex(
		ctx context.Context,
		host string,
		dirs []string,
		every bool,
		skip int64,
		limit int32,
	) ([]store.Schedule, int64, error)
	PlannedSchedules(ctx context.Context) ([]store.Schedule, error)
	ScheduleRuns(ctx context.Context, id string, before int64, limit int32) ([]store.ScheduleRun, error)
	ScheduleRunOf(ctx context.Context, id, session string) (store.ScheduleRun, bool, error)
	LatestScheduleRuns(ctx context.Context, ids []string) (map[string]store.ScheduleRun, error)
	ScheduleOfRun(ctx context.Context, session string) (store.Schedule, bool, error)
	EngineSession(ctx context.Context, id string) (store.EngineRow, error)
	PaneDir(ctx context.Context, caller store.Caller) (string, bool, error)
}

// ScheduleStarter starts the conversations of due runs. *Manager satisfies it.
type ScheduleStarter interface {
	ScheduleProjectDir(ctx context.Context, host, dir string) string
	DefaultHost() string
	Start(ctx context.Context, req StartRequest) (string, error)
	ResolveSelection(selection schedule.Selection) (schedule.Selection, error)
	SelectionResolver() func(schedule.Selection) (schedule.Selection, error)
	CheckSelection(ctx context.Context, selection schedule.Selection) error
}

// SchedulesConfig configures NewSchedules. Host is the controller's orrery name. Owner reports whether a call's peer is
// the owner, and Session refuses a peer that is not a process of the session it names. Admit returns the resolved
// directory of a run that the page placed, or refuses it (see PageFolders.Admit). A nil Clock is the wall clock, a nil
// Route sends no notices, and a nil Logger discards.
type SchedulesConfig struct {
	Store   ScheduleStore
	Starter ScheduleStarter
	Host    string
	Owner   func(context.Context) bool
	Session func(ctx context.Context, id string) error
	Admit   func(ctx context.Context, host, dir string) (string, error)
	Clock   clock.Clock
	Route   Router
	Logger  *slog.Logger
}

// Schedules keeps the projects' schedules and starts a fresh conversation for each run that is due. The store is the
// record: each pass reads it, so a restart carries on where the last process stopped. It shares nothing with the
// CronScheduler, whose jobs belong to one session.
//
// Starting a run commits the conversation, its first prompt, the run's record and the schedule's next due time in one
// write. A crash before it leaves the run due, and one after it leaves a conversation that is recovered like any other. So
// no run starts twice. A run that cannot start stays due, says why, and is tried again. However many matches passed in the
// meantime, one run then stands in for them.
type Schedules struct {
	cfg SchedulesConfig
	// mu is held from the read of a schedule to the write that follows it, so an edit and a start never cross.
	mu   sync.Mutex
	kick chan struct{}
	// starting holds the starts that passes began, so that Run returns only once they have ended.
	starting sync.WaitGroup
	// flightMu guards inFlight, the schedules whose scheduled start is under way, so that a pass does not begin another.
	flightMu sync.Mutex
	inFlight map[string]bool
}

// NewSchedules returns the Schedules that cfg describes.
func NewSchedules(cfg SchedulesConfig) *Schedules {
	if cfg.Clock == nil {
		cfg.Clock = clock.System{}
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	return &Schedules{cfg: cfg, kick: make(chan struct{}, 1), inFlight: map[string]bool{}}
}

// Run makes a pass at once, and then one each time a run is due, a schedule changes, a start launches a run, or
// scheduleRecheck passes with a run planned. It returns once ctx ends and the starts under way have ended.
func (s *Schedules) Run(ctx context.Context) {
	for {
		next := s.pass(ctx)
		var fire <-chan struct{}
		stop := func() bool { return false }
		if !next.IsZero() {
			fired := make(chan struct{})
			wait := min(max(next.Sub(s.cfg.Clock.Now()), 0), scheduleRecheck)
			fire, stop = fired, s.cfg.Clock.AfterFunc(wait, func() { close(fired) })
		}
		select {
		case <-ctx.Done():
			stop()
			s.starting.Wait()
			return
		case <-s.kick:
		case <-fire:
		}
		stop()
	}
}

// changed asks Run for a pass, without blocking.
func (s *Schedules) changed() {
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

// pass starts every run that is due and returns when the next pass is needed, or the zero time when nothing is planned.
// Each start runs in its own goroutine and pass does not wait for it, so a run that waits for its host holds up no other
// run that comes due meanwhile. A start that launches a run asks for a pass, which reads the due times again. A run that is
// still due is held up, and is tried again after scheduleRecheck.
func (s *Schedules) pass(ctx context.Context) time.Time {
	due, next := s.planned(ctx)
	for _, id := range due {
		if !s.begin(id) {
			continue
		}
		s.starting.Go(func() {
			launched, err := s.start(ctx, id, "")
			s.end(id)
			if launched {
				s.changed()
			}
			if err != nil && !errors.Is(err, errNotDue) && ctx.Err() == nil {
				s.cfg.Logger.WarnContext(ctx, "scheduled run waits", "schedule", id, "err", err)
			}
		})
	}
	if len(due) > 0 {
		next = soonerOf(next, s.cfg.Clock.Now().Add(scheduleRecheck))
	}
	return next
}

// begin marks the scheduled start of schedule id as under way. It reports false when one already is.
func (s *Schedules) begin(id string) bool {
	s.flightMu.Lock()
	defer s.flightMu.Unlock()
	if s.inFlight[id] {
		return false
	}
	s.inFlight[id] = true
	return true
}

// end marks the scheduled start of schedule id as over.
func (s *Schedules) end(id string) {
	s.flightMu.Lock()
	defer s.flightMu.Unlock()
	delete(s.inFlight, id)
}

// planned returns the schedules with a run due, and when the next one after them is due.
func (s *Schedules) planned(ctx context.Context) (due []string, next time.Time) {
	now := s.cfg.Clock.Now()
	rows, err := s.cfg.Store.PlannedSchedules(ctx)
	if err != nil {
		if ctx.Err() == nil {
			s.cfg.Logger.WarnContext(ctx, "list planned schedules", "err", err)
		}
		return nil, now.Add(scheduleRecheck)
	}
	for _, row := range rows {
		if at := time.Unix(row.Due, 0); at.After(now) {
			next = soonerOf(next, at)
		} else {
			due = append(due, row.ID)
		}
	}
	return due, next
}

// errRunElsewhere reports a session id that cannot name a new run, because it already names a conversation.
var errRunElsewhere = errors.New("session: already names another conversation")

// errNotDue reports a scheduled start of a schedule with no run due, because it changed after the pass read it.
var errNotDue = errors.New("no run is due")

// start starts the due run of schedule id, or the manual run that session names when session is not empty. A manual run
// takes the place of a run that is already due, so the owner who starts a held-up run by hand gets one conversation.
//
// The host is asked before the lock is taken, since it may take scheduledPlaceWait to answer, and so is the run's work out,
// since catching up a schedule that was off for long takes a while. The answers are dropped when the schedule has changed
// meanwhile. launched reports whether the run started a conversation.
func (s *Schedules) start(ctx context.Context, id, session string) (bool, error) {
	for {
		row, state, err := s.read(ctx, id)
		if err != nil {
			return false, err
		}
		wait := scheduledPlaceWait
		if session != "" {
			wait = manualPlaceWait
		}
		selection, placeErr := s.place(ctx, state, row.ProjectDir, wait)
		if ctx.Err() != nil {
			return false, fmt.Errorf("start run: %w", ctx.Err())
		}
		prepared, prepErr := launchOf(row, state, s.cfg.Clock.Now(), session)
		again, launched, err := s.startAt(ctx, row.Version, id, session, scheduleAttempt{
			selection: selection, placeErr: placeErr, launch: prepared, launchErr: prepErr,
		})
		if !again {
			return launched, err
		}
	}
}

// scheduleAttempt is what a start works out before it takes the lock: the selection the run uses and why the host refused it, and
// the run and schedule the launch writes and why they could not be worked out.
type scheduleAttempt struct {
	selection schedule.Selection
	placeErr  error
	launch    store.ScheduleLaunch
	launchErr error
}

// place resolves what the next run of state uses and reports why a conversation could not start with it, giving its host
// wait to answer. A run that the page placed is admitted here, whatever was known when it was saved.
func (s *Schedules) place(
	ctx context.Context, state schedule.State, projectDir string, wait time.Duration,
) (schedule.Selection, error) {
	resolved, err := s.cfg.Starter.ResolveSelection(state.Effective(projectDir))
	if err != nil {
		return resolved, fmt.Errorf("resolve selection: %w", err)
	}
	ctx, cancel := clock.WithTimeout(ctx, s.cfg.Clock, wait)
	defer cancel()
	if err = s.cfg.Starter.CheckSelection(ctx, resolved); err != nil {
		return resolved, fmt.Errorf("check selection: %w", err)
	}
	if state.Bounded {
		if resolved.Dir, err = s.cfg.Admit(ctx, resolved.Host, resolved.Dir); err != nil {
			return resolved, fmt.Errorf("check folder: %w", err)
		}
	}
	return resolved, nil
}

// startAt starts the run that a judged at version. Its results are whether to try again, because the schedule is no longer
// at version, whether it launched a conversation, and the error.
func (s *Schedules) startAt(
	ctx context.Context, version int64, id, session string, a scheduleAttempt,
) (bool, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	row, state, err := s.read(ctx, id)
	if err != nil {
		return false, false, err
	}
	if row.Version != version {
		return true, false, nil
	}
	manual := session != ""
	if started, refusal := s.startable(ctx, row, state, session); started || refusal != nil {
		return false, false, refusal
	}
	switch {
	case manual && a.placeErr != nil:
		return false, false, refuse(connect.CodeFailedPrecondition, a.placeErr.Error())
	case a.placeErr != nil:
		return false, false, s.holdUp(ctx, row, state, a.placeErr)
	}
	launch, err := s.launch(ctx, state, a)
	switch {
	case err != nil && (manual || stopping(err)):
		return false, false, err
	case err != nil:
		return false, false, s.holdUp(ctx, row, state, err)
	case launch.Run.Due != 0 && state.Problem != "":
		s.withdraw(ctx, state)
	}
	return false, true, nil
}

// startable refuses a scheduled run that is not due, any run of a cancelled schedule, and a run by hand in a session that
// is another schedule's run. It reports whether session already is a run of this one. The write that starts a run must not
// fail, and it would for a session that is already a run, even one whose conversation is no longer stored.
func (s *Schedules) startable(
	ctx context.Context, row store.Schedule, state schedule.State, session string,
) (started bool, err error) {
	switch {
	case session == "" && (row.Due == 0 || row.Due > s.cfg.Clock.Now().Unix()):
		return false, errNotDue
	case state.Status == schedule.Cancelled:
		return false, errScheduleCancelled
	case session == "":
		return false, nil
	}
	by, found, err := s.cfg.Store.ScheduleOfRun(ctx, session)
	switch {
	case err != nil:
		return false, fmt.Errorf("start run: %w", err)
	case found && by.ID != row.ID:
		return false, errRunElsewhere
	}
	return found, nil
}

// launch starts the conversation of the run a works out, with its selection, and returns the run. The caller holds s.mu.
func (s *Schedules) launch(
	ctx context.Context, state schedule.State, a scheduleAttempt,
) (store.ScheduleLaunch, error) {
	launch := a.launch
	if a.launchErr != nil {
		return launch, a.launchErr
	}
	reason := "Schedule project"
	switch {
	case state.Overrides.Host != "":
		reason = "Schedule override"
	case state.Creator != "":
		reason = "Schedule creator"
	case state.DefaultHost:
		reason = "Schedule default"
	}
	selection := a.selection
	launch.Run.Host, launch.Run.Dir = selection.Host, selection.Dir
	launch.Run.Harness, launch.Run.Model = selection.Harness, selection.Model
	// The write may land after a caller has gone, and an edit in between would be lost. So the lock is held until it has.
	_, err := s.cfg.Starter.Start(context.WithoutCancel(ctx), StartRequest{
		ID: launch.Run.Session, Host: selection.Host, Dir: selection.Dir, Harness: selection.Harness,
		Model: selection.Model, Effort: selection.Effort, Title: state.Title, Prompt: state.Prompt,
		PlacementReason: reason, With: []store.EngineOp{launch},
	})
	if err != nil {
		return launch, fmt.Errorf("start conversation: %w", err)
	}
	return launch, nil
}

// stopping reports whether err says that orreryd is ending, so that the next one starts the run.
func stopping(err error) bool {
	return errors.Is(err, errManagerClosed) || errors.Is(err, ErrWriterStopped) ||
		errors.Is(err, store.ErrCommitUnknown)
}

// launchOf returns the run of row that starts at now, with the schedule as the run leaves it. session is the
// conversation of a run started by hand, and a scheduled run gets a new one. A run that takes the due time clears the
// problem that held it up.
func launchOf(row store.Schedule, state schedule.State, now time.Time, session string) (store.ScheduleLaunch, error) {
	launch := store.ScheduleLaunch{
		Run: store.ScheduleRun{ScheduleID: row.ID, Session: session, Started: now.Unix()},
		Due: row.Due,
	}
	var err error
	if session == "" {
		if launch.Run.Session, err = newSessionID(); err != nil {
			return launch, err
		}
	}
	if row.Due > 0 && row.Due <= now.Unix() {
		latest, next, missed, catchErr := state.Timing.Catch(time.Unix(row.Due, 0), now)
		if catchErr != nil {
			return launch, fmt.Errorf("next run: %w", catchErr)
		}
		launch.Run.Due, launch.Run.Missed, launch.Due = latest.Unix(), missed, 0
		if next.IsZero() {
			state.Status = schedule.Completed
		} else {
			launch.Due = next.Unix()
		}
		state = state.WithoutProblem()
	}
	launch.Data, err = encodeSchedule(row.ID, state)
	return launch, err
}

// holdUp records why the due run of row cannot start and tells the owner once for each cause. The run stays due, and the
// next pass tries it again. The caller holds s.mu.
func (s *Schedules) holdUp(ctx context.Context, row store.Schedule, state schedule.State, cause error) error {
	if state.Problem == cause.Error() {
		return nil
	}
	s.cfg.Logger.WarnContext(ctx, "scheduled run held up", "schedule", row.ID, "err", cause)
	if state.Problem != "" {
		s.withdraw(ctx, state)
	}
	state.Problem = cause.Error()
	if state.ProblemSince == 0 {
		state.ProblemSince = s.cfg.Clock.Now().Unix()
	}
	const shown = 8
	state.Notice = fmt.Sprintf("Schedule %s (%s)", state.Title, row.ID[:min(shown, len(row.ID))])
	// The notice goes first. A crash before the write then repeats it, where the other order would lose it.
	if s.cfg.Route != nil {
		s.cfg.Route.Notify(ctx, scheduleNotice(state))
	}
	return s.save(ctx, row, state)
}

// withdraw ends the notice about state's problem.
func (s *Schedules) withdraw(ctx context.Context, state schedule.State) {
	if s.cfg.Route != nil {
		s.cfg.Route.Seen(ctx, notice.Key{Alert: state.Notice}, s.cfg.Clock.Now().Unix())
	}
}

// scheduleNotice tells the owner that a due run is held up. No conversation exists to carry it, so its key is an alert
// named for the schedule, with part of the id to tell equal titles apart. A schedule that is renamed keeps its notice.
func scheduleNotice(state schedule.State) route.Notice {
	name := state.Notice
	body := "The due run has not started: " + state.Problem + ". It is tried again every minute. Edit the schedule or fix the cause."
	return route.Notice{
		Key:   notice.Key{Alert: name},
		State: stateFailed,
		Desk: func(context.Context) (deskstream.Notice, error) {
			return deskstream.Notice{State: stateFailed, Title: name, Body: body}, nil
		},
		Push: func(context.Context) (push.Notification, error) {
			return push.Notification{Project: name, State: protocol.State(stateFailed), Summary: body}, nil
		},
	}
}

// read returns the stored schedule id and its state.
func (s *Schedules) read(ctx context.Context, id string) (store.Schedule, schedule.State, error) {
	var state schedule.State
	row, err := s.cfg.Store.Schedule(ctx, id)
	if err != nil {
		return row, state, fmt.Errorf("schedule %s: %w", id, err)
	}
	state, err = decodeSchedule(row)
	return row, state, err
}

func decodeSchedule(row store.Schedule) (schedule.State, error) {
	var state schedule.State
	if err := json.Unmarshal(row.Data, &state); err != nil {
		return state, fmt.Errorf("decode schedule %s: %w", row.ID, err)
	}
	return state, nil
}

func encodeSchedule(id string, state schedule.State) ([]byte, error) {
	data, err := json.Marshal(state)
	if err != nil {
		return nil, fmt.Errorf("encode schedule %s: %w", id, err)
	}
	return data, nil
}

// save stores state as row's, at the version row was read at.
func (s *Schedules) save(ctx context.Context, row store.Schedule, state schedule.State) error {
	data, err := encodeSchedule(row.ID, state)
	if err != nil {
		return err
	}
	row.Data = data
	if err = s.cfg.Store.SaveSchedule(ctx, row); err != nil {
		return fmt.Errorf("save schedule: %w", err)
	}
	return nil
}
