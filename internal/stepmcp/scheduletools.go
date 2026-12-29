package stepmcp

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"connectrpc.com/connect"
	"github.com/google/jsonschema-go/jsonschema"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/rpcretry"
	"github.com/joshsymonds/orrery/internal/schedule"
)

// The actions of schedule_control.
const (
	schedulePause  = "pause"
	scheduleResume = "resume"
	scheduleCancel = "cancel"
	scheduleRunNow = "run_now"
)

// WithSchedules serves the project schedule tools with client.
func WithSchedules(client orreryv1connect.SchedulesClient) Option {
	return func(s *serverOptions) { s.schedules = client }
}

// scheduleCreateArgs is the arguments of schedule_create, described for its input schema.
type scheduleCreateArgs struct {
	Title    string `json:"title"              jsonschema:"title of the schedule and of each conversation it starts"`
	Prompt   string `json:"prompt"             jsonschema:"the whole opening prompt of each run. A run sees nothing of this conversation, so state the goal, where to look and what to report"`
	At       string `json:"at,omitempty"       jsonschema:"one run at this time: RFC 3339, or a date and time such as 2027-01-04 09:00 in timeZone"`
	After    string `json:"after,omitempty"    jsonschema:"one run this long from now, such as 10d, 2w, 90m or 1d12h"`
	Cron     string `json:"cron,omitempty"     jsonschema:"recurring runs: five cron fields (minute hour day-of-month month day-of-week) in timeZone"`
	TimeZone string `json:"timeZone,omitempty" jsonschema:"IANA zone such as Asia/Tokyo. Default: the controller's zone"`
	Host     string `json:"host,omitempty"     jsonschema:"run on this host in place of this conversation's"`
	Dir      string `json:"dir,omitempty"      jsonschema:"run in this absolute directory in place of the project's, for a host that keeps the project elsewhere"`
	Harness  string `json:"harness,omitempty"  jsonschema:"run with this harness in place of this conversation's. A conversation in tmux must name its harness and model, which Orrery cannot see there"`
	Model    string `json:"model,omitempty"    jsonschema:"run with this model in place of this conversation's"`
	Project  string `json:"project,omitempty"  jsonschema:"the project's absolute directory. A conversation leaves it out: its own project is used"`
	// ProjectHost says which project it is, and Host where it runs.
	ProjectHost string `json:"projectHost,omitempty" jsonschema:"the host that project is on. Default: this conversation's, or the controller"`
}

// scheduleListArgs is the arguments of schedule_list, described for its input schema.
type scheduleListArgs struct {
	Project     string `json:"project,omitempty"     jsonschema:"the project's absolute directory. A conversation leaves it out: its own project is used"`
	ProjectHost string `json:"projectHost,omitempty" jsonschema:"the host that project is on. Default: this conversation's, or the controller"`
	Skip        int    `json:"skip,omitempty"        jsonschema:"leave out this many from the start, to read the ones an earlier list did not show"`
}

// scheduleGetArgs is the arguments of schedule_get, described for its input schema.
type scheduleGetArgs struct {
	ID         string `json:"id"                   jsonschema:"the schedule's id"`
	RunsBefore int64  `json:"runsBefore,omitempty" jsonschema:"show the runs numbered below this. Default: the newest"`
}

