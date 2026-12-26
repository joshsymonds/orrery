package enginehost

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"connectrpc.com/connect"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/hostrelay"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/schedule"
	"github.com/joshsymonds/orrery/internal/store"
)

// How many runs Get answers with when the request names no limit, and at most.
const (
	scheduleRunsDefault = 20
	scheduleRunsMax     = 100
)

var errScheduleCancelled = errors.New("the schedule is cancelled; create a new one instead")

// project is a project's identity: its host and its directory, folded by schedule.ProjectDir.
type project struct {
	host, dir string
}

// scheduleCaller is who makes a call. The owner reaches every project. A conversation has only its own project, and
// session is its id when it is headless.
type scheduleCaller struct {
	owner   bool
	project project
	session string
}

// reaches reports whether the caller may see the schedules of p.
func (c scheduleCaller) reaches(p project) bool { return c.owner || c.project == p }

// caller verifies who makes the call that header came with. A call that claims to come from a conversation is that
// conversation or is refused: it never falls back to the owner.
func (s *Schedules) caller(ctx context.Context, header http.Header) (scheduleCaller, error) {
	from, named := callerOf(header)
	if from.Session == "" {
		if !s.cfg.Owner(ctx) {
			return scheduleCaller{}, refuse(
				connect.CodePermissionDenied,
				"call from a conversation, or from the owner's own shell on the controller",
			)
		}
		if !named {
			return scheduleCaller{owner: true}, nil
		}
		dir, found, err := s.cfg.Store.PaneDir(ctx, from)
		if err != nil {
			return scheduleCaller{}, errors.Join(connect.NewError(connect.CodeInternal, err))
		}
		if !found {
			return scheduleCaller{}, refuse(
				connect.CodePermissionDenied,
				"orrery cannot tell which project this tmux pane is in; use the project's page or a shell outside tmux",
			)
		}
		return scheduleCaller{project: project{s.host(from.Host), schedule.ProjectDir(dir)}}, nil
	}
	host := hostrelay.VerifiedSessionHost(ctx, header, from.Session)
	if host == "" {
		if err := s.cfg.Session(ctx, from.Session); err != nil {
			return scheduleCaller{}, errors.Join(connect.NewError(connect.CodePermissionDenied, err))
		}
		host = s.cfg.Host
	}
	row, err := s.cfg.Store.EngineSession(ctx, from.Session)
	if err != nil || row.Kind != store.KindEngine || s.host(row.Host) != host {
		return scheduleCaller{}, refuse(connect.CodePermissionDenied, "use a running conversation on its own host")
	}
	return scheduleCaller{project: s.projectOf(row), session: row.ID}, nil
}

func (s *Schedules) host(name string) string { return cmp.Or(name, s.cfg.Host) }

func (s *Schedules) projectOf(row store.EngineRow) project {
	return project{s.host(row.Host), schedule.ProjectDir(row.Dir)}
}

// named returns the project that a request names, and false when it names none. A project the caller does not reach is
// refused.
func (s *Schedules) named(caller scheduleCaller, wire *orreryv1.ScheduleProject) (project, bool, error) {
	if wire.GetDir() == "" {
		if wire.GetHost() != "" {
			return project{}, false, refuse(connect.CodeInvalidArgument, "project.dir: name the project's directory")
		}
		return caller.project, !caller.owner, nil
	}
	if !filepath.IsAbs(wire.GetDir()) {
		return project{}, false, refuse(connect.CodeInvalidArgument, "project.dir: must be an absolute path")
	}
	p := project{s.host(wire.GetHost()), schedule.ProjectDir(filepath.Clean(wire.GetDir()))}
	if !caller.reaches(p) {
		return project{}, false, refuse(
			connect.CodePermissionDenied,
			"a conversation reaches only its own project's schedules",
		)
	}
	return p, true, nil
}

