package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/v1"
	"github.com/joshsymonds/vada/internal/store"
)

const (
	sessionKind  = "session"
	captureHost  = "capture"
	sampleTokens = 42_000
	sampleWindow = 100_000
)

type row struct {
	ServiceRole     string                    `json:"serviceRole"`
	RepositoryID    string                    `json:"repositoryId"`
	RoleStatus      string                    `json:"roleStatus"`
	PlacementReason string                    `json:"placementReason"`
	SchedulerHosts  []*v1.SchedulerHostStatus `json:"schedulerHosts"`
	ID              string                    `json:"id"`
	Kind            string                    `json:"kind"`
	ArchiveID       string                    `json:"archiveId"`
	ArchiveKind     string                    `json:"archiveKind"`
	Host            string                    `json:"host"`
	Project         string                    `json:"project"`
	Label           string                    `json:"label"`
	Summary         string                    `json:"summary"`
	State           string                    `json:"state"`
	Model           string                    `json:"model"`
	Harness         string                    `json:"harness"`
	Started         int64                     `json:"started"`
	Changed         int64                     `json:"changed"`
	Seen            int64                     `json:"seen"`
	Archived        bool                      `json:"archived"`
}
type command struct {
	discovery
	Op      string                 `json:"op"`
	Method  string                 `json:"method"`
	Key     string                 `json:"key"`
	Text    string                 `json:"text"`
	Enabled bool                   `json:"enabled"`
	Rows    []row                  `json:"rows"`
	Items   []*v1.ConversationItem `json:"items"`
}
type snapshot struct {
	discovery
	rows []row
}

type fixture struct {
	discovery
	delivered map[string]bool
	sync.Mutex
	db       *store.Store
	denied   map[string]bool
	offline  bool
	rows     []row
	calls    map[string][]any
	holds    map[string]chan struct{}
	pending  map[string]chan struct{}
	failures map[string]string
	messages map[string][]*v1.ConversationItem
	changed  chan struct{}
}

func newFixture(db *store.Store) *fixture {
	return &fixture{
		discovery: defaultDiscovery(),
		db:        db,
		denied:    map[string]bool{},
		calls:     map[string][]any{},
		holds:     map[string]chan struct{}{},
		pending:   map[string]chan struct{}{},
		failures:  map[string]string{},
		messages:  map[string][]*v1.ConversationItem{},
		changed:   make(chan struct{}),
	}
}
func (f *fixture) Device(ctx context.Context, id string) (store.Device, error) {
	f.Lock()
	defer f.Unlock()
	if f.denied[id] {
		return store.Device{}, store.ErrDeviceNotFound
	}
	device, err := f.db.Device(ctx, id)
	if err != nil {
		return device, fmt.Errorf("device: %w", err)
	}
	return device, nil
}
func (f *fixture) notify() { close(f.changed); f.changed = make(chan struct{}) }