// scheduleUpdateArgs is the arguments of schedule_update, described for its input schema.
type scheduleUpdateArgs struct {
	ID       string  `json:"id"                 jsonschema:"the schedule's id"`
	Version  int64   `json:"version,omitempty"  jsonschema:"the version you read. The change is refused if the schedule has changed since. Default: change it whatever its version"`
	Title    *string `json:"title,omitempty"    jsonschema:"new title"`
	Prompt   *string `json:"prompt,omitempty"   jsonschema:"new prompt, whole"`
	At       string  `json:"at,omitempty"       jsonschema:"new time of its one run, as in schedule_create"`
	After    string  `json:"after,omitempty"    jsonschema:"new time of its one run, this long from now"`
	Cron     string  `json:"cron,omitempty"     jsonschema:"new recurring schedule"`
	TimeZone string  `json:"timeZone,omitempty" jsonschema:"zone of the new at, after or cron"`
	Host     *string `json:"host,omitempty"     jsonschema:"new host override. An empty string goes back to the inherited host"`
	Dir      *string `json:"dir,omitempty"      jsonschema:"new directory override. An empty string goes back to the project's directory"`
	Harness  *string `json:"harness,omitempty"  jsonschema:"new harness override. An empty string goes back to the inherited one"`
	Model    *string `json:"model,omitempty"    jsonschema:"new model override. An empty string goes back to the inherited one"`
}

// scheduleControlArgs is the arguments of schedule_control, described for its input schema.
type scheduleControlArgs struct {
	ID     string `json:"id"     jsonschema:"the schedule's id"`
	Action string `json:"action" jsonschema:"what to do"`
}

// scheduleView is a schedule as the tools show it.
type scheduleView struct {
	ID        string            `json:"id"`
	Title     string            `json:"title"`
	Project   placeView         `json:"project"`
	Status    string            `json:"status"`
	Prompt    string            `json:"prompt"`
	At        string            `json:"at,omitempty"`
	Cron      string            `json:"cron,omitempty"`
	TimeZone  string            `json:"timeZone"`
	NextRun   string            `json:"nextRun,omitempty"`
	RunsWith  placeView         `json:"runsWith"`
	Inherited placeView         `json:"inherited"`
	Overrides *placeView        `json:"overrides,omitempty"`
	Creator   string            `json:"creator,omitempty"`
	Problem   string            `json:"problem,omitempty"`
	RunCount  int64             `json:"runCount"`
	LatestRun *scheduleRunView  `json:"latestRun,omitempty"`
	Runs      []scheduleRunView `json:"runs,omitempty"`
	Version   int64             `json:"version"`
}

// placeView is a selection, or a project when it has only a host and a directory.
type placeView struct {
	Host    string `json:"host,omitempty"`
	Dir     string `json:"dir,omitempty"`
	Harness string `json:"harness,omitempty"`
	Model   string `json:"model,omitempty"`
}

// scheduleRunView is a run as the tools show it. Session is the conversation's id.
type scheduleRunView struct {
	Number   int64     `json:"number"`
	Session  string    `json:"session"`
	Trigger  string    `json:"trigger"`
	Due      string    `json:"due,omitempty"`
	Started  string    `json:"started"`
	Missed   int64     `json:"missed,omitempty"`
	RanWith  placeView `json:"ranWith"`
	State    string    `json:"state,omitempty"`
	Failure  string    `json:"failure,omitempty"`
	RunTitle string    `json:"title,omitempty"`
}