// Create saves a new schedule.
func (s *Schedules) Create(
	ctx context.Context, req *connect.Request[orreryv1.SchedulesCreateRequest],
) (*connect.Response[orreryv1.SchedulesCreateResponse], error) {
	caller, err := s.caller(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	msg := req.Msg
	where, inherited, creator, err := s.origin(ctx, caller, msg)
	if err != nil {
		return nil, err
	}
	now := s.cfg.Clock.Now()
	state := schedule.State{
		Prompt:    msg.GetPrompt(),
		Status:    schedule.Scheduled,
		Creator:   creator,
		Inherited: inherited,
		Updated:   now.Unix(),
	}
	if state.Title, err = store.CleanTitle(msg.GetTitle()); err != nil {
		return nil, refuse(connect.CodeInvalidArgument, "title: "+err.Error())
	}
	applyOverrides(&state.Overrides, msg.GetOverrides())
	if checkErr := s.check(where, state); checkErr != nil {
		return nil, checkErr
	}
	due, err := retime(&state, msg.GetTiming(), now)
	if err != nil {
		return nil, err
	}
	id := msg.GetId()
	if id == "" {
		if id, err = newSessionID(); err != nil {
			return nil, scheduleError(err)
		}
	} else if err = checkID(id); err != nil {
		return nil, scheduleError(err)
	}
	row, err := s.create(ctx, store.Schedule{
		ID: id, ProjectHost: where.host, ProjectDir: where.dir, Created: now.Unix(), Due: due,
	}, state)
	if err != nil {
		return nil, err
	}
	wire, err := s.view(ctx, row)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&orreryv1.SchedulesCreateResponse{Schedule: wire}), nil
}

// create stores a new schedule and returns the stored row, which is the earlier one when the id is taken in the same
// project.
func (s *Schedules) create(ctx context.Context, row store.Schedule, state schedule.State) (store.Schedule, error) {
	data, err := encodeSchedule(row.ID, state)
	if err != nil {
		return row, scheduleError(err)
	}
	row.Data = data
	if _, err = s.cfg.Store.CreateSchedule(ctx, row); err != nil {
		return row, scheduleError(err)
	}
	s.changed()
	stored, err := s.cfg.Store.Schedule(ctx, row.ID)
	if err != nil {
		return row, scheduleError(err)
	}
	if stored.ProjectHost != row.ProjectHost || stored.ProjectDir != row.ProjectDir {
		return row, refuse(connect.CodeInvalidArgument, "id: already used")
	}
	return stored, nil
}

// origin returns the project of a new schedule, the selection it inherits, and the conversation it takes that from.
func (s *Schedules) origin(
	ctx context.Context, caller scheduleCaller, msg *orreryv1.SchedulesCreateRequest,
) (where project, inherited schedule.Selection, creator string, err error) {
	where, found, err := s.named(caller, msg.GetProject())
	if err != nil {
		return where, inherited, "", err
	}
	creator = cmp.Or(caller.session, msg.GetCreator())
	if msg.GetCreator() != "" && msg.GetCreator() != creator {
		return where, inherited, "", refuse(connect.CodePermissionDenied, "creator: a conversation is its own creator")
	}
	if creator == "" {
		if !found {
			return where, inherited, "", refuse(connect.CodeInvalidArgument, "name a project or a creator conversation")
		}
		// The default is settled now, so that the schedule keeps what it showed when it was made.
		inherited, err = s.cfg.Starter.ResolveSelection(schedule.Selection{Host: where.host, Dir: where.dir})
		if err != nil {
			return where, inherited, "", scheduleError(err)
		}
		inherited.Dir = ""
		return where, inherited, "", nil
	}
	row, err := s.cfg.Store.EngineSession(ctx, creator)
	if errors.Is(err, store.ErrNoEngineSession) || err == nil && row.Kind != store.KindEngine {
		return where, inherited, "", refuse(connect.CodeInvalidArgument, "creator: no such conversation")
	}
	if err != nil {
		return where, inherited, "", scheduleError(err)
	}
	own := s.projectOf(row)
	if found && own != where || !caller.reaches(own) {
		return where, inherited, "", refuse(connect.CodeInvalidArgument, "creator: belongs to another project")
	}
	return own, schedule.Selection{
		Host: own.host, Harness: cmp.Or(row.Harness, roles.HarnessClaude), Model: row.Model, Effort: row.Effort,
	}, creator, nil
}

