package enginehost

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/engine/codex"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/hostrelay"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/schedule"
	"github.com/joshsymonds/orrery/internal/store"
)

// How many runs Get answers with when the request names no limit, and at most. scheduleRecentEnded is how many schedules
// that ended a trimmed list of every project keeps.
const (
	scheduleRunsDefault = 20
	scheduleRunsMax     = 100
	scheduleRecentEnded = 20
)

var errScheduleCancelled = errors.New("the schedule is cancelled; create a new one instead")

// project is a project's identity: its host and its directory, grouping verified linked worktrees.
type project struct {
	host, dir string
}

// scheduleCaller is who makes a call. The owner reaches every project, and page tells a call that serve forwards for the
// web page. A conversation has only its own project, and session is its id when it is headless.
type scheduleCaller struct {
	owner, page bool
	project     project
	session     string
}

// reaches reports whether the caller may see the schedules of p.
func (c scheduleCaller) reaches(p project) bool { return c.owner || c.project == p }

// caller verifies who makes the call that header came with. A call that claims to come from a conversation is that
// conversation or is refused: it never falls back to the owner.
func (s *Schedules) caller(ctx context.Context, header http.Header) (scheduleCaller, error) {
	from, named := callerOf(header)
	if from.Session == "" {
		// A pane on another host is vouched for by that host's node, as the controller's own check does here.
		if away := named && hostrelay.VerifiedPaneHost(ctx, header, from.Pane) == from.Host && from.Host != ""; !away &&
			!s.cfg.Owner(ctx) {
			return scheduleCaller{}, refuse(
				connect.CodePermissionDenied,
				"call from a conversation, or from the owner's own shell on the controller",
			)
		}
		if !named {
			return scheduleCaller{owner: true, page: header.Get(protocol.HeaderPage) != ""}, nil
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
		return scheduleCaller{project: s.projectAt(ctx, from.Host, dir)}, nil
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
	own, err := s.projectOf(ctx, row.ID, s.projectAt(ctx, row.Host, row.Dir))
	if err != nil {
		return scheduleCaller{}, err
	}
	return scheduleCaller{project: own, session: row.ID}, nil
}

func (s *Schedules) host(name string) string { return cmp.Or(name, s.cfg.Host) }

// projectOf returns the project of a conversation. One that a schedule started belongs to that schedule's project, wherever
// an override runs it. Any other belongs to the place it runs in.
func (s *Schedules) projectOf(ctx context.Context, session string, place project) (project, error) {
	by, found, err := s.cfg.Store.ScheduleOfRun(ctx, session)
	if err != nil {
		return project{}, scheduleError(err)
	}
	if found {
		return s.projectAt(ctx, by.ProjectHost, by.ProjectDir), nil
	}
	return place, nil
}

func (s *Schedules) projectAt(ctx context.Context, host, dir string) project {
	host = s.host(host)
	return project{host, s.cfg.Starter.ScheduleProjectDir(ctx, host, filepath.Clean(dir))}
}

// includes checks a stored or requested directory against an already resolved
// project. Only inspect a possible worktree of this project on the same host.
func (s *Schedules) includes(ctx context.Context, scope project, host, dir string) bool {
	return host == scope.host && (dir == scope.dir ||
		possibleScheduleDir(dir, scope.dir) && s.projectAt(ctx, host, dir) == scope)
}

// named returns the project that a request names, and false when it names none. A directory without a host is on the
// caller's host. A project the caller does not reach is refused.
func (s *Schedules) named(
	ctx context.Context,
	caller scheduleCaller,
	wire *orreryv1.ScheduleProject,
) (project, bool, error) {
	if wire.GetDir() == "" {
		if wire.GetHost() != "" {
			return project{}, false, refuse(connect.CodeInvalidArgument, "project.dir: name the project's directory")
		}
		return caller.project, !caller.owner, nil
	}
	if !filepath.IsAbs(wire.GetDir()) {
		return project{}, false, refuse(connect.CodeInvalidArgument, "project.dir: must be an absolute path")
	}
	host := cmp.Or(wire.GetHost(), caller.project.host, s.cfg.Host)
	dir := filepath.Clean(wire.GetDir())
	if caller.owner {
		return s.projectAt(ctx, host, dir), true, nil
	}
	if !s.includes(ctx, caller.project, host, dir) {
		return project{}, false, refuse(
			connect.CodePermissionDenied,
			"a conversation reaches only its own project's schedules",
		)
	}
	return caller.project, true, nil
}

// A project action selects the checkout shown on the page. Its path can
// differ from the permission scope shared with a verified primary worktree.
func (c scheduleCaller) checkout(wire *orreryv1.ScheduleProject, scope project) string {
	if c.page && wire.GetDir() != "" {
		if dir := filepath.Clean(wire.GetDir()); dir != scope.dir {
			return dir
		}
	}
	return ""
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
	id, err := idOrNew(msg.GetId())
	if err != nil {
		return nil, err
	}
	// What was saved is the answer, before anything that may have changed since is looked at again.
	row, err := s.saved(ctx, caller, id, msg.GetProject())
	if err == nil {
		return s.created(ctx, row)
	}
	if !errors.Is(err, store.ErrNoSchedule) {
		return nil, err
	}
	defaultHost := s.runDefault(caller, msg)
	creator := cmp.Or(caller.session, msg.GetCreator())
	where, inherited, running, err := s.origin(ctx, caller, msg, defaultHost, creator)
	if err != nil {
		return nil, err
	}
	now := s.cfg.Clock.Now()
	state := schedule.State{
		Prompt:      msg.GetPrompt(),
		Status:      schedule.Scheduled,
		Creator:     creator,
		Checkout:    caller.checkout(msg.GetProject(), where),
		Inherited:   inherited,
		DefaultHost: defaultHost != "",
		Updated:     now.Unix(),
	}
	if state.Title, err = store.CleanTitle(msg.GetTitle()); err != nil {
		return nil, refuse(connect.CodeInvalidArgument, "title: "+err.Error())
	}
	applyOverrides(&state.Overrides, msg.GetOverrides())
	if paneErr := namesModel(caller, creator, state.Overrides); paneErr != nil {
		return nil, paneErr
	}
	if state.Prompt, err = cleanPrompt(state.Prompt); err != nil {
		return nil, err
	}
	due, err := retime(&state, msg.GetTiming(), now)
	if err != nil {
		return nil, err
	}
	runs, err := s.settle(where.dir, state)
	if err != nil {
		return nil, err
	}
	state.Bounded = caller.page && runs != running
	if admitErr := s.admitPage(ctx, where, runs, msg.GetProject(), state); admitErr != nil {
		return nil, admitErr
	}
	row, err = s.create(ctx, caller, store.Schedule{
		ID: id, ProjectHost: where.host, ProjectDir: where.dir, Created: now.Unix(), Due: due,
	}, state)
	if err != nil {
		return nil, err
	}
	return s.created(ctx, row)
}

func (s *Schedules) created(
	ctx context.Context, row store.Schedule,
) (*connect.Response[orreryv1.SchedulesCreateResponse], error) {
	wire, err := s.view(ctx, row)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&orreryv1.SchedulesCreateResponse{Schedule: wire}), nil
}

// idOrNew returns the id a client chose, or a new one when it chose none.
func idOrNew(id string) (string, error) {
	var err error
	if id == "" {
		id, err = newSessionID()
	} else {
		err = checkID(id)
	}
	if err != nil {
		return "", scheduleError(err)
	}
	return id, nil
}

// saved returns the schedule that an earlier try of a create stored under id, or store.ErrNoSchedule. An id that is taken
// outside the project the create names, or outside the caller's reach, is refused.
func (s *Schedules) saved(
	ctx context.Context, caller scheduleCaller, id string, wire *orreryv1.ScheduleProject,
) (store.Schedule, error) {
	row, err := s.cfg.Store.Schedule(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNoSchedule) {
			return row, store.ErrNoSchedule
		}
		return row, scheduleError(err)
	}
	// An exact owner retry does not depend on a worktree still being
	// registered or even reachable. Conversation reach is always checked.
	if caller.owner && wire.GetHost() == row.ProjectHost && filepath.IsAbs(wire.GetDir()) {
		state, decodeErr := decodeSchedule(row)
		if decodeErr != nil {
			return row, scheduleError(decodeErr)
		}
		if filepath.Clean(wire.GetDir()) == cmp.Or(state.Checkout, row.ProjectDir) {
			return row, nil
		}
	}
	where, found, err := s.named(ctx, caller, wire)
	if err != nil {
		return row, err
	}
	if found && !s.includes(ctx, where, row.ProjectHost, row.ProjectDir) {
		return row, refuse(connect.CodeInvalidArgument, "id: already used")
	}
	return row, nil
}

