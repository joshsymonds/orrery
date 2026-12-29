package stepmcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	vadav1 "github.com/joshsymonds/vada/internal/gen/vada/v1"
	"github.com/joshsymonds/vada/internal/gen/vada/v1/vadav1connect"
	"github.com/joshsymonds/vada/internal/schedule"
)

// scheduleService records the requests of the schedule tools and answers each with one schedule. Its first cut calls
// answer unavailable, as vadad does during a restart.
type scheduleService struct {
	vadav1connect.SchedulesClient
	cut  int
	sent []proto.Message
	// listed is what List answers, one weekly schedule when nil.
	listed []*vadav1.Schedule
}

func (s *scheduleService) take(msg proto.Message) error {
	s.sent = append(s.sent, msg)
	if s.cut > 0 {
		s.cut--
		return connect.NewError(connect.CodeUnavailable, errors.New("vadad restarts"))
	}
	return nil
}

func weeklySchedule() *vadav1.Schedule {
	model := "opus"
	return &vadav1.Schedule{
		Id: "s1", Title: "Weekly look", Prompt: strings.Repeat("look ", 100), Status: "scheduled",
		Project:     &vadav1.ScheduleProject{Host: "a", Dir: "/src/alpha"},
		Timing:      &vadav1.ScheduleTiming{Cron: "0 9 * * 1", TimeZone: "Asia/Tokyo"},
		NextRunText: "Mon 2027-01-04 09:00 JST", Problem: "host b is not answering",
		Overrides: &vadav1.ScheduleOverrides{Model: &model},
		Effective: &vadav1.ScheduleSelection{Host: "b", Dir: "/src/alpha", Harness: "claude", Model: "opus"},
		LatestRun: &vadav1.ScheduleRun{Number: 2, Session: "run2", Trigger: "manual", Started: 1_798_848_000},
	}
}

func (s *scheduleService) Create(
	_ context.Context, req *connect.Request[vadav1.SchedulesCreateRequest],
) (*connect.Response[vadav1.SchedulesCreateResponse], error) {
	return connect.NewResponse(&vadav1.SchedulesCreateResponse{Schedule: weeklySchedule()}), s.take(req.Msg)
}

func (s *scheduleService) List(
	_ context.Context, req *connect.Request[vadav1.SchedulesListRequest],
) (*connect.Response[vadav1.SchedulesListResponse], error) {
	listed := s.listed
	if listed == nil {
		listed = []*vadav1.Schedule{weeklySchedule()}
		return connect.NewResponse(
				&vadav1.SchedulesListResponse{
					Schedules:  listed,
					IndexTotal: proto.Int64(req.Msg.GetIndexOffset() + 1),
				},
			), s.take(
				req.Msg,
			)
	}
	return connect.NewResponse(&vadav1.SchedulesListResponse{Schedules: listed}), s.take(req.Msg)
}

func (s *scheduleService) Get(
	_ context.Context, req *connect.Request[vadav1.SchedulesGetRequest],
) (*connect.Response[vadav1.SchedulesGetResponse], error) {
	return connect.NewResponse(&vadav1.SchedulesGetResponse{
		Schedule: weeklySchedule(), Runs: []*vadav1.ScheduleRun{weeklySchedule().GetLatestRun()},
	}), s.take(req.Msg)
}

func (s *scheduleService) Update(
	_ context.Context, req *connect.Request[vadav1.SchedulesUpdateRequest],
) (*connect.Response[vadav1.SchedulesUpdateResponse], error) {
	return connect.NewResponse(&vadav1.SchedulesUpdateResponse{Schedule: weeklySchedule()}), s.take(req.Msg)
}

func (s *scheduleService) RunNow(
	_ context.Context, req *connect.Request[vadav1.SchedulesRunNowRequest],
) (*connect.Response[vadav1.SchedulesRunNowResponse], error) {
	return connect.NewResponse(&vadav1.SchedulesRunNowResponse{
		Schedule: weeklySchedule(), Run: weeklySchedule().GetLatestRun(),
	}), s.take(req.Msg)
}

func (s *scheduleService) Pause(
	_ context.Context, req *connect.Request[vadav1.SchedulesPauseRequest],
) (*connect.Response[vadav1.SchedulesPauseResponse], error) {
	return connect.NewResponse(&vadav1.SchedulesPauseResponse{Schedule: weeklySchedule()}), s.take(req.Msg)
}