// check refuses a prompt that is blank and a selection that no run could use. A host that is only away is accepted.
func (s *Schedules) check(where project, state schedule.State) error {
	if strings.TrimSpace(state.Prompt) == "" {
		return refuse(connect.CodeInvalidArgument, "prompt: must not be empty; a run sees nothing but this prompt")
	}
	if _, err := s.cfg.Starter.ResolveSelection(state.Effective(where.dir)); err != nil {
		return scheduleError(err)
	}
	return nil
}

// List returns the schedules the caller asked for and reaches.
func (s *Schedules) List(
	ctx context.Context, req *connect.Request[orreryv1.SchedulesListRequest],
) (*connect.Response[orreryv1.SchedulesListResponse], error) {
	caller, err := s.caller(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	where, found, err := s.named(caller, req.Msg.GetProject())
	if err != nil {
		return nil, err
	}
	resp := &orreryv1.SchedulesListResponse{}
	var rows []store.Schedule
	if found {
		resp.Project = &orreryv1.ScheduleProject{Host: where.host, Dir: where.dir}
		rows, err = s.cfg.Store.ProjectSchedules(ctx, where.host, where.dir)
	} else {
		rows, err = s.cfg.Store.AllSchedules(ctx)
	}
	if err != nil {
		return nil, scheduleError(err)
	}
	for _, row := range rows {
		wire, viewErr := s.view(ctx, row)
		if viewErr != nil {
			return nil, viewErr
		}
		resp.Schedules = append(resp.Schedules, wire)
	}
	return connect.NewResponse(resp), nil
}

// Get returns one schedule and a page of its runs.
func (s *Schedules) Get(
	ctx context.Context, req *connect.Request[orreryv1.SchedulesGetRequest],
) (*connect.Response[orreryv1.SchedulesGetResponse], error) {
	limit := cmp.Or(req.Msg.GetRunsLimit(), scheduleRunsDefault)
	if limit < 1 || limit > scheduleRunsMax || req.Msg.GetRunsBefore() < 0 {
		return nil, refuse(
			connect.CodeInvalidArgument,
			"runs_limit must be 1 to 100, and runs_before must not be negative",
		)
	}
	row, err := s.reached(ctx, req.Header(), req.Msg.GetId())
	if err != nil {
		return nil, err
	}
	wire, err := s.view(ctx, row)
	if err != nil {
		return nil, err
	}
	runs, err := s.cfg.Store.ScheduleRuns(ctx, row.ID, req.Msg.GetRunsBefore(), limit)
	if err != nil {
		return nil, scheduleError(err)
	}
	resp := &orreryv1.SchedulesGetResponse{Schedule: wire}
	for _, run := range runs {
		resp.Runs = append(resp.Runs, runWire(run))
	}
	return connect.NewResponse(resp), nil
}

// reached returns the schedule id when the caller reaches its project. A schedule of another project answers as an unknown
// id does, so a conversation learns nothing about it.
func (s *Schedules) reached(ctx context.Context, header http.Header, id string) (store.Schedule, error) {
	caller, err := s.caller(ctx, header)
	if err != nil {
		return store.Schedule{}, err
	}
	row, err := s.cfg.Store.Schedule(ctx, id)
	if err != nil {
		return row, scheduleError(err)
	}
	if !caller.reaches(project{row.ProjectHost, row.ProjectDir}) {
		return store.Schedule{}, scheduleError(store.ErrNoSchedule)
	}
	return row, nil
}

// change applies edit to schedule id under the lock and stores the result. edit returns the new due time. A change that
// edit reports as none stores nothing. version, when not 0, is the version the caller read.
func (s *Schedules) change(
	ctx context.Context, header http.Header, id string, version int64,
	edit func(row store.Schedule, state *schedule.State, now time.Time) (due int64, changed bool, err error),
) (*orreryv1.Schedule, error) {
	if _, err := s.reached(ctx, header, id); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	row, state, err := s.read(ctx, id)
	if err != nil {
		return nil, scheduleError(err)
	}
	if version != 0 && version != row.Version {
		return nil, scheduleError(store.ErrScheduleChanged)
	}
	before, now := state, s.cfg.Clock.Now()
	due, changed, err := edit(row, &state, now)
	if err != nil {
		return nil, err
	}
	if changed {
		state.Updated = now.Unix()
		selected := state.Effective(row.ProjectDir) != before.Effective(row.ProjectDir)
		if due != row.Due || selected || state.Status != before.Status {
			state.Problem, state.ProblemSince = "", 0
		}
		row.Due = due
		if err = s.save(ctx, row, state); err != nil {
			return nil, scheduleError(err)
		}
		if before.Problem != "" && (state.Problem == "" || state.Title != before.Title) {
			s.withdraw(ctx, id, before)
		}
		s.changed()
	}
	row, err = s.cfg.Store.Schedule(ctx, id)
	if err != nil {
		return nil, scheduleError(err)
	}
	return s.view(ctx, row)
}

// Update changes the fields the request sets.
func (s *Schedules) Update(
	ctx context.Context, req *connect.Request[orreryv1.SchedulesUpdateRequest],
) (*connect.Response[orreryv1.SchedulesUpdateResponse], error) {
	msg := req.Msg
	wire, err := s.change(ctx, req.Header(), msg.GetId(), msg.GetVersion(),
		func(row store.Schedule, state *schedule.State, now time.Time) (int64, bool, error) {
			if state.Status == schedule.Cancelled {
				return 0, false, scheduleError(errScheduleCancelled)
			}
			if msg.Title != nil {
				title, err := store.CleanTitle(msg.GetTitle())
				if err != nil {
					return 0, false, refuse(connect.CodeInvalidArgument, "title: "+err.Error())
				}
				state.Title = title
			}
			if msg.Prompt != nil {
				state.Prompt = msg.GetPrompt()
			}
			applyOverrides(&state.Overrides, msg.GetOverrides())
			if err := s.check(project{row.ProjectHost, row.ProjectDir}, *state); err != nil {
				return 0, false, err
			}
			if msg.GetTiming() == nil {
				return row.Due, true, nil
			}
			due, err := retime(state, msg.GetTiming(), now)
			if state.Status == schedule.Paused {
				return 0, true, err
			}
			state.Status = schedule.Scheduled
			return due, true, err
		})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&orreryv1.SchedulesUpdateResponse{Schedule: wire}), nil
}