// namesModel refuses a create from a tmux pane that leaves out the harness or the model. Orrery does not see what runs in a
// pane, so it has nothing to inherit, and a default taken in silence would pass for the conversation's own.
func namesModel(caller scheduleCaller, creator string, overrides schedule.Selection) error {
	if caller.owner || creator != "" || overrides.Harness != "" && overrides.Model != "" {
		return nil
	}
	return refuse(
		connect.CodeInvalidArgument,
		"harness and model: name both. Orrery cannot see which ones a conversation in tmux runs, so it cannot inherit them",
	)
}

// create stores a new schedule and returns the stored row, which is another try's when that one came first.
func (s *Schedules) create(
	ctx context.Context, caller scheduleCaller, row store.Schedule, state schedule.State,
) (store.Schedule, error) {
	data, err := encodeSchedule(row.ID, state)
	if err != nil {
		return row, scheduleError(err)
	}
	row.Data = data
	if _, err = s.cfg.Store.CreateSchedule(ctx, row); err != nil {
		return row, scheduleError(err)
	}
	s.changed()
	return s.saved(ctx, caller, row.ID, &orreryv1.ScheduleProject{Host: row.ProjectHost, Dir: row.ProjectDir})
}

// Only owner runs without a creator or explicit host take the fleet default.
// The project still determines which callers reach the schedule.
func (s *Schedules) runDefault(caller scheduleCaller, msg *orreryv1.SchedulesCreateRequest) string {
	if caller.owner && caller.session == "" && msg.GetCreator() == "" &&
		msg.GetProject().GetHost() == "" && msg.GetOverrides().GetHost() == "" {
		return s.cfg.Starter.DefaultHost()
	}
	return ""
}

