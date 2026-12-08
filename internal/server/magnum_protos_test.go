package server_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/server"
)

// magnumClock is the fake clock the Magnum serve test is configured with, and the time its invented events are dated.
// The test never reads the wall clock.
func magnumClock() time.Time {
	return time.Date(2027, time.January, 15, 9, 0, 0, 0, time.UTC)
}

// The stage 2 epics the Magnum calls name until they fill them in, as their contract ids in orrery-0668c87.
const (
	epicFieldServe = "magnum-field-serve"
	epicPulse      = "magnum-pulse"
	epicWords      = "magnum-words"
)

// newMagnumServer serves a guarded handler built with a fake clock and returns the URL of a test server for it.
func newMagnumServer(t *testing.T) string {
	t.Helper()
	handler, err := server.New(server.Config{
		Logins: []string{allowedLogin},
		Tmux:   newTmuxClient(t),
		Push:   newPushStore(t),
		Now:    magnumClock,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return srv.URL
}

// magnumHTTPClient returns an HTTP client whose requests carry the login and client headers the guard requires.
func magnumHTTPClient() *http.Client {
	return &http.Client{Transport: headerTransport{base: http.DefaultTransport, login: allowedLogin}}
}

// assertMagnumUnimplemented fails unless err is a Connect unimplemented error whose message names epic.
func assertMagnumUnimplemented(t *testing.T, err error, epic string) {
	t.Helper()
	if code := connect.CodeOf(err); code != connect.CodeUnimplemented {
		t.Fatalf("code = %v (err %v), want %v", code, err, connect.CodeUnimplemented)
	}
	var connectErr *connect.Error
	if !errors.As(err, &connectErr) {
		t.Fatalf("err %v is not a connect error", err)
	}
	if !strings.Contains(connectErr.Message(), epic) {
		t.Fatalf("message %q does not name stage 2 epic %q", connectErr.Message(), epic)
	}
}

// unaryCall adapts a generated client call of a unary RPC, with the request req, into a call that returns its error.
func unaryCall[Req, Resp any](
	call func(context.Context, *connect.Request[Req]) (*connect.Response[Resp], error),
	req *Req,
) func(context.Context) error {
	return func(ctx context.Context) error {
		_, err := call(ctx, connect.NewRequest(req))
		return err
	}
}

// roundTrip marshals m to the wire and unmarshals it into a new message of the same type, which it returns.
func roundTrip[M proto.Message](t *testing.T, m M) M {
	t.Helper()
	wire, err := proto.Marshal(m)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	got, ok := m.ProtoReflect().New().Interface().(M)
	if !ok {
		t.Fatalf("a new %T is not a %T", m, m)
	}
	if err := proto.Unmarshal(wire, got); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	return got
}

// TestMagnumProtosProjects checks that serve mounts Projects and answers its List unimplemented, naming the epic that
// fills it in, and that a project carries the fields its card draws.
func TestMagnumProtosProjects(t *testing.T) {
	projects := orreryv1connect.NewProjectsClient(magnumHTTPClient(), newMagnumServer(t))

	t.Run("Projects.List unimplemented, naming "+epicFieldServe, func(t *testing.T) {
		_, err := projects.List(t.Context(), connect.NewRequest(&orreryv1.ProjectsListRequest{}))
		assertMagnumUnimplemented(t, err, epicFieldServe)
	})

	t.Run("Project carries the card's fields", func(t *testing.T) {
		resp := &orreryv1.ProjectsListResponse{Projects: []*orreryv1.Project{{
			Name:        "invented-project",
			Path:        "/invented/projects/invented-project",
			Line:        "An invented project for a test.",
			Description: "Nothing here is real: every value is made up for the test.",
			Counts: &orreryv1.ProjectCounts{
				Conversations: 3,
				Designs:       2,
				Parts:         5,
				Building:      1,
				NeedsYou:      1,
			},
			Minimap: []*orreryv1.ProjectMinimapCell{
				{Column: 1, Row: -2, Colour: proto.Int32(2), Dot: orreryv1.ProjectDot_PROJECT_DOT_PART_BUILDING.Enum()},
				{Column: 0, Row: 0, Dot: orreryv1.ProjectDot_PROJECT_DOT_DESIGN.Enum()},
			},
			PinnedAccount: "invented-account",
		}}}
		got := roundTrip(t, resp)
		if !proto.Equal(got, resp) {
			t.Fatalf("round trip = %v, want %v", got, resp)
		}
		project := got.GetProjects()[0]
		if project.GetCounts().GetNeedsYou() != 1 || project.GetPinnedAccount() != "invented-account" {
			t.Fatalf("counts or pinned account lost: %v", project)
		}
		if len(project.GetMinimap()) != 2 || project.GetMinimap()[0].GetColour() != 2 {
			t.Fatalf("minimap cells lost: %v", project.GetMinimap())
		}
	})
}

// TestMagnumProtosField checks that serve mounts Field and answers each of its calls unimplemented, naming the stage 2
// epic that fills it in, and that its messages carry the pieces, areas, clusters, undo tokens and resume sequence the
// field draws.
func TestMagnumProtosField(t *testing.T) {
	field := orreryv1connect.NewFieldClient(magnumHTTPClient(), newMagnumServer(t))

	calls := []struct {
		name string
		epic string
		call func(context.Context) error
	}{
		{"Field.Get", epicFieldServe, unaryCall(field.Get, &orreryv1.FieldGetRequest{})},
		{"Field.Since", epicPulse, unaryCall(field.Since, &orreryv1.FieldSinceRequest{})},
		{"Field.Looked", epicPulse, unaryCall(field.Looked, &orreryv1.FieldLookedRequest{})},
		{"Field.Move", epicFieldServe, unaryCall(field.Move, &orreryv1.FieldMoveRequest{})},
		{"Field.MoveCluster", epicFieldServe, unaryCall(field.MoveCluster, &orreryv1.FieldMoveClusterRequest{})},
		{"Field.Tie", epicFieldServe, unaryCall(field.Tie, &orreryv1.FieldTieRequest{})},
		{"Field.Untie", epicFieldServe, unaryCall(field.Untie, &orreryv1.FieldUntieRequest{})},
		{"Field.Rename", epicFieldServe, unaryCall(field.Rename, &orreryv1.FieldRenameRequest{})},
		{"Field.HandBackTitle", epicFieldServe, unaryCall(field.HandBackTitle, &orreryv1.FieldHandBackTitleRequest{})},
		{"Field.NameCluster", epicFieldServe, unaryCall(field.NameCluster, &orreryv1.FieldNameClusterRequest{})},
		{
			"Field.RecolourCluster",
			epicFieldServe,
			unaryCall(field.RecolourCluster, &orreryv1.FieldRecolourClusterRequest{}),
		},
		{"Field.AddToCluster", epicFieldServe, unaryCall(field.AddToCluster, &orreryv1.FieldAddToClusterRequest{})},
		{"Field.Draft", epicWords, unaryCall(field.Draft, &orreryv1.FieldDraftRequest{})},
		{"Field.CreateDesign", epicFieldServe, unaryCall(field.CreateDesign, &orreryv1.FieldCreateDesignRequest{})},
		{"Field.PutAway", epicFieldServe, unaryCall(field.PutAway, &orreryv1.FieldPutAwayRequest{})},
		{"Field.BringBack", epicFieldServe, unaryCall(field.BringBack, &orreryv1.FieldBringBackRequest{})},
		{"Field.ReorganizeList", epicWords, unaryCall(field.ReorganizeList, &orreryv1.FieldReorganizeListRequest{})},
		{
			"Field.ReorganizeAccept",
			epicWords,
			unaryCall(field.ReorganizeAccept, &orreryv1.FieldReorganizeAcceptRequest{}),
		},
		{"Field.ReorganizeSkip", epicWords, unaryCall(field.ReorganizeSkip, &orreryv1.FieldReorganizeSkipRequest{})},
		{"Field.Undo", epicFieldServe, unaryCall(field.Undo, &orreryv1.FieldUndoRequest{})},
	}
	for _, c := range calls {
		t.Run(c.name+" unimplemented, naming "+c.epic, func(t *testing.T) {
			assertMagnumUnimplemented(t, c.call(t.Context()), c.epic)
		})
	}

	t.Run("Field.Watch unimplemented, naming "+epicPulse, func(t *testing.T) {
		stream, err := field.Watch(t.Context(), connect.NewRequest(&orreryv1.FieldWatchRequest{
			Project:  "invented-project",
			AfterSeq: 41,
		}))
		if err == nil {
			// The stub sends no message, so one Receive reads the stream's end and its error.
			stream.Receive()
			err = stream.Err()
		}
		assertMagnumUnimplemented(t, err, epicPulse)
	})

	t.Run("Field.Get response carries pieces, areas and clusters with members and cells", func(t *testing.T) {
		place := func(column, row int32) *orreryv1.FieldCell {
			return &orreryv1.FieldCell{Column: column, Row: row}
		}
		resp := &orreryv1.FieldGetResponse{
			Pieces: []*orreryv1.FieldPiece{
				{
					Id:    "invented-conversation",
					Kind:  orreryv1.FieldPieceKind_FIELD_PIECE_KIND_CONVERSATION,
					Title: "An invented conversation",
					Code:  "mars",
					State: orreryv1.FieldPieceState_FIELD_PIECE_STATE_WORKING,
					Host:  "invented-host",
					Place: place(-1, 2),
				},
				{
					Id:           "invented-design",
					Kind:         orreryv1.FieldPieceKind_FIELD_PIECE_KIND_DESIGN,
					Title:        "An invented design",
					Sigil:        "tower@24,30,34",
					State:        orreryv1.FieldPieceState_FIELD_PIECE_STATE_OPEN,
					Place:        place(0, 0),
					Conversation: "invented-conversation",
				},
				{
					Id:          "invented-part",
					Kind:        orreryv1.FieldPieceKind_FIELD_PIECE_KIND_PART,
					Title:       "An invented part",
					Sigil:       "gate@24,24,44",
					State:       orreryv1.FieldPieceState_FIELD_PIECE_STATE_BUILDING,
					Place:       place(1, 0),
					Design:      "invented-design",
					StartsAfter: []string{"invented-earlier-part"},
					StartOrder:  2,
					Host:        "invented-host",
					Description: "Invented for the test.",
				},
			},
			Areas: []*orreryv1.FieldArea{{
				Design: "invented-design",
				Name:   "INVENTED",
				Cells:  []*orreryv1.FieldCell{place(0, 0), place(1, 0), place(-1, 1)},
			}},
			Clusters: []*orreryv1.FieldCluster{{
				Id:         "invented-cluster",
				Name:       "Invented group",
				OwnerNamed: true,
				Colour:     2,
				Members:    []string{"invented-conversation", "invented-design"},
				Cells:      []*orreryv1.FieldCell{place(-1, 2), place(0, 0)},
			}},
		}
		got := roundTrip(t, resp)
		if !proto.Equal(got, resp) {
			t.Fatalf("round trip = %v, want %v", got, resp)
		}
		if len(got.GetPieces()) != 3 || got.GetPieces()[2].GetDesign() != "invented-design" {
			t.Fatalf("pieces lost: %v", got.GetPieces())
		}
		if cells := got.GetAreas()[0].GetCells(); len(cells) != 3 {
			t.Fatalf("area cells = %v, want 3", cells)
		}
		cluster := got.GetClusters()[0]
		if len(cluster.GetMembers()) != 2 || len(cluster.GetCells()) != 2 {
			t.Fatalf("cluster members %v and cells %v, want 2 and 2", cluster.GetMembers(), cluster.GetCells())
		}
	})

	t.Run("reversible responses carry an undo token", func(t *testing.T) {
		reversible := []proto.Message{
			&orreryv1.FieldMoveResponse{},
			&orreryv1.FieldMoveClusterResponse{},
			&orreryv1.FieldTieResponse{},
			&orreryv1.FieldUntieResponse{},
			&orreryv1.FieldNameClusterResponse{},
			&orreryv1.FieldRecolourClusterResponse{},
			&orreryv1.FieldAddToClusterResponse{},
			&orreryv1.FieldCreateDesignResponse{},
			&orreryv1.FieldPutAwayResponse{},
			&orreryv1.FieldBringBackResponse{},
			&orreryv1.FieldReorganizeAcceptResponse{},
		}
		for _, msg := range reversible {
			name := string(msg.ProtoReflect().Descriptor().Name())
			fd := msg.ProtoReflect().Descriptor().Fields().ByName("undo_token")
			if fd == nil || fd.Kind() != protoreflect.StringKind {
				t.Fatalf("%s has no string undo_token field", name)
			}
			msg.ProtoReflect().Set(fd, protoreflect.ValueOfString("invented-undo-token"))
			got := roundTrip(t, msg)
			if token := got.ProtoReflect().Get(fd).String(); token != "invented-undo-token" {
				t.Fatalf("%s undo_token = %q after the wire, want invented-undo-token", name, token)
			}
		}
	})

	t.Run("Field.Watch request takes a resume sequence", func(t *testing.T) {
		req := roundTrip(t, &orreryv1.FieldWatchRequest{Project: "invented-project", AfterSeq: 41})
		if req.GetProject() != "invented-project" || req.GetAfterSeq() != 41 {
			t.Fatalf("watch request = %v, want project invented-project after seq 41", req)
		}
	})

	t.Run("Field.Since and Field.Looked carry the event, its sentence and the fake time", func(t *testing.T) {
		since := roundTrip(t, &orreryv1.FieldSinceResponse{Entries: []*orreryv1.FieldSinceEntry{{
			Event: &orreryv1.FieldEvent{
				Seq:  42,
				Time: magnumClock().Unix(),
				Payload: &orreryv1.FieldEvent_PieceChanged{
					PieceChanged: &orreryv1.PieceChanged{Piece: "invented-part", State: "building"},
				},
			},
			Sentence: "An invented part started building.",
		}}})
		entry := since.GetEntries()[0]
		if entry.GetEvent().GetSeq() != 42 || entry.GetSentence() == "" {
			t.Fatalf("since entry = %v, want seq 42 with a sentence", entry)
		}
		looked := roundTrip(t, &orreryv1.FieldLookedResponse{LookedAt: magnumClock().Unix()})
		if looked.GetLookedAt() != magnumClock().Unix() {
			t.Fatalf("looked at = %d, want %d", looked.GetLookedAt(), magnumClock().Unix())
		}
	})
}