// Pause suppresses a schedule's runs.
func (s *Schedules) Pause(
	ctx context.Context, req *connect.Request[orreryv1.SchedulesPauseRequest],
) (*connect.Response[orreryv1.SchedulesPauseResponse], error) {
	wire, err := s.change(ctx, req.Header(), req.Msg.GetId(), req.Msg.GetVersion(),
		func(row store.Schedule, state *schedule.State, _ time.Time) (int64, bool, error) {
			switch state.Status {
			case schedule.Paused:
				return 0, false, nil
			case schedule.Scheduled:
				state.Status = schedule.Paused
				return 0, true, nil
			}
			return row.Due, false, refuse(
				connect.CodeFailedPrecondition,
				"the schedule is "+state.Status+", so nothing is left to pause",
			)
		})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&orreryv1.SchedulesPauseResponse{Schedule: wire}), nil
}

// Resume lets a paused schedule run again.
func (s *Schedules) Resume(
	ctx context.Context, req *connect.Request[orreryv1.SchedulesResumeRequest],
) (*connect.Response[orreryv1.SchedulesResumeResponse], error) {
	wire, err := s.change(ctx, req.Header(), req.Msg.GetId(), req.Msg.GetVersion(),
		func(row store.Schedule, state *schedule.State, now time.Time) (int64, bool, error) {
			switch state.Status {
			case schedule.Scheduled:
				return row.Due, false, nil
			case schedule.Paused:
			default:
				return 0, false, refuse(
					connect.CodeFailedPrecondition,
					"the schedule is "+state.Status+", so it cannot resume",
				)
			}
			state.Status = schedule.Scheduled
			if state.Timing.Cron == "" {
				return state.Timing.At, true, nil
			}
			next, err := state.Timing.Next(now)
			if err != nil {
				return 0, false, scheduleError(err)
			}
			return next.Unix(), true, nil
		})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&orreryv1.SchedulesResumeResponse{Schedule: wire}), nil
}