func (f *fixture) control(cmd command) (any, bool) {
	f.Lock()
	defer f.Unlock()
	switch cmd.Op {
	case "discovery":
		f.discovery = cmd.discovery
	case "seed":
		// Bind at seed time. Remapping a checkout must not move an existing session.
		for i, r := range cmd.Rows {
			if r.Host == localHost && r.RepositoryID == "" {
				cmd.Rows[i].RepositoryID = f.repository(r.Project)
			}
		}
		f.rows = cmd.Rows
		f.notify()
	case "authorize":
		f.denied[cmd.Key] = !cmd.Enabled
		if cmd.Enabled {
			_, err := f.db.RegisterDevice(context.Background(), cmd.Key, login, "web", captureHost, epoch())
			return nil, err == nil
		}
	case "online":
		f.offline = !cmd.Enabled
		f.notify()
	case "items":
		f.messages[cmd.Key] = append(f.messages[cmd.Key], cmd.Items...)
		f.notify()
	case "stream":
		f.messages[cmd.Key] = append(f.messages[cmd.Key], &v1.ConversationItem{Kind: "reply", Text: cmd.Text})
		f.notify()
	case "calls":
		return f.calls[cmd.Method], true
	default:
		return f.barrier(cmd)
	}
	return nil, true
}
func (f *fixture) barrier(cmd command) (any, bool) {
	switch cmd.Op {
	case "hold":
		if f.holds[cmd.Method] != nil {
			return nil, false
		}
		ch := make(chan struct{})
		f.holds[cmd.Method] = ch
		f.pending[cmd.Key] = ch
	case "release":
		ch := f.pending[cmd.Key]
		if ch == nil || ch == f.holds[cmd.Method] {
			return nil, false
		}
		close(ch)
		delete(f.pending, cmd.Key)
	case "fail":
		if cmd.Text == "" || f.failures[cmd.Method] != "" {
			return nil, false
		}
		f.failures[cmd.Method] = cmd.Text
		f.notify()
	case "complete":
		return nil, len(f.pending) == 0 && len(f.failures) == 0
	default:
		return nil, false
	}
	return nil, true
}
func method(path string) string {
	return strings.Replace(strings.TrimPrefix(path, "/vada.v1."), "/", ".", 1)
}

func (f *fixture) failure(name string) error {
	if f.offline {
		return fmt.Errorf("fixture: %w", connect.NewError(connect.CodeUnavailable, errors.New("offline")))
	}
	if reason := f.failures[name]; reason != "" {
		delete(f.failures, name)
		code := connect.CodeUnavailable
		if name == "Control.Rename" {
			code = connect.CodeFailedPrecondition
		}
		return fmt.Errorf("fixture: %w", connect.NewError(code, errors.New(reason)))
	}
	return nil
}

// Snapshot before waiting. Releasing a second call first delivers a genuinely stale first list.
func (f *fixture) begin(ctx context.Context, name string, request any) (snapshot, error) {
	f.Lock()
	f.calls[name] = append(f.calls[name], request)
	state := snapshot{discovery: f.discovery, rows: append([]row(nil), f.rows...)}
	ch := f.holds[name]
	delete(f.holds, name)
	err := f.failure(name)
	f.Unlock()
	if ch != nil {
		select {
		case <-ch:
		case <-ctx.Done():
			return snapshot{}, fmt.Errorf("held: %w", ctx.Err())
		}
	}
	return state, err
}
func (r row) session() *v1.HeadlessSession {
	return &v1.HeadlessSession{
		Host:            r.Host,
		ServiceRole:     r.ServiceRole,
		RepositoryId:    r.RepositoryID,
		RoleStatus:      r.RoleStatus,
		PlacementReason: r.PlacementReason,
		SchedulerHosts:  r.SchedulerHosts,
		Id:              r.ID,
		Dir:             r.Project,
		Label:           r.Label,
		State:           r.State,
		Summary:         r.Summary,
		Started:         r.Started,
		Changed:         r.Changed,
		Seen:            r.Seen,
		Archived:        r.Archived,
		Model:           r.Model,
		Harness:         r.Harness,
	}
}
func (r row) pane() *v1.Pane {
	return &v1.Pane{
		Id:            r.ID,
		Cwd:           r.Project,
		RepositoryId:  r.RepositoryID,
		Label:         r.Label,
		State:         r.State,
		Summary:       r.Summary,
		Host:          r.Host,
		VadaId:        r.ArchiveID,
		ClaudeSession: r.ID,
		Changed:       r.Changed,
		Seen:          r.Seen,
	}
}
func (f *fixture) archive(msg *v1.ArchiveRequest) error {
	f.Lock()
	defer f.Unlock()
	for i := range f.rows {
		r := &f.rows[i]
		if r.ArchiveID == msg.Id && r.ArchiveKind == msg.Kind {
			r.Archived = true
			f.notify()
			return nil
		}
	}
	return fmt.Errorf("fixture: %w", connect.NewError(connect.CodeNotFound, errors.New("missing row")))
}