// scheduleTools returns the project schedule tools, or none without a client.
func scheduleTools(set serverOptions) ([]Tool, error) {
	if set.schedules == nil {
		return nil, nil
	}
	tools := scheduleCaller{client: set.schedules, clock: set.clock}
	create, err := argumentSchema[scheduleCreateArgs](nil)
	if err != nil {
		return nil, err
	}
	list, err := argumentSchema[scheduleListArgs](nil)
	if err != nil {
		return nil, err
	}
	get, err := argumentSchema[scheduleGetArgs](nil)
	if err != nil {
		return nil, err
	}
	update, err := argumentSchema[scheduleUpdateArgs](nil)
	if err != nil {
		return nil, err
	}
	control, err := argumentSchema[scheduleControlArgs](func(root *jsonschema.Schema) {
		root.Properties["action"].Enum = []any{schedulePause, scheduleResume, scheduleCancel, scheduleRunNow}
	})
	if err != nil {
		return nil, err
	}
	description := "Schedule a prompt for this project. Each run starts a fresh conversation the owner sees, and the " +
		"schedule outlives this one. Give one of at, after or cron."
	if set.hasWakes() {
		description += " To wake this conversation once, use wake_when with at."
	} else {
		description += " To wake this conversation itself, use CronCreate."
	}
	return []Tool{
		{
			Name:        "schedule_create",
			Description: description,
			InputSchema: create,
			Handler:     tools.create,
		},
		{
			Name: "schedule_list",
			Description: "List this project's schedules, the ones still to run first: status, next run, host, model and " +
				"newest run. schedule_get shows the rest of one. A long list says how many it leaves out.",
			InputSchema: list,
			Handler:     tools.list,
		},
		{
			Name:        "schedule_get",
			Description: "Show one schedule with its whole prompt, any problem holding it up, and the conversations it started.",
			InputSchema: get,
			Handler:     tools.get,
		},
		{
			Name:        "schedule_update",
			Description: "Change a schedule's title, prompt, timing or selection. Only the fields given change, for future runs.",
			InputSchema: update,
			Handler:     tools.update,
		},
		{
			Name: "schedule_control",
			Description: "Pause, resume or cancel a schedule, or start a run of it now. A cancel is final, and keeps the " +
				"conversations it started.",
			InputSchema: control,
			Handler:     tools.control,
		},
	}, nil
}

// scheduleCaller answers the schedule tools with client. A call that a second try cannot repeat is tried again across an
// orreryd restart, and any other only while it was never sent.
type scheduleCaller struct {
	client orreryv1connect.SchedulesClient
	clock  rpcretry.Clock
}

// callSchedules decodes a tool's arguments, builds its request, and returns the answer of call as show renders it.
func callSchedules[Args, Req, Resp any](
	ctx context.Context, s scheduleCaller, call Call, retryable func(error) bool, build func(Args) (*Req, error),
	send func(orreryv1connect.SchedulesClient, context.Context, *connect.Request[Req]) (*connect.Response[Resp], error),
	show func(*Resp) any,
) (ToolResult, error) {
	var args Args
	if err := decodeArguments(call.Arguments, &args); err != nil {
		return ToolResult{}, err
	}
	msg, err := build(args)
	if err != nil {
		return ToolResult{}, err
	}
	var answer *Resp
	err = rpcretry.Do(ctx, s.clock, retryable, func(callCtx context.Context) error {
		resp, callErr := send(s.client, callCtx, connect.NewRequest(msg))
		if callErr == nil {
			answer = resp.Msg
		}
		return callErr
	})
	if err != nil {
		return toolFailure(err), nil
	}
	return textResult(show(answer))
}

func (s scheduleCaller) create(ctx context.Context, call Call) (ToolResult, error) {
	return callSchedules(ctx, s, call, rpcretry.Unavailable,
		func(args scheduleCreateArgs) (*orreryv1.SchedulesCreateRequest, error) {
			id, err := mintID()
			return &orreryv1.SchedulesCreateRequest{
				Id:      id,
				Project: projectAt(args.ProjectHost, args.Project),
				Title:   args.Title,
				Prompt:  args.Prompt,
				Timing: &orreryv1.ScheduleTiming{
					At:       args.At,
					After:    args.After,
					Cron:     args.Cron,
					TimeZone: args.TimeZone,
				},
				Overrides: &orreryv1.ScheduleOverrides{
					Host: given(
						args.Host,
					),
					Dir:     given(args.Dir),
					Harness: given(args.Harness),
					Model:   given(args.Model),
				},
			}, err
		},
		orreryv1connect.SchedulesClient.Create,
		func(resp *orreryv1.SchedulesCreateResponse) any { return viewSchedule(resp.GetSchedule()) })
}