// Cancel ends a schedule for good.
func (s *Schedules) Cancel(
	ctx context.Context, req *connect.Request[orreryv1.SchedulesCancelRequest],
) (*connect.Response[orreryv1.SchedulesCancelResponse], error) {
	wire, err := s.change(ctx, req.Header(), req.Msg.GetId(), req.Msg.GetVersion(),
		func(_ store.Schedule, state *schedule.State, _ time.Time) (int64, bool, error) {
			changed := state.Status != schedule.Cancelled
			state.Status = schedule.Cancelled
			return 0, changed, nil
		})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&orreryv1.SchedulesCancelResponse{Schedule: wire}), nil
}

// RunNow starts a conversation at once. A session id that already is a run of the schedule answers with that run.
func (s *Schedules) RunNow(
	ctx context.Context, req *connect.Request[orreryv1.SchedulesRunNowRequest],
) (*connect.Response[orreryv1.SchedulesRunNowResponse], error) {
	row, err := s.reached(ctx, req.Header(), req.Msg.GetId())
	if err != nil {
		return nil, err
	}
	session := req.Msg.GetSession()
	if session == "" {
		if session, err = newSessionID(); err != nil {
			return nil, scheduleError(err)
		}
	} else if err = checkID(session); err != nil {
		return nil, scheduleError(err)
	}
	_, found, err := s.cfg.Store.ScheduleRunOf(ctx, row.ID, session)
	if err == nil && !found {
		if err = s.start(ctx, row.ID, session); err == nil {
			s.changed()
		}
	}
	if err != nil {
		return nil, scheduleError(err)
	}
	// A session id that another conversation holds starts nothing, and leaves no run to find.
	run, found, err := s.cfg.Store.ScheduleRunOf(ctx, row.ID, session)
	if err != nil {
		return nil, scheduleError(err)
	}
	if !found {
		return nil, refuse(connect.CodeInvalidArgument, "session: already names another conversation")
	}
	if row, err = s.cfg.Store.Schedule(ctx, row.ID); err != nil {
		return nil, scheduleError(err)
	}
	wire, err := s.view(ctx, row)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&orreryv1.SchedulesRunNowResponse{Schedule: wire, Run: runWire(run)}), nil
}

// retime resolves timing at now into state and returns the first run's unix seconds.
func retime(state *schedule.State, timing *orreryv1.ScheduleTiming, now time.Time) (int64, error) {
	resolved, err := schedule.Resolve(schedule.Request{
		At: timing.GetAt(), After: timing.GetAfter(), Cron: timing.GetCron(), Zone: timing.GetTimeZone(),
	}, now)
	if err != nil {
		return 0, scheduleError(err)
	}
	next, err := resolved.Next(now)
	if err != nil {
		return 0, scheduleError(err)
	}
	state.Timing = resolved
	return next.Unix(), nil
}

// applyOverrides sets the overrides that wire sets. An empty value drops one.
func applyOverrides(overrides *schedule.Selection, wire *orreryv1.ScheduleOverrides) {
	if wire == nil {
		return
	}
	for _, field := range []struct {
		to   *string
		from *string
	}{
		{&overrides.Host, wire.Host},
		{&overrides.Dir, wire.Dir},
		{&overrides.Harness, wire.Harness},
		{&overrides.Model, wire.Model},
	} {
		if field.from != nil {
			*field.to = strings.TrimSpace(*field.from)
		}
	}
}