func (f *fixture) update(id, title, state string) error {
	for i := range f.rows {
		r := &f.rows[i]
		if r.ID == id {
			if state != "" {
				r.State = state
			} else {
				r.Label = title
			}
			f.notify()
			return nil
		}
	}
	return fmt.Errorf("fixture: %w", connect.NewError(connect.CodeNotFound, errors.New("missing row")))
}

func (f *fixture) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		state, err := f.begin(ctx, method(req.Spec().Procedure), req.Any())
		if err != nil {
			return nil, err
		}
		switch msg := req.Any().(type) {
		case *v1.HostStatusRequest:
			return connect.NewResponse(state.status(msg)), nil
		case *v1.ResolveProjectRequest:
			if msg.Host == localHost {
				return connect.NewResponse(&v1.ResolveProjectResponse{
					Dir: msg.Dir, RepositoryId: state.repository(msg.Dir),
				}), nil
			}
		}
		return f.reply(state.rows, next)(ctx, req)
	}
}

func (f *fixture) reply(rows []row, next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		switch msg := req.Any().(type) {
		case *v1.DevicesRegisterRequest:
			f.Lock()
			defer f.Unlock()
			if f.denied[msg.Id] {
				return nil, fmt.Errorf(
					"fixture: %w",
					connect.NewError(connect.CodePermissionDenied, errors.New("refused")),
				)
			}
			if _, err := f.db.RegisterDevice(ctx, msg.Id, login, "web", captureHost, epoch()); err != nil {
				return nil, fmt.Errorf("register: %w", err)
			}
			return connect.NewResponse(
				&v1.DevicesRegisterResponse{
					Device: &v1.Device{Id: msg.Id, User: login, Kind: msg.Kind, Name: captureHost},
				},
			), nil
		case *v1.AccountsListRequest:
			return connect.NewResponse(
				&v1.AccountsListResponse{
					Accounts: []*v1.Account{
						{Id: "one", Name: "One", Provider: "codex"},
						{Id: "two", Name: "Two", Provider: "claude"},
					},
				},
			), nil
		case *v1.ArchiveRequest:
			return connect.NewResponse(&v1.ArchiveResponse{}), f.archive(msg)
		case *v1.RenameRequest:
			f.Lock()
			defer f.Unlock()
			return connect.NewResponse(&v1.RenameResponse{}), f.update(msg.Id, msg.Title, "")
		case *v1.PanesRenameRequest:
			f.Lock()
			defer f.Unlock()
			return connect.NewResponse(&v1.PanesRenameResponse{}), f.update(msg.Pane, msg.Title, "")
		case *v1.InterruptRequest:
			f.Lock()
			defer f.Unlock()
			return connect.NewResponse(&v1.InterruptResponse{}), f.update(msg.Id, "", "interrupted")
		case *v1.InboxListRequest:
			// The isolated service has no daemon to supply alerts. The HTTP device guard still applies.
			return connect.NewResponse(&v1.InboxListResponse{}), nil
		case *v1.InboxSendRequest:
			return f.send(ctx, msg.GetMessage())
		case *v1.SayRequest:
			return connect.NewResponse(&v1.SayResponse{}), nil
		case *v1.MarkSeenRequest:
			if msg.Live != nil && msg.Pane == "" {
				// Keep the listing stale to exercise cross-window sync and reload.
				return connect.NewResponse(&v1.MarkSeenResponse{}), nil
			}
		case *v1.SendTextRequest:
			return connect.NewResponse(&v1.SendTextResponse{}), nil
		}
		return lists(rows, next)(ctx, req)
	}
}
func lists(rows []row, next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		panes := &v1.PanesListResponse{}
		headless := &v1.ListHeadlessResponse{}
		sessions := &v1.ListResponse{}
		for _, item := range rows {
			switch {
			case item.Kind == "pane":
				panes.Panes = append(panes.Panes, item.pane())
			case item.ArchiveKind == sessionKind:
				sessions.Sessions = append(
					sessions.Sessions,
					&v1.Session{Id: item.ID, Label: item.Label, State: item.State, Summary: item.Summary},
				)
			default:
				headless.Sessions = append(headless.Sessions, item.session())
			}
		}
		switch req.Any().(type) {
		case *v1.PanesListRequest:
			return connect.NewResponse(panes), nil
		case *v1.ListHeadlessRequest:
			return connect.NewResponse(headless), nil
		case *v1.ListRequest:
			if rows != nil {
				return connect.NewResponse(sessions), nil
			}
		}
		return next(ctx, req)
	}
}

