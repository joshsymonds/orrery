package server

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

type scriptedProjection struct {
	wantID   string
	response *enginev1.ProjectResponse
}

func (p *scriptedProjection) Project(
	_ context.Context, req *connect.Request[enginev1.ProjectRequest],
) (*connect.Response[enginev1.ProjectResponse], error) {
	if req.Msg.Id != p.wantID {
		return nil, errors.New("unexpected projection target")
	}
	if p.response == nil {
		return nil, errors.New("controller unavailable")
	}
	return connect.NewResponse(p.response), nil
}

func TestSessionWatchRepository(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openHeadlessStore(t, path)
	applyHeadless(t, s, time.Now(), store.EngineAdd{ID: headlessAlphaID, Dir: "/work", State: "idle"})
	closeStore(t, s)

	p := &scriptedProjection{wantID: headlessAlphaID}
	w := sessionWatch{id: headlessAlphaID, reader: store.NewReader(path), threads: p, now: time.Now, limit: 10}
	for _, tc := range []struct {
		name        string
		unavailable bool
		want        string
		changed     bool
	}{
		{"offline", true, "", true},
		{"recover", false, "one", true},
		{"remap", false, "two", true},
		{"offline again", true, "two", false},
		{"removed", false, "", true},
	} {
		p.response = nil
		if !tc.unavailable {
			p.response = &enginev1.ProjectResponse{}
			if tc.want != "" {
				p.response.Repositories = map[string]string{w.id: tc.want}
			}
		}
		msg, changed, err := w.step(t.Context())
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if changed && msg.GetState().GetSession().GetId() != w.id {
			t.Errorf("%s: missing ordinary session in delta", tc.name)
		}
		if got := w.sent.Session.RepositoryId; changed != tc.changed || got != tc.want {
			t.Errorf("%s: changed=%t repository=%q, want %t %q", tc.name, changed, got, tc.changed, tc.want)
		}
	}
}

func TestServiceThreadReply(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
	closeStore(t, openHeadlessStore(t, path))
	id := protocol.ServiceID("scheduler")
	want := strings.Repeat("界", 300)
	row := &orreryv1.HeadlessSession{Id: id, Summary: want + "extra", NewestReply: 123, RoleStatus: "ready"}
	p := &scriptedProjection{response: &enginev1.ProjectResponse{Threads: []*orreryv1.HeadlessSession{row}}}
	s := sessionsServer{reader: store.NewReader(path), threads: p, now: time.Now}
	list, err := s.ListHeadless(t.Context(), connect.NewRequest(&orreryv1.ListHeadlessRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	rows := list.Msg.Sessions
	if len(rows) != 1 || rows[0].Summary != want || rows[0].NewestReply != 123 {
		t.Errorf("want one service row with 300-rune summary and newest reply, got %v", rows)
	}

	p.wantID = id
	w := sessionWatch{id: id, reader: s.reader, threads: p, now: time.Now, limit: 10}
	msg, _, err := w.step(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	got := msg.GetState().GetSession()
	if got.GetRoleStatus() != "ready" || got.GetSummary() != "" || got.GetNewestReply() != 0 {
		t.Errorf("watch should retain status and omit list reply fields, got %v", got)
	}
}

type countedProject struct{ calls atomic.Int64 }

func (p *countedProject) Project(
	_ context.Context,
	_ *connect.Request[enginev1.ProjectRequest],
) (*connect.Response[enginev1.ProjectResponse], error) {
	key := "first"
	if p.calls.Add(1) > 1 {
		key = "second"
	}
	return connect.NewResponse(&enginev1.ProjectResponse{Repositories: map[string]string{sessionFeedS: key}}), nil
}

func TestOrdinaryWatchProjection(t *testing.T) {
	t.Parallel()
	p := new(countedProject)
	rig := sessionFeedWithThreads(t, p)
	sessionFeedAddSession(t, rig.store, sessionFeedS, "/work")
	st := sessionFeedOpen(t, rig, sessionFeedS)
	if got := sessionFeedNext(t, st).GetState().GetSession().GetRepositoryId(); got != "first" {
		t.Fatal(got)
	}
	call := <-rig.changes.calls
	sessionFeedReply(t, rig.store, 1)
	call.msgs <- sessionFeedChange(2, sessionFeedS)
	if msg := sessionFeedNext(t, st); len(msg.Items) != 1 || p.calls.Load() != 1 {
		t.Fatalf("ordinary reply reread directory %d times: %v", p.calls.Load(), msg)
	}
	call.msgs <- sessionFeedChange(3, sessionFeedS, protocol.ServiceID("mapped"))
	if got := sessionFeedNext(t, st).GetState().GetSession().GetRepositoryId(); got != "second" {
		t.Fatal(got)
	}
}
