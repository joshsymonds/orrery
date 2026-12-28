package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// ErrNoSchedule reports an id that names no project schedule.
var ErrNoSchedule = errors.New("no such schedule")

// ErrScheduleChanged reports a write against a version that is no longer the stored one.
var ErrScheduleChanged = errors.New("the schedule changed since it was read")

// Schedule is a stored project schedule. ProjectHost and ProjectDir identify its project. Due is the unix seconds of its
// next scheduled run, 0 when none is planned, and Runs counts the conversations it started. Data is its schedule.State.
type Schedule struct {
	ID, ProjectHost, ProjectDir string
	Version, Created, Due, Runs int64
	Data                        []byte
}

// ScheduleRun is a conversation that a schedule started, as it was started. Due is 0 for a manual run, and Missed counts
// the earlier matches the run stands in for. Title, State and Reason are the conversation's now, empty once its row is
// gone.
type ScheduleRun struct {
	ScheduleID, Session        string
	Number                     int64
	Due, Started, Missed       int64
	Host, Dir, Harness, Model  string
	Title, State, FailedReason string
}

// ScheduleLaunch records Run and settles its schedule: Due and Data replace the stored ones. Committed with the ops that
// create the run's session, it makes the conversation and the schedule's advance one write, so no crash leaves one without
// the other.
//
// It applies whatever version is stored, because the Writer keeps a refused batch and sends it again, which would hold up
// every session. The scheduler holds its lock from reading the schedule until this is stored, so no edit is lost.
type ScheduleLaunch struct {
	Run  ScheduleRun
	Due  int64
	Data []byte
}

func (op ScheduleLaunch) applyEngine(ctx context.Context, queries *sqlcgen.Queries, _ time.Time) error {
	run := op.Run
	if _, err := queries.AddScheduleRun(ctx, sqlcgen.AddScheduleRunParams{
		ID: run.ScheduleID, SessionID: run.Session, RunDue: run.Due, Started: run.Started, Missed: run.Missed,
		Host: run.Host, Dir: run.Dir, Harness: run.Harness, Model: run.Model, NextDue: op.Due, Data: op.Data,
	}); err != nil {
		return fmt.Errorf("record run of schedule %s: %w", run.ScheduleID, err)
	}
	return nil
}

// EngineTitle titles an engine session that has no title. It appends no event.
type EngineTitle struct {
	ID, Title string
}

func (op EngineTitle) applyEngine(ctx context.Context, queries *sqlcgen.Queries, _ time.Time) error {
	if err := queries.SetSessionTitle(ctx, sqlcgen.SetSessionTitleParams{Title: op.Title, ID: op.ID}); err != nil {
		return fmt.Errorf("set title of session %s: %w", op.ID, err)
	}
	return nil
}

// CreateSchedule stores row at version 1. It reports false, and stores nothing, when the id is taken.
func (s *Store) CreateSchedule(ctx context.Context, row Schedule) (bool, error) {
	var stored int64
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		var err error
		stored, err = queries.InsertSchedule(ctx, sqlcgen.InsertScheduleParams{
			ID: row.ID, ProjectHost: row.ProjectHost, ProjectDir: row.ProjectDir, Created: row.Created, Due: row.Due,
			Data: row.Data,
		})
		if err != nil {
			return fmt.Errorf("insert schedule %s: %w", row.ID, err)
		}
		return nil
	})
	return stored > 0, err
}

// SaveSchedule replaces the due time and data of row, whose Version is the one it was read at. It returns
// ErrScheduleChanged when another write came first.
func (s *Store) SaveSchedule(ctx context.Context, row Schedule) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		saved, err := queries.SaveSchedule(ctx, sqlcgen.SaveScheduleParams{
			ID: row.ID, Version: row.Version, Due: row.Due, Data: row.Data,
		})
		if err != nil {
			return fmt.Errorf("save schedule %s: %w", row.ID, err)
		}
		if saved == 0 {
			return ErrScheduleChanged
		}
		return nil
	})
}

