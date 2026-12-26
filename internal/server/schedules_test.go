package server_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/server"
)

// fakeSchedules stands in for orreryd's Schedules. It records each write it is sent and whether it came as the page's.
type fakeSchedules struct {
	orreryv1connect.SchedulesClient
	sent []proto.Message
	page []string
	err  error
}

func (f *fakeSchedules) take(msg proto.Message, header http.Header) error {
	f.sent, f.page = append(f.sent, msg), append(f.page, header.Get(protocol.HeaderPage))
	return f.err
}

func (f *fakeSchedules) Create(
	_ context.Context, req *connect.Request[orreryv1.SchedulesCreateRequest],
) (*connect.Response[orreryv1.SchedulesCreateResponse], error) {
	return connect.NewResponse(&orreryv1.SchedulesCreateResponse{}), f.take(req.Msg, req.Header())
}

func (f *fakeSchedules) Update(
	_ context.Context, req *connect.Request[orreryv1.SchedulesUpdateRequest],
) (*connect.Response[orreryv1.SchedulesUpdateResponse], error) {
	return connect.NewResponse(&orreryv1.SchedulesUpdateResponse{}), f.take(req.Msg, req.Header())
}

// schedulesPage returns the page's Schedules client over a serve that forwards to schedules. It has no fleet, since
// orreryd does the asking.
func schedulesPage(t *testing.T, schedules orreryv1connect.SchedulesClient) orreryv1connect.SchedulesClient {
	t.Helper()
	handler, err := server.New(server.Config{
		Logins: []string{allowedLogin}, Tmux: newTmuxClient(t), Push: newPushStore(t), Schedules: schedules,
	})
	if err != nil {
		t.Fatal(err)
	}
	client, base := guardedClient(t, handler)
	return orreryv1connect.NewSchedulesClient(client, base)
}

// The page's writes reach orreryd whole and marked as the page's, which is what holds them to the page's folders.
func TestSchedulesForwardsWritesAsThePages(t *testing.T) {
	t.Parallel()
	fake := &fakeSchedules{}
	page := schedulesPage(t, fake)
	host, title := "b", "New title"
	create := &orreryv1.SchedulesCreateRequest{
		Project: &orreryv1.ScheduleProject{Host: host, Dir: "/srv/alpha"}, Title: "Look", Prompt: "Look.",
		Overrides: &orreryv1.ScheduleOverrides{Host: &host},
	}
	update := &orreryv1.SchedulesUpdateRequest{Id: "s1", Version: 3, Title: &title}
	if _, err := page.Create(t.Context(), connect.NewRequest(create)); err != nil {
		t.Fatal(err)
	}
	if _, err := page.Update(t.Context(), connect.NewRequest(update)); err != nil {
		t.Fatal(err)
	}
	if len(fake.sent) != 2 || !proto.Equal(fake.sent[0], create) || !proto.Equal(fake.sent[1], update) {
		t.Fatalf("sent %v", fake.sent)
	}
	if fake.page[0] == "" || fake.page[1] == "" {
		t.Fatalf("marked as the page's: %q", fake.page)
	}
}

// A refusal of orreryd's reaches the page with its reason, and a serve with no orreryd says so.
func TestSchedulesAnswersWithTheReason(t *testing.T) {
	t.Parallel()
	const reason = "the schedule changed since it was read"
	page := schedulesPage(t, &fakeSchedules{err: connect.NewError(connect.CodeFailedPrecondition, errors.New(reason))})
	_, err := page.Update(t.Context(), connect.NewRequest(&orreryv1.SchedulesUpdateRequest{Id: "s1", Version: 1}))
	assertConnectError(t, err, connect.CodeFailedPrecondition, reason)

	_, err = schedulesPage(t, nil).List(t.Context(), connect.NewRequest(&orreryv1.SchedulesListRequest{}))
	assertConnectError(t, err, connect.CodeUnavailable, "schedule service unavailable")
}

// guardedClient serves handler and returns an HTTP client that passes its guard, with the address.
func guardedClient(t *testing.T, handler http.Handler) (*http.Client, string) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return &http.Client{Transport: headerTransport{base: http.DefaultTransport, login: allowedLogin}}, srv.URL
}