func (s scheduleCaller) list(ctx context.Context, call Call) (ToolResult, error) {
	var args scheduleListArgs
	if err := decodeArguments(call.Arguments, &args); err != nil {
		return ToolResult{}, err
	}
	if args.Skip < 0 {
		return ToolResult{}, errors.New("skip must not be negative")
	}
	return callSchedules(ctx, s, call, rpcretry.Unavailable,
		func(args scheduleListArgs) (*orreryv1.SchedulesListRequest, error) {
			return &orreryv1.SchedulesListRequest{
				IndexOffset: new(int64(args.Skip)),
				Project:     projectAt(args.ProjectHost, args.Project),
			}, nil
		},
		orreryv1connect.SchedulesClient.List,
		func(resp *orreryv1.SchedulesListResponse) any { return viewList(resp, args.Skip) })
}

// scheduleListBytes is the most text a schedule_list answers with, unless its first schedule alone is longer.
const scheduleListBytes = 4000

// scheduleList is what schedule_list shows. NotShown counts the schedules after the last one here.
type scheduleList struct {
	Schedules []scheduleEntry `json:"schedules"`
	NotShown  int             `json:"notShown,omitempty"`
	Next      string          `json:"next,omitempty"`
}

// scheduleEntry is a schedule in a list: enough to pick one for schedule_get.
type scheduleEntry struct {
	ID       string    `json:"id"`
	Title    string    `json:"title"`
	Project  placeView `json:"project"`
	Status   string    `json:"status"`
	NextRun  string    `json:"nextRun,omitempty"`
	Cron     string    `json:"cron,omitempty"`
	RunsWith placeView `json:"runsWith"`
	Prompt   string    `json:"prompt"`
	Problem  string    `json:"problem,omitempty"`
	Runs     int64     `json:"runCount"`
	Latest   *entryRun `json:"latestRun,omitempty"`
}

// entryRun is the newest run of a scheduleEntry.
type entryRun struct {
	Session string `json:"session"`
	Started string `json:"started"`
	State   string `json:"state,omitempty"`
}

// viewList shows the schedules of resp after the first skip, those still to run before those that have ended and otherwise
// in resp's order. It leaves out what does not fit in scheduleListBytes and says so.
func viewList(resp *orreryv1.SchedulesListResponse, skip int) scheduleList {
	wires := slices.Clone(resp.GetSchedules())
	ended := func(wire *orreryv1.Schedule) int {
		if status := wire.GetStatus(); status == schedule.Completed || status == schedule.Cancelled {
			return 1
		}
		return 0
	}
	slices.SortStableFunc(wires, func(a, b *orreryv1.Schedule) int { return cmp.Compare(ended(a), ended(b)) })
	total := len(wires)
	if resp.IndexTotal != nil {
		total = int(resp.GetIndexTotal())
	} else {
		// An older controller returns the whole project in one answer.
		wires = wires[min(skip, len(wires)):]
	}
	list := scheduleList{Schedules: []scheduleEntry{}}
	fits := func(list scheduleList) bool {
		text, err := json.Marshal(list)
		return err == nil && len(text) <= scheduleListBytes
	}
	for i, wire := range wires {
		longer := scheduleList{Schedules: append(slices.Clip(list.Schedules), viewEntry(wire))}
		if left := total - skip - i - 1; left > 0 {
			longer.NotShown, longer.Next = left, fmt.Sprintf("call again with skip %d", skip+i+1)
		}
		if i > 0 && !fits(longer) {
			break
		}
		list = longer
	}
	return list
}

func viewEntry(wire *orreryv1.Schedule) scheduleEntry {
	const promptShown, problemShown = 80, 200
	entry := scheduleEntry{
		ID: wire.GetId(), Title: wire.GetTitle(), Status: wire.GetStatus(), NextRun: wire.GetNextRunText(),
		Project: placeView{Host: wire.GetProject().GetHost(), Dir: wire.GetProject().GetDir()},
		Cron:    wire.GetTiming().GetCron(), RunsWith: viewSelection(wire.GetEffective()),
		Prompt: cutShort(wire.GetPrompt(), promptShown), Problem: cutShort(wire.GetProblem(), problemShown),
		Runs: wire.GetRunCount(),
	}
	if run := wire.GetLatestRun(); run != nil {
		shown := viewRun(run, wire.GetTiming().GetTimeZone())
		entry.Latest = &entryRun{Session: shown.Session, Started: shown.Started, State: shown.State}
	}
	return entry
}