// origin returns the project of a new schedule, the selection it inherits, and the creator's actual place
// for page admission. Without a creator every page selection needs admission.
func (s *Schedules) origin(
	ctx context.Context, caller scheduleCaller, msg *orreryv1.SchedulesCreateRequest, defaultHost, creator string,
) (where project, inherited schedule.Selection, running project, err error) {
	where, found, err := s.named(ctx, caller, msg.GetProject())
	if err != nil {
		return where, inherited, running, err
	}
	if msg.GetCreator() != "" && msg.GetCreator() != creator {
		return where, inherited, running, refuse(
			connect.CodePermissionDenied,
			"creator: a conversation is its own creator",
		)
	}
	if creator == "" {
		if !found {
			return where, inherited, running, refuse(
				connect.CodeInvalidArgument,
				"name a project or a creator conversation",
			)
		}
		// The default is settled now, so that the schedule keeps what it showed when it was made.
		host := cmp.Or(defaultHost, where.host)
		inherited, err = s.cfg.Starter.ResolveSelection(schedule.Selection{Host: host, Dir: where.dir})
		if err != nil {
			return where, inherited, running, scheduleError(err)
		}
		inherited.Dir = ""
		return where, inherited, running, nil
	}
	if !found {
		where = project{}
	}
	where, inherited, running, err = s.inherit(ctx, caller, where, creator)
	// The creator supplies the model. An explicit page selection supplies
	// the place, even when the creator is a run with its own override.
	if caller.page && msg.GetProject().GetHost() != "" {
		inherited.Host, inherited.Dir = where.host, ""
	}
	return where, inherited, running, err
}