// view returns row as the API shows it.
func (s *Schedules) view(ctx context.Context, row store.Schedule) (*orreryv1.Schedule, error) {
	state, err := decodeSchedule(row)
	if err != nil {
		return nil, scheduleError(err)
	}
	runs, err := s.cfg.Store.ScheduleRuns(ctx, row.ID, 0, 1)
	if err != nil {
		return nil, scheduleError(err)
	}
	// A selection that no longer resolves is shown as it was chosen. The problem of the held-up run says what is wrong.
	effective := state.Effective(row.ProjectDir)
	if resolved, resolveErr := s.cfg.Starter.ResolveSelection(effective); resolveErr == nil {
		effective = resolved
	}
	inherited := state.Inherited
	inherited.Dir = row.ProjectDir
	timing := &orreryv1.ScheduleTiming{Cron: state.Timing.Cron, TimeZone: state.Timing.Zone}
	if state.Timing.Cron == "" {
		timing.At = state.Timing.Stamp(time.Unix(state.Timing.At, 0))
	}
	wire := &orreryv1.Schedule{
		Id: row.ID, Project: &orreryv1.ScheduleProject{Host: row.ProjectHost, Dir: row.ProjectDir},
		Title: state.Title, Prompt: state.Prompt, Timing: timing, Status: state.Status, NextRun: row.Due,
		Creator: state.Creator, Inherited: selectionWire(inherited), Overrides: overridesWire(state.Overrides),
		Effective: selectionWire(effective), Problem: state.Problem, ProblemSince: state.ProblemSince,
		RunCount: row.Runs, Created: row.Created, Updated: state.Updated, Version: row.Version,
	}
	if row.Due != 0 {
		wire.NextRunText = state.Timing.Show(time.Unix(row.Due, 0))
	}
	if len(runs) > 0 {
		wire.LatestRun = runWire(runs[0])
	}
	return wire, nil
}

func selectionWire(selection schedule.Selection) *orreryv1.ScheduleSelection {
	return &orreryv1.ScheduleSelection{
		Host: selection.Host, Dir: selection.Dir, Harness: selection.Harness, Model: selection.Model,
	}
}

// overridesWire sets only the overrides in force.
func overridesWire(overrides schedule.Selection) *orreryv1.ScheduleOverrides {
	set := func(value string) *string {
		if value == "" {
			return nil
		}
		return &value
	}
	return &orreryv1.ScheduleOverrides{
		Host: set(
			overrides.Host,
		),
		Dir:     set(overrides.Dir),
		Harness: set(overrides.Harness),
		Model:   set(overrides.Model),
	}
}

func runWire(run store.ScheduleRun) *orreryv1.ScheduleRun {
	trigger, failure := "scheduled", ""
	if run.Due == 0 {
		trigger = "manual"
	}
	if run.State == stateFailed {
		failure = run.FailedReason
	}
	return &orreryv1.ScheduleRun{
		Number:    run.Number,
		Session:   run.Session,
		Trigger:   trigger,
		Due:       run.Due,
		Started:   run.Started,
		Missed:    run.Missed,
		Selection: &orreryv1.ScheduleSelection{Host: run.Host, Dir: run.Dir, Harness: run.Harness, Model: run.Model},
		Title:     run.Title,
		State:     run.State,
		Failure:   failure,
	}
}

// scheduleError maps an error to its Connect code. Errors that already have one keep it.
func scheduleError(err error) error {
	var coded *connect.Error
	if errors.As(err, &coded) {
		return err
	}
	code := connect.CodeInvalidArgument
	switch {
	case errors.Is(err, schedule.ErrTiming):
	case errors.Is(err, store.ErrNoSchedule):
		code = connect.CodeNotFound
	case errors.Is(err, store.ErrScheduleChanged), errors.Is(err, errScheduleCancelled):
		code = connect.CodeFailedPrecondition
	default:
		return commandError(err)
	}
	return errors.Join(connect.NewError(code, fmt.Errorf("schedule: %w", err)))
}