// cutShort returns at most the first shown runes of text, marked when it is cut.
func cutShort(text string, shown int) string {
	if runes := []rune(text); len(runes) > shown {
		return string(runes[:shown]) + "…"
	}
	return text
}

func (s scheduleCaller) get(ctx context.Context, call Call) (ToolResult, error) {
	return callSchedules(ctx, s, call, rpcretry.Unavailable,
		func(args scheduleGetArgs) (*orreryv1.SchedulesGetRequest, error) {
			return &orreryv1.SchedulesGetRequest{Id: args.ID, RunsBefore: args.RunsBefore}, requireString("id", args.ID)
		},
		orreryv1connect.SchedulesClient.Get,
		func(resp *orreryv1.SchedulesGetResponse) any {
			view := viewSchedule(resp.GetSchedule())
			view.LatestRun = nil
			for _, run := range resp.GetRuns() {
				view.Runs = append(view.Runs, *viewRun(run, view.TimeZone))
			}
			return view
		})
}

func (s scheduleCaller) update(ctx context.Context, call Call) (ToolResult, error) {
	return callSchedules(ctx, s, call, rpcretry.NeverConnected,
		func(args scheduleUpdateArgs) (*orreryv1.SchedulesUpdateRequest, error) {
			req := &orreryv1.SchedulesUpdateRequest{
				Id: args.ID, Version: args.Version, Title: args.Title, Prompt: args.Prompt,
				Overrides: &orreryv1.ScheduleOverrides{
					Host: args.Host, Dir: args.Dir, Harness: args.Harness, Model: args.Model,
				},
			}
			if cmp.Or(args.At, args.After, args.Cron, args.TimeZone) != "" {
				req.Timing = &orreryv1.ScheduleTiming{
					At: args.At, After: args.After, Cron: args.Cron, TimeZone: args.TimeZone,
				}
			}
			return req, requireString("id", args.ID)
		},
		orreryv1connect.SchedulesClient.Update,
		func(resp *orreryv1.SchedulesUpdateResponse) any { return viewSchedule(resp.GetSchedule()) })
}

func (s scheduleCaller) control(ctx context.Context, call Call) (ToolResult, error) {
	var args scheduleControlArgs
	if err := decodeArguments(call.Arguments, &args); err != nil {
		return ToolResult{}, err
	}
	if err := requireString("id", args.ID); err != nil {
		return ToolResult{}, err
	}
	switch args.Action {
	case schedulePause:
		return callSchedules(ctx, s, call, rpcretry.Unavailable,
			func(scheduleControlArgs) (*orreryv1.SchedulesPauseRequest, error) {
				return &orreryv1.SchedulesPauseRequest{Id: args.ID}, nil
			},
			orreryv1connect.SchedulesClient.Pause,
			func(resp *orreryv1.SchedulesPauseResponse) any { return viewSchedule(resp.GetSchedule()) })
	case scheduleResume:
		return callSchedules(ctx, s, call, rpcretry.Unavailable,
			func(scheduleControlArgs) (*orreryv1.SchedulesResumeRequest, error) {
				return &orreryv1.SchedulesResumeRequest{Id: args.ID}, nil
			},
			orreryv1connect.SchedulesClient.Resume,
			func(resp *orreryv1.SchedulesResumeResponse) any { return viewSchedule(resp.GetSchedule()) })
	case scheduleCancel:
		return callSchedules(ctx, s, call, rpcretry.Unavailable,
			func(scheduleControlArgs) (*orreryv1.SchedulesCancelRequest, error) {
				return &orreryv1.SchedulesCancelRequest{Id: args.ID}, nil
			},
			orreryv1connect.SchedulesClient.Cancel,
			func(resp *orreryv1.SchedulesCancelResponse) any { return viewSchedule(resp.GetSchedule()) })
	case scheduleRunNow:
		return callSchedules(ctx, s, call, rpcretry.Unavailable,
			func(scheduleControlArgs) (*orreryv1.SchedulesRunNowRequest, error) {
				id, err := mintID()
				return &orreryv1.SchedulesRunNowRequest{Id: args.ID, Session: id}, err
			},
			orreryv1connect.SchedulesClient.RunNow,
			func(resp *orreryv1.SchedulesRunNowResponse) any {
				view := viewSchedule(resp.GetSchedule())
				view.LatestRun = viewRun(resp.GetRun(), view.TimeZone)
				return view
			})
	}
	return ToolResult{}, errors.New("action must be pause, resume, cancel or run_now")
}

