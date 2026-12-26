package server_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/server"
)

// fakeSchedules stands in for orreryd's Schedules. It records each write it is sent and answers Get with kept.
type fakeSchedules struct {
	orreryv1connect.SchedulesClient
	kept *orreryv1.Schedule
	sent []proto.Message
	err  error
}

func (f *fakeSchedules) Create(
	_ context.Context, req *connect.Request[orreryv1.SchedulesCreateRequest],
) (*connect.Response[orreryv1.SchedulesCreateResponse], error) {
	f.sent = append(f.sent, req.Msg)
	return connect.NewResponse(&orreryv1.SchedulesCreateResponse{Schedule: f.kept}), f.err
}

func (f *fakeSchedules) Update(
	_ context.Context, req *connect.Request[orreryv1.SchedulesUpdateRequest],
) (*connect.Response[orreryv1.SchedulesUpdateResponse], error) {
	f.sent = append(f.sent, req.Msg)
	return connect.NewResponse(&orreryv1.SchedulesUpdateResponse{Schedule: f.kept}), f.err
}

func (f *fakeSchedules) Get(
	context.Context, *connect.Request[orreryv1.SchedulesGetRequest],
) (*connect.Response[orreryv1.SchedulesGetResponse], error) {
	return connect.NewResponse(&orreryv1.SchedulesGetResponse{Schedule: f.kept}), f.err
}

// schedulesPage returns the page's Schedules client over a serve whose home is home and whose orreryd is fake. Host b
// admits the folders under root.
func schedulesPage(t *testing.T, fake *fakeSchedules, home, root string) orreryv1connect.SchedulesClient {
	t.Helper()
	rig := newPaneWorkRig(t)
	startRootedHost(t, rig, root)
	rig.awaitHost(t)
	handler, err := server.New(server.Config{
		Logins: []string{allowedLogin}, Tmux: newTmuxClient(t), Push: newPushStore(t), Schedules: fake,
		Home: home, HostName: routingController, Hosts: []string{routingHost}, Fleet: rig.fleet,
	})
	if err != nil {
		t.Fatal(err)
	}
	client, base := guardedClient(t, handler)
	return orreryv1connect.NewSchedulesClient(client, base)
}

// The page schedules runs only in directories it could start a conversation in, on the host they would run on.
func TestSchedulesChecksTheDirectoriesThePageNames(t *testing.T) {
	t.Parallel()
	home, root := t.TempDir(), t.TempDir()
	here, there := filepath.Join(home, "alpha"), filepath.Join(root, "alpha")
	makeHostFolder(t, here)
	makeHostFolder(t, there)
	other, none := routingHost, ""
	project := func(host, dir string) *orreryv1.SchedulesCreateRequest {
		return &orreryv1.SchedulesCreateRequest{Project: &orreryv1.ScheduleProject{Host: host, Dir: dir}}
	}
	moved := project("", here)
	moved.Overrides = &orreryv1.ScheduleOverrides{Host: &other, Dir: &there}
	misplaced := project("", here)
	misplaced.Overrides = &orreryv1.ScheduleOverrides{Dir: &there}
	update := func(overrides *orreryv1.ScheduleOverrides) *orreryv1.SchedulesUpdateRequest {
		return &orreryv1.SchedulesUpdateRequest{Id: "s1", Overrides: overrides}
	}
	for name, tc := range map[string]struct {
		msg  proto.Message
		pass bool
	}{
		"project under home":             {project("", here), true},
		"project outside home":           {project("", there), false},
		"project under a host's root":    {project(routingHost, there), true},
		"project outside a host's root":  {project(routingHost, here), false},
		"override on its host":           {moved, true},
		"override on the wrong host":     {misplaced, false},
		"known creator, no directory":    {&orreryv1.SchedulesCreateRequest{Creator: synthSessionID}, true},
		"update of the title":            {&orreryv1.SchedulesUpdateRequest{Id: "s1", Title: &other}, true},
		"update to the kept host's path": {update(&orreryv1.ScheduleOverrides{Dir: &there}), true},
		"update to another path":         {update(&orreryv1.ScheduleOverrides{Dir: &here}), false},
		"update dropping the host":       {update(&orreryv1.ScheduleOverrides{Host: &none, Dir: &there}), false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake := &fakeSchedules{kept: &orreryv1.Schedule{
				Id: "s1", Inherited: &orreryv1.ScheduleSelection{Host: routingController},
				Overrides: &orreryv1.ScheduleOverrides{Host: &other},
			}}
			page := schedulesPage(t, fake, home, root)
			var err error
			switch msg := tc.msg.(type) {
			case *orreryv1.SchedulesCreateRequest:
				_, err = page.Create(t.Context(), connect.NewRequest(msg))
			case *orreryv1.SchedulesUpdateRequest:
				_, err = page.Update(t.Context(), connect.NewRequest(msg))
			}
			if !tc.pass {
				if connect.CodeOf(err) != connect.CodeInvalidArgument || len(fake.sent) != 0 {
					t.Fatalf("error = %v, sent %v, want a refusal", err, fake.sent)
				}
				return
			}
			if err != nil || len(fake.sent) != 1 || !proto.Equal(fake.sent[0], tc.msg) {
				t.Fatalf("error = %v, sent %v, want %v", err, fake.sent, tc.msg)
			}
		})
	}
}

// A refusal of orreryd's reaches the page with its reason, and a serve with no orreryd says so.
func TestSchedulesAnswersWithTheReason(t *testing.T) {
	t.Parallel()
	const reason = "the schedule changed since it was read"
	fake := &fakeSchedules{err: connect.NewError(connect.CodeFailedPrecondition, errors.New(reason))}
	page := schedulesPage(t, fake, t.TempDir(), t.TempDir())
	_, err := page.Update(t.Context(), connect.NewRequest(&orreryv1.SchedulesUpdateRequest{Id: "s1", Version: 1}))
	assertConnectError(t, err, connect.CodeFailedPrecondition, reason)

	handler := newHandler(t, newTmuxClient(t))
	client, base := guardedClient(t, handler)
	_, err = orreryv1connect.NewSchedulesClient(client, base).List(
		t.Context(), connect.NewRequest(&orreryv1.SchedulesListRequest{}),
	)
	assertConnectError(t, err, connect.CodeUnavailable, "schedule service unavailable")
}

// guardedClient serves handler and returns an HTTP client that passes its guard, with the address.
func guardedClient(t *testing.T, handler http.Handler) (*http.Client, string) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return &http.Client{Transport: headerTransport{base: http.DefaultTransport, login: allowedLogin}}, srv.URL
}