// inherit returns the project of a schedule that creator makes and the selection it takes from that conversation. where is
// the project the request names, or the zero project.
func (s *Schedules) inherit(
	ctx context.Context, caller scheduleCaller, where project, creator string,
) (project, schedule.Selection, project, error) {
	row, err := s.cfg.Store.EngineSession(ctx, creator)
	if errors.Is(err, store.ErrNoEngineSession) || err == nil && row.Kind != store.KindEngine {
		return where, schedule.Selection{}, project{}, refuse(
			connect.CodeInvalidArgument,
			"creator: no such conversation",
		)
	}
	if err != nil {
		return where, schedule.Selection{}, project{}, scheduleError(err)
	}
	place := s.projectAt(ctx, row.Host, row.Dir)
	own, err := s.projectOf(ctx, row.ID, place)
	if err != nil {
		return where, schedule.Selection{}, project{}, err
	}
	where = cmp.Or(where, own)
	// The page names the project it shows the conversation under, which is the place it runs in.
	if where != own && where != place || !caller.reaches(own) {
		return where, schedule.Selection{}, project{}, refuse(
			connect.CodeInvalidArgument,
			"creator: belongs to another project",
		)
	}
	dir := row.Dir
	if place == where {
		dir = ""
	}
	// A new scheduled conversation inherits the model, not the creator's program opt-in.
	if solDaybreak(row.Harness, row.Model) {
		row.Model = codex.SolModel
	}
	return where, schedule.Selection{
		Host: place.host, Dir: dir, Harness: cmp.Or(row.Harness, roles.HarnessClaude), Model: row.Model,
		Effort: row.Effort,
	}, project{place.host, row.Dir}, nil
}

// cleanPrompt refuses a prompt that is blank.
func cleanPrompt(prompt string) (string, error) {
	if strings.TrimSpace(prompt) == "" {
		return "", refuse(connect.CodeInvalidArgument, "prompt: must not be empty; a run sees nothing but this prompt")
	}
	return prompt, nil
}

// settle returns the host and folder that the runs of state execute in, and refuses a selection that no run could use. A
// host that is only away is accepted, and the run waits for it.
func (s *Schedules) settle(projectDir string, state schedule.State) (project, error) {
	selection, err := s.cfg.Starter.ResolveSelection(state.Effective(projectDir))
	if err != nil {
		return project{}, scheduleError(err)
	}
	return project{selection.Host, selection.Dir}, nil
}

// An implicit local selection must still pass the original project
// boundary as well as the selected checkout. A remote default need only
// admit the actual run directory on that host.
func (s *Schedules) admitPage(
	ctx context.Context,
	where, runs project,
	wire *orreryv1.ScheduleProject,
	state schedule.State,
) error {
	if wire.GetHost() == "" && state.Checkout != "" && runs.host == where.host && runs.dir == state.Checkout {
		primary := state
		primary.Checkout = ""
		if err := s.admit(ctx, where.dir, primary); err != nil {
			return err
		}
	}
	return s.admit(ctx, where.dir, state)
}

// admit refuses a selection that the page chose in a folder where it may not start a conversation. It only tells the
// owner early: each run is admitted again when it starts, which also covers a host that is away now. It may wait for the
// host, so it is called without the lock.
func (s *Schedules) admit(ctx context.Context, projectDir string, state schedule.State) error {
	if !state.Bounded {
		return nil
	}
	runs, err := s.settle(projectDir, state)
	if err != nil {
		return err
	}
	ctx, cancel := clock.WithTimeout(ctx, s.cfg.Clock, manualPlaceWait)
	defer cancel()
	if _, err = s.cfg.Admit(ctx, runs.host, runs.dir); err != nil && !errors.Is(err, ErrHostUnreachable) {
		return scheduleError(err)
	}
	return nil
}

// reselect applies the overrides of an update to state and settles the selection when they change it. A stored selection
// that no longer resolves holds the run up and says so, and does not stand in the way of other edits. It reports whether the
// runs moved to another host or folder. Only then does the caller decide whether they are bounded.
func (s *Schedules) reselect(
	caller scheduleCaller, projectDir string, state *schedule.State, wire *orreryv1.ScheduleOverrides,
) (moved bool, err error) {
	before, was := state.Overrides, state.Effective(projectDir)
	if applyOverrides(&state.Overrides, wire); state.Overrides == before {
		return false, nil
	}
	runs, err := s.settle(projectDir, *state)
	if err != nil || runs == (project{was.Host, was.Dir}) {
		return false, err
	}
	state.Bounded = caller.page
	return true, nil
}