// Schedule returns the schedule with id, or ErrNoSchedule.
func (s *Store) Schedule(ctx context.Context, id string) (Schedule, error) {
	row, err := sqlcgen.New(s.read).GetSchedule(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return Schedule{}, ErrNoSchedule
	}
	if err != nil {
		return Schedule{}, fmt.Errorf("read schedule %s: %w", id, err)
	}
	return scheduleOf(row), nil
}

// ScheduleWorktreeDirs returns distinct stored paths that may need worktree
// verification. A match here alone grants no access.
func (s *Store) ScheduleWorktreeDirs(ctx context.Context, host string) ([]string, error) {
	dirs, err := sqlcgen.New(s.read).ScheduleWorktreeDirs(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("list schedule worktree directories on %s: %w", host, err)
	}
	return dirs, nil
}

// ProjectSchedules lists one project's verified directories together, newest created first.
func (s *Store) ProjectSchedules(ctx context.Context, host string, dirs []string) ([]Schedule, error) {
	rows, err := sqlcgen.New(s.read).ListSchedules(ctx, sqlcgen.ListSchedulesParams{ProjectHost: host, Dirs: dirs})
	if err != nil {
		return nil, fmt.Errorf("list project schedules on %s: %w", host, err)
	}
	return mapInOrder(rows, scheduleOf), nil
}

// AllSchedules returns the schedules of every project, newest created first.
func (s *Store) AllSchedules(ctx context.Context) ([]Schedule, error) {
	rows, err := sqlcgen.New(s.read).ListAllSchedules(ctx)
	if err != nil {
		return nil, fmt.Errorf("list schedules: %w", err)
	}
	return mapInOrder(rows, scheduleOf), nil
}

// PlannedSchedules returns the schedules with a scheduled run ahead or due, the earliest first.
func (s *Store) PlannedSchedules(ctx context.Context) ([]Schedule, error) {
	rows, err := sqlcgen.New(s.read).PlannedSchedules(ctx)
	if err != nil {
		return nil, fmt.Errorf("list planned schedules: %w", err)
	}
	return mapInOrder(rows, scheduleOf), nil
}

// ScheduleRuns returns at most limit runs of schedule id numbered below before, or its newest when before is 0, newest
// first.
func (s *Store) ScheduleRuns(ctx context.Context, id string, before int64, limit int32) ([]ScheduleRun, error) {
	rows, err := sqlcgen.New(s.read).ListScheduleRuns(ctx, sqlcgen.ListScheduleRunsParams{
		ScheduleID: id, Before: before, Count: limit,
	})
	if err != nil {
		return nil, fmt.Errorf("list runs of schedule %s: %w", id, err)
	}
	return mapInOrder(rows, scheduleRunOf), nil
}

// LatestScheduleRuns returns the newest run of each of the schedules ids, by the schedule's id. A schedule with no run has
// no entry.
func (s *Store) LatestScheduleRuns(ctx context.Context, ids []string) (map[string]ScheduleRun, error) {
	rows, err := sqlcgen.New(s.read).LatestScheduleRuns(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("list the newest runs of %d schedules: %w", len(ids), err)
	}
	latest := make(map[string]ScheduleRun, len(rows))
	for _, row := range rows {
		latest[row.ScheduleID] = scheduleRunOf(sqlcgen.ListScheduleRunsRow(row))
	}
	return latest, nil
}

// ScheduleOfRun returns the schedule that started session, and false when none did. A run is kept after its session's row
// is pruned.
func (s *Store) ScheduleOfRun(ctx context.Context, session string) (Schedule, bool, error) {
	row, err := sqlcgen.New(s.read).GetScheduleOfRun(ctx, session)
	if errors.Is(err, sql.ErrNoRows) {
		return Schedule{}, false, nil
	}
	if err != nil {
		return Schedule{}, false, fmt.Errorf("find the schedule of run %s: %w", session, err)
	}
	return scheduleOf(row), true, nil
}

