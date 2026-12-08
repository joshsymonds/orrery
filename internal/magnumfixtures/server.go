package magnumfixtures

import (
	"context"
	"fmt"
	"net/http"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
)

// watchFile is the stream Field.Watch sends: the events of the everyday field, in sequence.
const watchFile = "field_watch_since.json"

// answers names the fixture each new call answers with, by its procedure. Field.Watch streams the events of its file.
//
//nolint:gochecknoglobals // a read-only table of the fixtures, read by every call and by the tests that check them
var answers = map[string]string{
	orreryv1connect.ProjectsListProcedure:           "projects_list.json",
	orreryv1connect.FieldGetProcedure:               "field_everyday.json",
	orreryv1connect.FieldWatchProcedure:             watchFile,
	orreryv1connect.FieldSinceProcedure:             "field_since.json",
	orreryv1connect.FieldLookedProcedure:            "field_looked.json",
	orreryv1connect.FieldMoveProcedure:              "field_move.json",
	orreryv1connect.FieldMoveClusterProcedure:       "field_move_cluster.json",
	orreryv1connect.FieldTieProcedure:               "field_tie.json",
	orreryv1connect.FieldUntieProcedure:             "field_untie.json",
	orreryv1connect.FieldRenameProcedure:            "field_rename.json",
	orreryv1connect.FieldHandBackTitleProcedure:     "field_hand_back_title.json",
	orreryv1connect.FieldNameClusterProcedure:       "field_name_cluster.json",
	orreryv1connect.FieldRecolourClusterProcedure:   "field_recolour_cluster.json",
	orreryv1connect.FieldAddToClusterProcedure:      "field_add_to_cluster.json",
	orreryv1connect.FieldDraftProcedure:             "field_draft.json",
	orreryv1connect.FieldCreateDesignProcedure:      "field_create_design.json",
	orreryv1connect.FieldPutAwayProcedure:           "field_put_away.json",
	orreryv1connect.FieldBringBackProcedure:         "field_bring_back.json",
	orreryv1connect.FieldReorganizeListProcedure:    "field_reorganize_list.json",
	orreryv1connect.FieldReorganizeAcceptProcedure:  "field_reorganize_accept.json",
	orreryv1connect.FieldReorganizeSkipProcedure:    "field_reorganize_skip.json",
	orreryv1connect.FieldUndoProcedure:              "field_undo.json",
	orreryv1connect.BlueprintsGetProcedure:          "blueprints_get.json",
	orreryv1connect.BlueprintsLanguageProcedure:     "blueprints_language.json",
	orreryv1connect.BlueprintsPictureProcedure:      "blueprints_picture.json",
	orreryv1connect.BlueprintsCommentProcedure:      "blueprints_comment.json",
	orreryv1connect.BlueprintsResolveStrayProcedure: "blueprints_resolve_stray.json",
	orreryv1connect.BlueprintsOfferProcedure:        "blueprints_offer.json",
	orreryv1connect.DesignsBeginProcedure:           "designs_begin.json",
	orreryv1connect.UsageFieldTotalsProcedure:       "usage_field_totals.json",
}

// Server answers the new Magnum calls from the committed fixtures, as Connect handlers, for tests to build against. Each
// call answers with the fixture its procedure names. Field.Get answers the everyday field for any project, and Field.Watch
// streams the events after the sequence number the request names, in order, and then ends.
//
// Server is not mounted on the live serve, which answers these calls unimplemented until their stage 2 epics fill them in.
type Server struct {
	fixtures map[string][]proto.Message
}

// NewServer decodes the fixtures under root, as Root names them, and returns the server that answers from them. A fixture
// that does not decode is an error.
func NewServer(root string) (*Server, error) {
	entries, err := Manifest(root)
	if err != nil {
		return nil, err
	}
	srv := &Server{fixtures: make(map[string][]proto.Message, len(entries))}
	var msgs []proto.Message
	for _, entry := range entries {
		if entry.Format != FormatProtojson && entry.Format != FormatStream {
			continue
		}
		msgs, err = Decode(root, entry)
		if err != nil {
			return nil, err
		}
		srv.fixtures[entry.File] = msgs
	}
	return srv, nil
}