// projectDirs includes schedules saved before the host could verify a
// worktree. Resolve distinct candidates before counting or paging, without
// rewriting their original projects or loading unrelated schedule bodies.
func (s *Schedules) projectDirs(ctx context.Context, scope project) ([]string, error) {
	candidates, err := s.cfg.Store.ScheduleWorktreeDirs(ctx, scope.host)
	if err != nil {
		return nil, scheduleError(err)
	}
	// Share one wait across all probes, even when the caller has no deadline.
	probe, cancel := context.WithTimeout(ctx, manualPlaceWait)
	defer cancel()
	// Keep node work bounded, with stable input order for every page.
	const parallel = 8
	include := make([]bool, len(candidates))
	var group sync.WaitGroup
	for first := range min(parallel, len(candidates)) {
		group.Go(func() {
			for i := first; i < len(candidates) && probe.Err() == nil; i += parallel {
				dir := candidates[i]
				include[i] = dir != scope.dir && s.includes(probe, scope, scope.host, dir)
			}
		})
	}
	group.Wait()
	if probeErr := probe.Err(); probeErr != nil {
		return nil, scheduleError(probeErr)
	}
	dirs := []string{scope.dir}
	for i, ok := range include {
		if ok {
			dirs = append(dirs, candidates[i])
		}
	}
	return dirs, nil
}