func (s *scheduleService) Resume(
	_ context.Context, req *connect.Request[vadav1.SchedulesResumeRequest],
) (*connect.Response[vadav1.SchedulesResumeResponse], error) {
	return connect.NewResponse(&vadav1.SchedulesResumeResponse{Schedule: weeklySchedule()}), s.take(req.Msg)
}

func (s *scheduleService) Cancel(
	_ context.Context, req *connect.Request[vadav1.SchedulesCancelRequest],
) (*connect.Response[vadav1.SchedulesCancelResponse], error) {
	return connect.NewResponse(&vadav1.SchedulesCancelResponse{Schedule: weeklySchedule()}), s.take(req.Msg)
}

// callSchedule calls the tool name and returns what it shows.
func callSchedule(t *testing.T, service *scheduleService, name, args string) scheduleView {
	t.Helper()
	clock := newTestClock()
	table, err := NewTable(nil, WithSchedules(service), WithClock(clock))
	if err != nil {
		t.Fatal(err)
	}
	result, err := table.Call(t.Context(), name, json.RawMessage(args))
	if err != nil || result.IsError {
		t.Fatalf("%s: %v, %+v", name, err, result)
	}
	var view struct {
		scheduleView
		Schedules []scheduleView `json:"schedules"`
	}
	if err = json.Unmarshal([]byte(result.Content[0].Text), &view); err != nil {
		t.Fatal(err)
	}
	if len(view.Schedules) == 1 {
		return view.Schedules[0]
	}
	return view.scheduleView
}

func TestScheduleToolsSendWhatTheyAreGiven(t *testing.T) {
	t.Parallel()
	title, none, host := "New title", "", "b"
	for _, tc := range []struct {
		tool, args string
		want       proto.Message
	}{
		{
			"schedule_create", `{"title":"Weekly look","prompt":"Look.","cron":"0 9 * * 1","timeZone":"Asia/Tokyo","host":"b"}`,
			&vadav1.SchedulesCreateRequest{
				Title: "Weekly look", Prompt: "Look.",
				Timing:    &vadav1.ScheduleTiming{Cron: "0 9 * * 1", TimeZone: "Asia/Tokyo"},
				Overrides: &vadav1.ScheduleOverrides{Host: &host},
			},
		},
		{
			"schedule_create", `{"title":"Look","prompt":"Look.","after":"1d","project":"/src/alpha","projectHost":"h2"}`,
			&vadav1.SchedulesCreateRequest{
				Title: "Look", Prompt: "Look.", Timing: &vadav1.ScheduleTiming{After: "1d"},
				Project: &vadav1.ScheduleProject{Host: "h2", Dir: "/src/alpha"}, Overrides: &vadav1.ScheduleOverrides{},
			},
		},
		{"schedule_list", `{}`, &vadav1.SchedulesListRequest{IndexOffset: proto.Int64(0)}},
		{
			"schedule_list", `{"project":"/src/alpha","projectHost":"h2","skip":42}`,
			&vadav1.SchedulesListRequest{IndexOffset: proto.Int64(42), Project: &vadav1.ScheduleProject{Host: "h2", Dir: "/src/alpha"}},
		},
		{"schedule_get", `{"id":"s1","runsBefore":7}`, &vadav1.SchedulesGetRequest{Id: "s1", RunsBefore: 7}},
		{
			"schedule_update", `{"id":"s1","version":3,"title":"New title","model":""}`,
			&vadav1.SchedulesUpdateRequest{
				Id: "s1", Version: 3, Title: &title, Overrides: &vadav1.ScheduleOverrides{Model: &none},
			},
		},
		{"schedule_control", `{"id":"s1","action":"pause"}`, &vadav1.SchedulesPauseRequest{Id: "s1"}},
		{"schedule_control", `{"id":"s1","action":"resume"}`, &vadav1.SchedulesResumeRequest{Id: "s1"}},
		{"schedule_control", `{"id":"s1","action":"cancel"}`, &vadav1.SchedulesCancelRequest{Id: "s1"}},
	} {
		service := &scheduleService{}
		view := callSchedule(t, service, tc.tool, tc.args)
		sent := service.sent[0]
		if create, ok := sent.(*vadav1.SchedulesCreateRequest); ok {
			create.Id = ""
		}
		if !proto.Equal(sent, tc.want) {
			t.Errorf("%s sent %v, want %v", tc.tool, sent, tc.want)
		}
		if view.NextRun != "Mon 2027-01-04 09:00 JST" || view.Problem == "" ||
			!reflect.DeepEqual(
				view.RunsWith,
				placeView{Host: "b", Dir: "/src/alpha", Harness: "claude", Model: "opus"},
			) {
			t.Errorf("%s shows %+v", tc.tool, view)
		}
		run := view.LatestRun
		if tc.tool == "schedule_get" {
			run = &view.Runs[0]
		}
		if run.Session != "run2" || run.Started != "2027-01-02T09:00:00+09:00" {
			t.Errorf("%s shows the run %+v", tc.tool, run)
		}
		if cut := len(view.Prompt) < 200; cut != (tc.tool == "schedule_list") {
			t.Errorf("%s shows a prompt of %d bytes", tc.tool, len(view.Prompt))
		}
	}
}