// Handler returns the handler that serves Projects, Field, Blueprints, Designs and Usage from the fixtures. Designs and
// Usage answer their one new call each; their other calls are unimplemented. A call added to a service later and not
// answered here is unimplemented too, so TestMagnumFixturesServerAnswersEveryCall fails for it.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	projectsPath, projects := orreryv1connect.NewProjectsHandler(projectsServer{s: s})
	mux.Handle(projectsPath, projects)
	fieldPath, field := orreryv1connect.NewFieldHandler(fieldServer{s: s})
	mux.Handle(fieldPath, field)
	blueprintsPath, blueprints := orreryv1connect.NewBlueprintsHandler(blueprintsServer{s: s})
	mux.Handle(blueprintsPath, blueprints)
	designsPath, designs := orreryv1connect.NewDesignsHandler(designsServer{s: s})
	mux.Handle(designsPath, designs)
	usagePath, usage := orreryv1connect.NewUsageHandler(usageServer{s: s})
	mux.Handle(usagePath, usage)
	return mux
}

// fixturesFor returns the messages of the fixture a procedure answers with.
func (s *Server) fixturesFor(procedure string) ([]proto.Message, error) {
	file, ok := answers[procedure]
	if !ok {
		return nil, fmt.Errorf("no fixture answers %s", procedure)
	}
	msgs, ok := s.fixtures[file]
	if !ok {
		return nil, fmt.Errorf("%s answers %s, which the manifest does not name", procedure, file)
	}
	return msgs, nil
}

// unary answers a unary call with the one message of the fixture its procedure names, as a copy of it, so a handler
// cannot change the fixture.
func unary[Msg any](srv *Server, procedure string) (*connect.Response[Msg], error) {
	msgs, err := srv.fixturesFor(procedure)
	if err != nil {
		return nil, err
	}
	if len(msgs) != 1 {
		return nil, fmt.Errorf("%s answers with %d messages; want one", procedure, len(msgs))
	}
	msg, ok := any(proto.Clone(msgs[0])).(*Msg)
	if !ok {
		return nil, fmt.Errorf("%s answers with a %T; want a %T", procedure, msgs[0], new(Msg))
	}
	return connect.NewResponse(msg), nil
}

// projectsServer answers Projects from the fixtures. Its unimplemented embedding answers any call added to the service
// later.
type projectsServer struct {
	orreryv1connect.UnimplementedProjectsHandler
	s *Server
}

// List answers with the project directories of projects_list.json.
func (p projectsServer) List(
	_ context.Context,
	_ *connect.Request[orreryv1.ProjectsListRequest],
) (*connect.Response[orreryv1.ProjectsListResponse], error) {
	return unary[orreryv1.ProjectsListResponse](p.s, orreryv1connect.ProjectsListProcedure)
}

// fieldServer answers Field from the fixtures. Its unimplemented embedding answers any call added to the service later.
type fieldServer struct {
	orreryv1connect.UnimplementedFieldHandler
	s *Server
}

// Get answers with the everyday field.
func (f fieldServer) Get(
	_ context.Context,
	_ *connect.Request[orreryv1.FieldGetRequest],
) (*connect.Response[orreryv1.FieldGetResponse], error) {
	return unary[orreryv1.FieldGetResponse](f.s, orreryv1connect.FieldGetProcedure)
}

// Watch streams the events of watchFile after the sequence number the request names, in order.
func (f fieldServer) Watch(
	_ context.Context,
	req *connect.Request[orreryv1.FieldWatchRequest],
	stream *connect.ServerStream[orreryv1.FieldWatchResponse],
) error {
	msgs, err := f.s.fixturesFor(orreryv1connect.FieldWatchProcedure)
	if err != nil {
		return err
	}
	for _, msg := range msgs {
		event, ok := msg.(*orreryv1.FieldWatchResponse)
		if !ok {
			return fmt.Errorf(
				"%s answers with a %T; want a FieldWatchResponse",
				orreryv1connect.FieldWatchProcedure,
				msg,
			)
		}
		if event.GetEvent().GetSeq() <= req.Msg.GetAfterSeq() {
			continue
		}
		if sendErr := stream.Send(event); sendErr != nil {
			return fmt.Errorf("send event %d: %w", event.GetEvent().GetSeq(), sendErr)
		}
	}
	return nil
}