func (f *fixture) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return next
}
func (f *fixture) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return func(ctx context.Context, conn connect.StreamingHandlerConn) error {
		name := method(conn.Spec().Procedure)
		var id string
		var req any
		switch name {
		case "Sessions.WatchConversation":
			msg := &v1.SessionsWatchConversationRequest{}
			if err := conn.Receive(msg); err != nil {
				return fmt.Errorf("watch: %w", err)
			}
			id, req = msg.Id, msg
		case "Panes.WatchConversation":
			msg := &v1.WatchConversationRequest{}
			if err := conn.Receive(msg); err != nil {
				return fmt.Errorf("watch: %w", err)
			}
			id, req = msg.Pane, msg
		default:
			if _, err := f.begin(ctx, name, nil); err != nil {
				return err
			}
			return next(ctx, conn)
		}
		if _, err := f.begin(ctx, name, req); err != nil {
			return err
		}
		return f.stream(ctx, conn, name, id)
	}
}
func (f *fixture) stream(ctx context.Context, conn connect.StreamingHandlerConn, name, id string) error {
	for seq := int64(1); ; seq++ {
		f.Lock()
		changed := f.changed
		state := &v1.ConversationState{Context: &v1.ConversationContext{Tokens: sampleTokens, Window: sampleWindow}}
		for _, r := range f.rows {
			if r.ID == id {
				if r.Kind == "pane" {
					state.Pane = r.pane()
				} else {
					state.Session = r.session()
				}
			}
		}
		items := f.messages[id]
		err := f.failure(name)
		f.Unlock()
		if err != nil {
			return err
		}
		var delta any = &v1.SessionsWatchConversationResponse{Transcript: id, Seq: seq, Reset_: true, State: state, Items: items}
		if name == "Panes.WatchConversation" {
			delta = &v1.WatchConversationResponse{Transcript: id, Seq: seq, Reset_: true, State: state, Items: items}
		}
		if sendErr := conn.Send(delta); sendErr != nil {
			return fmt.Errorf("delta: %w", sendErr)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("watch: %w", ctx.Err())
		case <-changed:
		}
	}
}

// A receipt can be held after the upstream has accepted the send. This
// separates retries of the envelope from duplicate upstream deliveries.
func (f *fixture) send(ctx context.Context, msg *v1.ClientMessage) (*connect.Response[v1.InboxSendResponse], error) {
	if msg.GetId() == "" || msg.GetBody() == nil {
		return nil, fmt.Errorf("send: %w", connect.NewError(connect.CodeInvalidArgument, errors.New("empty message")))
	}
	f.Lock()
	if f.delivered == nil {
		f.delivered = map[string]bool{}
	}
	if !f.delivered[msg.Id] {
		f.delivered[msg.Id] = true
		f.calls["Inbox.Delivery"] = append(f.calls["Inbox.Delivery"], msg)
	}
	f.Unlock()
	receipt := &v1.MessageReceipt{Id: msg.Id, State: v1.ReceiptState_RECEIPT_STATE_DELIVERED}
	if _, err := f.begin(ctx, "Inbox.Receipt", receipt.Id); err != nil {
		receipt.State = v1.ReceiptState_RECEIPT_STATE_FAILED
		receipt.Code = "unavailable"
		receipt.Reason = "fixture delivery failed"
	}
	return connect.NewResponse(&v1.InboxSendResponse{Receipt: receipt}), nil
}