// A create and a run by hand that are cut off are sent again with the id of the first try, so vadad does each once.
func TestScheduleToolsRepeatWithTheSameID(t *testing.T) {
	t.Parallel()
	service := &scheduleService{cut: 1}
	callSchedule(t, service, "schedule_create", `{"title":"Weekly look","prompt":"Look.","after":"10d"}`)
	service.cut = 1
	callSchedule(t, service, "schedule_control", `{"id":"s1","action":"run_now"}`)
	if len(service.sent) != 4 || !proto.Equal(service.sent[0], service.sent[1]) ||
		!proto.Equal(service.sent[2], service.sent[3]) {
		t.Fatalf("sent %v", service.sent)
	}
	run, ok := service.sent[2].(*vadav1.SchedulesRunNowRequest)
	if !ok || len(run.GetSession()) != 32 || run.GetId() != "s1" {
		t.Fatalf("run by hand = %v", service.sent[2])
	}
}

// A project's ended schedules do not bury the ones still to run, and a list stays short however many there are. Each is
// reachable with skip.
func TestScheduleListIsACompactIndex(t *testing.T) {
	t.Parallel()
	const total = 200
	service := &scheduleService{}
	for i := range total {
		wire := weeklySchedule()
		wire.Id, wire.Status = fmt.Sprintf("s%03d", i), schedule.Completed
		service.listed = append(service.listed, wire)
	}
	service.listed[total-1].Status = schedule.Paused
	table, err := NewTable(nil, WithSchedules(service), WithClock(newTestClock()))
	if err != nil {
		t.Fatal(err)
	}
	read := func(skip int) scheduleList {
		t.Helper()
		result, callErr := table.Call(t.Context(), "schedule_list", fmt.Appendf(nil, `{"skip":%d}`, skip))
		if callErr != nil || result.IsError {
			t.Fatalf("schedule_list: %v, %+v", callErr, result)
		}
		if text := result.Content[0].Text; len(text) > scheduleListBytes {
			t.Fatalf("schedule_list text is %d bytes, want at most %d", len(text), scheduleListBytes)
		}
		var list scheduleList
		if err = json.Unmarshal([]byte(result.Content[0].Text), &list); err != nil {
			t.Fatal(err)
		}
		return list
	}
	first := read(0)
	if first.Schedules[0].ID != "s199" || first.NotShown != total-len(first.Schedules) {
		t.Fatalf("first = %+v", first)
	}
	seen := map[string]bool{}
	for skip := 0; ; {
		list := read(skip)
		for _, entry := range list.Schedules {
			seen[entry.ID] = true
		}
		skip += len(list.Schedules)
		if list.NotShown == 0 {
			break
		}
		if list.Next != fmt.Sprintf("call again with skip %d", skip) || len(list.Schedules) == 0 {
			t.Fatalf("after %d = %+v", skip, list)
		}
	}
	if len(seen) != total {
		t.Fatalf("the lists showed %d schedules, want %d", len(seen), total)
	}
	if past := read(total + 5); len(past.Schedules) != 0 || past.NotShown != 0 {
		t.Fatalf("past the end = %+v", past)
	}
}