// Since answers with the changes of field_since.json.
func (f fieldServer) Since(
	_ context.Context,
	_ *connect.Request[orreryv1.FieldSinceRequest],
) (*connect.Response[orreryv1.FieldSinceResponse], error) {
	return unary[orreryv1.FieldSinceResponse](f.s, orreryv1connect.FieldSinceProcedure)
}

// Looked answers with the time of field_looked.json.
func (f fieldServer) Looked(
	_ context.Context,
	_ *connect.Request[orreryv1.FieldLookedRequest],
) (*connect.Response[orreryv1.FieldLookedResponse], error) {
	return unary[orreryv1.FieldLookedResponse](f.s, orreryv1connect.FieldLookedProcedure)
}

// Move answers with the move of field_move.json, with its undo token.
func (f fieldServer) Move(
	_ context.Context,
	_ *connect.Request[orreryv1.FieldMoveRequest],
) (*connect.Response[orreryv1.FieldMoveResponse], error) {
	return unary[orreryv1.FieldMoveResponse](f.s, orreryv1connect.FieldMoveProcedure)
}

// MoveCluster answers with the cluster move of field_move_cluster.json, with its undo token.
func (f fieldServer) MoveCluster(
	_ context.Context,
	_ *connect.Request[orreryv1.FieldMoveClusterRequest],
) (*connect.Response[orreryv1.FieldMoveClusterResponse], error) {
	return unary[orreryv1.FieldMoveClusterResponse](f.s, orreryv1connect.FieldMoveClusterProcedure)
}

// Tie answers with the tie of field_tie.json, with its undo token.
func (f fieldServer) Tie(
	_ context.Context,
	_ *connect.Request[orreryv1.FieldTieRequest],
) (*connect.Response[orreryv1.FieldTieResponse], error) {
	return unary[orreryv1.FieldTieResponse](f.s, orreryv1connect.FieldTieProcedure)
}

// Untie answers with the untie of field_untie.json, with its undo token.
func (f fieldServer) Untie(
	_ context.Context,
	_ *connect.Request[orreryv1.FieldUntieRequest],
) (*connect.Response[orreryv1.FieldUntieResponse], error) {
	return unary[orreryv1.FieldUntieResponse](f.s, orreryv1connect.FieldUntieProcedure)
}

// Rename answers with the empty response of field_rename.json.
func (f fieldServer) Rename(
	_ context.Context,
	_ *connect.Request[orreryv1.FieldRenameRequest],
) (*connect.Response[orreryv1.FieldRenameResponse], error) {
	return unary[orreryv1.FieldRenameResponse](f.s, orreryv1connect.FieldRenameProcedure)
}

// HandBackTitle answers with the empty response of field_hand_back_title.json.
func (f fieldServer) HandBackTitle(
	_ context.Context,
	_ *connect.Request[orreryv1.FieldHandBackTitleRequest],
) (*connect.Response[orreryv1.FieldHandBackTitleResponse], error) {
	return unary[orreryv1.FieldHandBackTitleResponse](f.s, orreryv1connect.FieldHandBackTitleProcedure)
}

// NameCluster answers with the naming of field_name_cluster.json, with its undo token.
func (f fieldServer) NameCluster(
	_ context.Context,
	_ *connect.Request[orreryv1.FieldNameClusterRequest],
) (*connect.Response[orreryv1.FieldNameClusterResponse], error) {
	return unary[orreryv1.FieldNameClusterResponse](f.s, orreryv1connect.FieldNameClusterProcedure)
}