// List returns the schedules the caller asked for and reaches.
func (s *Schedules) List(
	ctx context.Context, req *connect.Request[orreryv1.SchedulesListRequest],
) (*connect.Response[orreryv1.SchedulesListResponse], error) {
	caller, err := s.caller(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	where, found, err := s.named(ctx, caller, req.Msg.GetProject())
	if err != nil {
		return nil, err
	}
	resp := &orreryv1.SchedulesListResponse{}
	var rows []store.Schedule
	var dirs []string
	if found {
		dirs, err = s.projectDirs(ctx, where)
		if err != nil {
			return nil, err
		}
		dir := cmp.Or(caller.checkout(req.Msg.GetProject(), where), where.dir)
		resp.Project = &orreryv1.ScheduleProject{Host: where.host, Dir: dir}
	}
	switch {
	case req.Msg.IndexOffset != nil:
		if req.Msg.GetIndexOffset() < 0 || req.Msg.TrimEnded {
			return nil, refuse(
				connect.CodeInvalidArgument,
				"index_offset must be nonnegative and used without trim_ended",
			)
		}
		var total int64
		rows, total, err = s.cfg.Store.ScheduleIndex(
			ctx,
			where.host,
			dirs,
			!found,
			req.Msg.GetIndexOffset(),
			scheduleRecentEnded,
		)
		resp.IndexTotal = &total
	case found:
		rows, err = s.cfg.Store.ProjectSchedules(ctx, where.host, dirs)
	case req.Msg.TrimEnded:
		rows, err = s.cfg.Store.RecentSchedules(ctx, scheduleRecentEnded)
	default:
		rows, err = s.cfg.Store.AllSchedules(ctx)
	}
	if err != nil {
		return nil, scheduleError(err)
	}
	if resp.Schedules, err = s.views(ctx, rows); err != nil {
		return nil, err
	}
	if caller.page {
		if err = s.pageCheckouts(ctx, resp.Schedules); err != nil {
			return nil, scheduleError(err)
		}
	}
	return connect.NewResponse(resp), nil
}

// A job saved while its host was away may have no stored primary. Use
// the same passive checkout reports as the Shipper inventory for display
// only. Access checks and launches still use the original schedule.
func (s *Schedules) pageCheckouts(ctx context.Context, schedules []*orreryv1.Schedule) error {
	pending := make(map[string][]*orreryv1.Schedule)
	for _, job := range schedules {
		host := s.host(job.Project.Host)
		if host != s.cfg.Host && job.PrimaryDir == "" {
			pending[host] = append(pending[host], job)
		}
	}
	if len(pending) == 0 {
		return nil
	}
	reports, err := s.cfg.Store.HostReports(ctx)
	if err != nil {
		return fmt.Errorf("read scheduled checkout reports: %w", err)
	}
	for _, report := range reports {
		jobs := pending[report.Host]
		var hb fleetv1.Heartbeat
		if len(jobs) == 0 || proto.Unmarshal(report.Heartbeat, &hb) != nil {
			continue
		}
		for _, job := range jobs {
			job.PrimaryDir = reportedPrimary(hb.Checkouts, job.Project.Dir)
		}
	}
	return nil
}

// Stop at the nearest checkout, including an independent nested repository.
func reportedPrimary(checkouts map[string]string, dir string) string {
	for at := dir; filepath.IsAbs(at); at = filepath.Dir(at) {
		if root := checkouts[at]; filepath.IsAbs(root) {
			if root != at {
				return root
			}
			break
		}
		if filepath.Dir(at) == at {
			break
		}
	}
	return ""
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
	_, row, err := s.reached(ctx, req.Header(), req.Msg.GetId())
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

// reached returns the caller, and the schedule id when the caller reaches its project. A schedule of another project answers as an unknown
// id does, so a conversation learns nothing about it.
func (s *Schedules) reached(
	ctx context.Context, header http.Header, id string,
) (scheduleCaller, store.Schedule, error) {
	caller, err := s.caller(ctx, header)
	if err != nil {
		return caller, store.Schedule{}, err
	}
	row, err := s.cfg.Store.Schedule(ctx, id)
	if err != nil {
		return caller, row, scheduleError(err)
	}
	if !caller.owner && !s.includes(ctx, caller.project, row.ProjectHost, row.ProjectDir) {
		return caller, store.Schedule{}, scheduleError(store.ErrNoSchedule)
	}
	return caller, row, nil
}

// change applies edit to schedule id under the lock and stores the result. edit returns the new due time. A change that
// edit reports as none stores nothing. version, when not 0, is the version the caller read.
func (s *Schedules) change(
	ctx context.Context, header http.Header, id string, version int64,
	edit func(row store.Schedule, state *schedule.State, now time.Time) (due int64, changed bool, err error),
) (*orreryv1.Schedule, error) {
	if _, _, err := s.reached(ctx, header, id); err != nil {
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
			state = state.WithoutProblem()
		}
		row.Due = due
		if err = s.save(ctx, row, state); err != nil {
			return nil, scheduleError(err)
		}
		if before.Problem != "" && state.Problem == "" {
			s.withdraw(ctx, before)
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
	caller, stored, err := s.reached(ctx, req.Header(), msg.GetId())
	if err != nil {
		return nil, err
	}
	next, err := decodeSchedule(stored)
	if err != nil {
		return nil, scheduleError(err)
	}
	moved, err := s.reselect(caller, stored.ProjectDir, &next, msg.GetOverrides())
	if err != nil {
		return nil, err
	}
	if moved {
		if admitErr := s.admit(ctx, stored.ProjectDir, next); admitErr != nil {
			return nil, admitErr
		}
	}
	wire, err := s.change(ctx, req.Header(), msg.GetId(), msg.GetVersion(),
		func(row store.Schedule, state *schedule.State, now time.Time) (int64, bool, error) {
			due, editErr := s.edit(caller, row, state, msg, now)
			return due, true, editErr
		})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&orreryv1.SchedulesUpdateResponse{Schedule: wire}), nil
}

// edit applies msg to state, the state of row, and returns the new due time.
func (s *Schedules) edit(
	caller scheduleCaller,
	row store.Schedule,
	state *schedule.State,
	msg *orreryv1.SchedulesUpdateRequest,
	now time.Time,
) (int64, error) {
	if state.Status == schedule.Cancelled {
		return 0, scheduleError(errScheduleCancelled)
	}
	var err error
	if msg.Title != nil {
		if state.Title, err = store.CleanTitle(msg.GetTitle()); err != nil {
			return 0, refuse(connect.CodeInvalidArgument, "title: "+err.Error())
		}
	}
	if msg.Prompt != nil {
		if state.Prompt, err = cleanPrompt(msg.GetPrompt()); err != nil {
			return 0, err
		}
	}
	if _, err = s.reselect(caller, row.ProjectDir, state, msg.GetOverrides()); err != nil {
		return 0, err
	}
	if msg.GetTiming() == nil {
		return row.Due, nil
	}
	due, err := retime(state, msg.GetTiming(), now)
	if state.Status == schedule.Paused {
		return 0, err
	}
	state.Status = schedule.Scheduled
	return due, err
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
	_, row, err := s.reached(ctx, req.Header(), req.Msg.GetId())
	if err != nil {
		return nil, err
	}
	session, err := idOrNew(req.Msg.GetSession())
	if err != nil {
		return nil, err
	}
	_, found, err := s.cfg.Store.ScheduleRunOf(ctx, row.ID, session)
	if err == nil && !found {
		if _, err = s.start(ctx, row.ID, session); err == nil {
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
		return nil, scheduleError(errRunElsewhere)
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
	wires, err := s.views(ctx, []store.Schedule{row})
	if err != nil {
		return nil, err
	}
	return wires[0], nil
}

// views returns rows as the API shows them. It reads their newest runs and the provider routing once for all of them.
func (s *Schedules) views(ctx context.Context, rows []store.Schedule) ([]*orreryv1.Schedule, error) {
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	latest, err := s.cfg.Store.LatestScheduleRuns(ctx, ids)
	if err != nil {
		return nil, scheduleError(err)
	}
	resolve := s.cfg.Starter.SelectionResolver()
	wires := make([]*orreryv1.Schedule, 0, len(rows))
	for _, row := range rows {
		wire, viewErr := scheduleWire(row, resolve)
		if viewErr != nil {
			return nil, scheduleError(viewErr)
		}
		if run, found := latest[row.ID]; found {
			wire.LatestRun = runWire(run)
		}
		wires = append(wires, wire)
	}
	return wires, nil
}

// scheduleWire returns row as the API shows it, without its newest run.
func scheduleWire(
	row store.Schedule, resolve func(schedule.Selection) (schedule.Selection, error),
) (*orreryv1.Schedule, error) {
	state, err := decodeSchedule(row)
	if err != nil {
		return nil, err
	}
	// A selection that no longer resolves is shown as it was chosen. The problem of the held-up run says what is wrong.
	effective := state.Effective(row.ProjectDir)
	if resolved, resolveErr := resolve(effective); resolveErr == nil {
		effective = resolved
	}
	inherited := state.Inherited
	projectDir := cmp.Or(state.Checkout, row.ProjectDir)
	inherited.Dir = cmp.Or(inherited.Dir, projectDir)
	timing := &orreryv1.ScheduleTiming{Cron: state.Timing.Cron, TimeZone: state.Timing.Zone}
	if state.Timing.Cron == "" {
		timing.At = state.Timing.Stamp(time.Unix(state.Timing.At, 0))
	}
	wire := &orreryv1.Schedule{
		Id: row.ID, Project: &orreryv1.ScheduleProject{Host: row.ProjectHost, Dir: projectDir},
		Title: state.Title, Prompt: state.Prompt, Timing: timing, Status: state.Status, NextRun: row.Due,
		Creator: state.Creator, Inherited: selectionWire(inherited), Overrides: overridesWire(state.Overrides),
		Effective: selectionWire(effective), Problem: state.Problem, ProblemSince: state.ProblemSince,
		RunCount: row.Runs, Created: row.Created, Updated: state.Updated, Version: row.Version,
	}
	if projectDir != row.ProjectDir {
		wire.PrimaryDir = row.ProjectDir
	}
	if row.Due != 0 {
		wire.NextRunText = state.Timing.Show(time.Unix(row.Due, 0))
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
	case errors.Is(err, schedule.ErrTiming), errors.Is(err, errRunElsewhere):
	case errors.Is(err, store.ErrNoSchedule):
		code = connect.CodeNotFound
	case errors.Is(err, store.ErrScheduleChanged), errors.Is(err, errScheduleCancelled):
		code = connect.CodeFailedPrecondition
	default:
		return commandError(err)
	}
	return errors.Join(connect.NewError(code, fmt.Errorf("schedule: %w", err)))
}