// mintID returns the id that lets a create or a run be sent again without doing it twice.
func mintID() (string, error) {
	const size = 16
	id := make([]byte, size)
	if _, err := rand.Read(id); err != nil {
		return "", fmt.Errorf("mint id: %w", err)
	}
	return hex.EncodeToString(id), nil
}

func projectAt(host, dir string) *orreryv1.ScheduleProject {
	if host == "" && dir == "" {
		return nil
	}
	return &orreryv1.ScheduleProject{Host: host, Dir: dir}
}

// given returns nil for an argument that was left out.
func given(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func viewSchedule(wire *orreryv1.Schedule) scheduleView {
	timing := wire.GetTiming()
	view := scheduleView{
		ID:        wire.GetId(),
		Title:     wire.GetTitle(),
		Status:    wire.GetStatus(),
		Prompt:    wire.GetPrompt(),
		Project:   placeView{Host: wire.GetProject().GetHost(), Dir: wire.GetProject().GetDir()},
		At:        timing.GetAt(),
		Cron:      timing.GetCron(),
		TimeZone:  timing.GetTimeZone(),
		NextRun:   wire.GetNextRunText(),
		RunsWith:  viewSelection(wire.GetEffective()),
		Inherited: viewSelection(wire.GetInherited()),
		Creator:   wire.GetCreator(),
		Problem:   wire.GetProblem(),
		RunCount:  wire.GetRunCount(),
		Version:   wire.GetVersion(),
	}
	overrides := placeView{
		Host: wire.GetOverrides().GetHost(), Dir: wire.GetOverrides().GetDir(),
		Harness: wire.GetOverrides().GetHarness(), Model: wire.GetOverrides().GetModel(),
	}
	if overrides != (placeView{}) {
		view.Overrides = &overrides
	}
	if run := wire.GetLatestRun(); run != nil {
		view.LatestRun = viewRun(run, view.TimeZone)
	}
	return view
}

func viewSelection(wire *orreryv1.ScheduleSelection) placeView {
	return placeView{Host: wire.GetHost(), Dir: wire.GetDir(), Harness: wire.GetHarness(), Model: wire.GetModel()}
}

func viewRun(wire *orreryv1.ScheduleRun, zone string) *scheduleRunView {
	timing := schedule.Timing{Zone: zone}
	view := scheduleRunView{
		Number: wire.GetNumber(), Session: wire.GetSession(), Trigger: wire.GetTrigger(),
		Started: timing.Stamp(time.Unix(wire.GetStarted(), 0)), Missed: wire.GetMissed(),
		RanWith: viewSelection(wire.GetSelection()), State: wire.GetState(), Failure: wire.GetFailure(),
		RunTitle: wire.GetTitle(),
	}
	if wire.GetDue() != 0 {
		view.Due = timing.Stamp(time.Unix(wire.GetDue(), 0))
	}
	return &view
}