// RecolourCluster answers with the swatch of field_recolour_cluster.json, with its undo token.
func (f fieldServer) RecolourCluster(
	_ context.Context,
	_ *connect.Request[orreryv1.FieldRecolourClusterRequest],
) (*connect.Response[orreryv1.FieldRecolourClusterResponse], error) {
	return unary[orreryv1.FieldRecolourClusterResponse](f.s, orreryv1connect.FieldRecolourClusterProcedure)
}

// AddToCluster answers with the addition of field_add_to_cluster.json, with its undo token.
func (f fieldServer) AddToCluster(
	_ context.Context,
	_ *connect.Request[orreryv1.FieldAddToClusterRequest],
) (*connect.Response[orreryv1.FieldAddToClusterResponse], error) {
	return unary[orreryv1.FieldAddToClusterResponse](f.s, orreryv1connect.FieldAddToClusterProcedure)
}

// Draft answers with the title and description of field_draft.json.
func (f fieldServer) Draft(
	_ context.Context,
	_ *connect.Request[orreryv1.FieldDraftRequest],
) (*connect.Response[orreryv1.FieldDraftResponse], error) {
	return unary[orreryv1.FieldDraftResponse](f.s, orreryv1connect.FieldDraftProcedure)
}

// CreateDesign answers with the design of field_create_design.json, with its undo token.
func (f fieldServer) CreateDesign(
	_ context.Context,
	_ *connect.Request[orreryv1.FieldCreateDesignRequest],
) (*connect.Response[orreryv1.FieldCreateDesignResponse], error) {
	return unary[orreryv1.FieldCreateDesignResponse](f.s, orreryv1connect.FieldCreateDesignProcedure)
}

// PutAway answers with the put-away of field_put_away.json, with its undo token.
func (f fieldServer) PutAway(
	_ context.Context,
	_ *connect.Request[orreryv1.FieldPutAwayRequest],
) (*connect.Response[orreryv1.FieldPutAwayResponse], error) {
	return unary[orreryv1.FieldPutAwayResponse](f.s, orreryv1connect.FieldPutAwayProcedure)
}

// BringBack answers with the bring-back of field_bring_back.json, with its undo token.
func (f fieldServer) BringBack(
	_ context.Context,
	_ *connect.Request[orreryv1.FieldBringBackRequest],
) (*connect.Response[orreryv1.FieldBringBackResponse], error) {
	return unary[orreryv1.FieldBringBackResponse](f.s, orreryv1connect.FieldBringBackProcedure)
}

// ReorganizeList answers with the proposals of field_reorganize_list.json.
func (f fieldServer) ReorganizeList(
	_ context.Context,
	_ *connect.Request[orreryv1.FieldReorganizeListRequest],
) (*connect.Response[orreryv1.FieldReorganizeListResponse], error) {
	return unary[orreryv1.FieldReorganizeListResponse](f.s, orreryv1connect.FieldReorganizeListProcedure)
}

// ReorganizeAccept answers with the accepted proposal of field_reorganize_accept.json, with its undo token.
func (f fieldServer) ReorganizeAccept(
	_ context.Context,
	_ *connect.Request[orreryv1.FieldReorganizeAcceptRequest],
) (*connect.Response[orreryv1.FieldReorganizeAcceptResponse], error) {
	return unary[orreryv1.FieldReorganizeAcceptResponse](f.s, orreryv1connect.FieldReorganizeAcceptProcedure)
}

// ReorganizeSkip answers with the empty response of field_reorganize_skip.json.
func (f fieldServer) ReorganizeSkip(
	_ context.Context,
	_ *connect.Request[orreryv1.FieldReorganizeSkipRequest],
) (*connect.Response[orreryv1.FieldReorganizeSkipResponse], error) {
	return unary[orreryv1.FieldReorganizeSkipResponse](f.s, orreryv1connect.FieldReorganizeSkipProcedure)
}

// Undo answers with the empty response of field_undo.json.
func (f fieldServer) Undo(
	_ context.Context,
	_ *connect.Request[orreryv1.FieldUndoRequest],
) (*connect.Response[orreryv1.FieldUndoResponse], error) {
	return unary[orreryv1.FieldUndoResponse](f.s, orreryv1connect.FieldUndoProcedure)
}