func scheduleRunOf(row sqlcgen.ListScheduleRunsRow) ScheduleRun {
	return ScheduleRun{
		ScheduleID: row.ScheduleID, Session: row.SessionID, Number: row.Number, Due: row.Due, Started: row.Started,
		Missed: row.Missed, Host: row.Host, Dir: row.Dir, Harness: row.Harness, Model: row.Model, Title: row.Title,
		State: row.State, FailedReason: row.Reason,
	}
}

// ScheduleRunOf returns the run of schedule id that started session, and false when that schedule did not start it.
func (s *Store) ScheduleRunOf(ctx context.Context, id, session string) (ScheduleRun, bool, error) {
	number, err := sqlcgen.New(s.read).ScheduleRunNumber(
		ctx, sqlcgen.ScheduleRunNumberParams{ScheduleID: id, SessionID: session},
	)
	if errors.Is(err, sql.ErrNoRows) {
		return ScheduleRun{}, false, nil
	}
	if err != nil {
		return ScheduleRun{}, false, fmt.Errorf("find run %s of schedule %s: %w", session, id, err)
	}
	runs, err := s.ScheduleRuns(ctx, id, number+1, 1)
	if err != nil || len(runs) == 0 {
		return ScheduleRun{}, false, err
	}
	return runs[0], true, nil
}

// PaneDir returns the directory of the conversation in the pane that caller names, and false when no stored row, or more
// than one, could be that pane. A stored server is the -L or -S flag of its tmux server, and a caller names the socket.
func (s *Store) PaneDir(ctx context.Context, caller Caller) (string, bool, error) {
	rows, err := sqlcgen.New(s.read).PanePlaces(ctx, sqlcgen.PanePlacesParams{Host: caller.Host, Pane: caller.Pane})
	if err != nil {
		return "", false, fmt.Errorf("find pane %s on %s: %w", caller.Pane, caller.Host, err)
	}
	socket := strings.TrimPrefix(caller.Server, "-S ")
	dirs := map[string]bool{}
	for _, row := range rows {
		name, named := strings.CutPrefix(row.Server, "-L ")
		if row.Server == caller.Server || named && path.Base(socket) == name ||
			row.Server == "" && path.Base(socket) == "default" {
			dirs[row.Dir] = true
		}
	}
	for dir := range dirs {
		return dir, len(dirs) == 1 && dir != "", nil
	}
	return "", false, nil
}

func scheduleOf(row sqlcgen.ProjectSchedule) Schedule {
	return Schedule{
		ID:          row.ID,
		ProjectHost: row.ProjectHost,
		ProjectDir:  row.ProjectDir,
		Version:     row.Version,
		Created:     row.Created,
		Due:         row.Due,
		Runs:        row.Runs,
		Data:        row.Data,
	}
}

// RecentSchedules returns active and paused schedules and the newest ended ones.
func (s *Store) RecentSchedules(ctx context.Context, recent int32) ([]Schedule, error) {
	rows, err := sqlcgen.New(s.read).RecentSchedules(ctx, recent)
	if err != nil {
		return nil, fmt.Errorf("recent schedules: %w", err)
	}
	return mapInOrder(rows, scheduleOf), nil
}

// ScheduleIndex pages one caller's schedules in active-first order. The count
// needs no schedule bodies and lets the caller narrow its page by byte size.
func (s *Store) ScheduleIndex(
	ctx context.Context,
	host string,
	dirs []string,
	every bool,
	skip int64,
	limit int32,
) ([]Schedule, int64, error) {
	q := sqlcgen.New(s.read)
	total, err := q.ScheduleCount(ctx, sqlcgen.ScheduleCountParams{EveryProject: every, Host: host, Dirs: dirs})
	if err != nil {
		return nil, 0, fmt.Errorf("count schedules: %w", err)
	}
	rows, err := q.ScheduleIndex(
		ctx,
		sqlcgen.ScheduleIndexParams{EveryProject: every, Host: host, Dirs: dirs, Skipped: skip, PageSize: limit},
	)
	if err != nil {
		return nil, 0, fmt.Errorf("index schedules: %w", err)
	}
	return mapInOrder(rows, scheduleOf), total, nil
}