// blueprintsServer answers Blueprints from the fixtures. Its unimplemented embedding answers any call added to the
// service later.
type blueprintsServer struct {
	orreryv1connect.UnimplementedBlueprintsHandler
	s *Server
}

// Get answers with round 9's blueprint record.
func (b blueprintsServer) Get(
	_ context.Context,
	_ *connect.Request[orreryv1.BlueprintsGetRequest],
) (*connect.Response[orreryv1.BlueprintsGetResponse], error) {
	return unary[orreryv1.BlueprintsGetResponse](b.s, orreryv1connect.BlueprintsGetProcedure)
}

// Language answers with the blueprint language.
func (b blueprintsServer) Language(
	_ context.Context,
	_ *connect.Request[orreryv1.BlueprintsLanguageRequest],
) (*connect.Response[orreryv1.BlueprintsLanguageResponse], error) {
	return unary[orreryv1.BlueprintsLanguageResponse](b.s, orreryv1connect.BlueprintsLanguageProcedure)
}

// Picture answers with the picture of round 9's head sheet.
func (b blueprintsServer) Picture(
	_ context.Context,
	_ *connect.Request[orreryv1.BlueprintsPictureRequest],
) (*connect.Response[orreryv1.BlueprintsPictureResponse], error) {
	return unary[orreryv1.BlueprintsPictureResponse](b.s, orreryv1connect.BlueprintsPictureProcedure)
}

// Comment answers with round 9's record after the owner's words on a pin.
func (b blueprintsServer) Comment(
	_ context.Context,
	_ *connect.Request[orreryv1.BlueprintsCommentRequest],
) (*connect.Response[orreryv1.BlueprintsCommentResponse], error) {
	return unary[orreryv1.BlueprintsCommentResponse](b.s, orreryv1connect.BlueprintsCommentProcedure)
}

// ResolveStray answers with round 9's record after its stray is settled.
func (b blueprintsServer) ResolveStray(
	_ context.Context,
	_ *connect.Request[orreryv1.BlueprintsResolveStrayRequest],
) (*connect.Response[orreryv1.BlueprintsResolveStrayResponse], error) {
	return unary[orreryv1.BlueprintsResolveStrayResponse](b.s, orreryv1connect.BlueprintsResolveStrayProcedure)
}

// Offer answers with host capacity's record after the owner's call on a goal.
func (b blueprintsServer) Offer(
	_ context.Context,
	_ *connect.Request[orreryv1.BlueprintsOfferRequest],
) (*connect.Response[orreryv1.BlueprintsOfferResponse], error) {
	return unary[orreryv1.BlueprintsOfferResponse](b.s, orreryv1connect.BlueprintsOfferProcedure)
}

// designsServer answers Designs.Begin from the fixtures. Its other calls are unimplemented.
type designsServer struct {
	orreryv1connect.UnimplementedDesignsHandler
	s *Server
}

// Begin answers with the epics round 9 began, in start order.
func (d designsServer) Begin(
	_ context.Context,
	_ *connect.Request[orreryv1.DesignsBeginRequest],
) (*connect.Response[orreryv1.DesignsBeginResponse], error) {
	return unary[orreryv1.DesignsBeginResponse](d.s, orreryv1connect.DesignsBeginProcedure)
}

// usageServer answers Usage.FieldTotals from the fixtures. Its other calls are unimplemented.
type usageServer struct {
	orreryv1connect.UnimplementedUsageHandler
	s *Server
}

// FieldTotals answers with what each piece of the everyday field has cost.
func (u usageServer) FieldTotals(
	_ context.Context,
	_ *connect.Request[orreryv1.UsageFieldTotalsRequest],
) (*connect.Response[orreryv1.UsageFieldTotalsResponse], error) {
	return unary[orreryv1.UsageFieldTotalsResponse](u.s, orreryv1connect.UsageFieldTotalsProcedure)
}
