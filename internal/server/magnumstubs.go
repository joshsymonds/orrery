package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"connectrpc.com/connect"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	orreryv1connect "github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
)

// Stage 2 epics that fill in the Magnum calls serve answers unimplemented until they land. Each name is the epic's
// contract id in orrery-0668c87.
const (
	// magnumFieldServeEpic fills in Projects.List and the Field calls except Since, Looked, Watch, Draft and Reorganize.
	magnumFieldServeEpic = "magnum-field-serve"
	// magnumPulseEpic fills in Field.Watch, Field.Since and Field.Looked.
	magnumPulseEpic = "magnum-pulse"
	// magnumWordsEpic fills in Field.Draft and the Field.Reorganize calls.
	magnumWordsEpic = "magnum-words"
)

// magnumUnimplemented answers a call of a Magnum service whose stage 2 epic has not filled it in: unimplemented, with a
// message that names the call and the epic.
func magnumUnimplemented(call, epic string) error {
	return errors.Join(connect.NewError(
		connect.CodeUnimplemented,
		fmt.Errorf("%s is not served yet: stage 2 epic %s fills it in", call, epic),
	))
}

// projectsStub answers orrery.v1.Projects until magnum-field-serve fills it in.
type projectsStub struct{}

// List answers unimplemented, naming magnum-field-serve.
func (projectsStub) List(
	context.Context,
	*connect.Request[orreryv1.ProjectsListRequest],
) (*connect.Response[orreryv1.ProjectsListResponse], error) {
	return nil, magnumUnimplemented("Projects.List", magnumFieldServeEpic)
}

// fieldStub answers orrery.v1.Field until the stage 2 epic that owns each call fills it in.
type fieldStub struct{}

// Get answers unimplemented, naming magnum-field-serve.
func (fieldStub) Get(
	context.Context,
	*connect.Request[orreryv1.FieldGetRequest],
) (*connect.Response[orreryv1.FieldGetResponse], error) {
	return nil, magnumUnimplemented("Field.Get", magnumFieldServeEpic)
}

// Watch answers unimplemented, naming magnum-pulse.
func (fieldStub) Watch(
	context.Context,
	*connect.Request[orreryv1.FieldWatchRequest],
	*connect.ServerStream[orreryv1.FieldWatchResponse],
) error {
	return magnumUnimplemented("Field.Watch", magnumPulseEpic)
}

// Since answers unimplemented, naming magnum-pulse.
func (fieldStub) Since(
	context.Context,
	*connect.Request[orreryv1.FieldSinceRequest],
) (*connect.Response[orreryv1.FieldSinceResponse], error) {
	return nil, magnumUnimplemented("Field.Since", magnumPulseEpic)
}

// Looked answers unimplemented, naming magnum-pulse.
func (fieldStub) Looked(
	context.Context,
	*connect.Request[orreryv1.FieldLookedRequest],
) (*connect.Response[orreryv1.FieldLookedResponse], error) {
	return nil, magnumUnimplemented("Field.Looked", magnumPulseEpic)
}

// Move answers unimplemented, naming magnum-field-serve.
func (fieldStub) Move(
	context.Context,
	*connect.Request[orreryv1.FieldMoveRequest],
) (*connect.Response[orreryv1.FieldMoveResponse], error) {
	return nil, magnumUnimplemented("Field.Move", magnumFieldServeEpic)
}

// MoveCluster answers unimplemented, naming magnum-field-serve.
func (fieldStub) MoveCluster(
	context.Context,
	*connect.Request[orreryv1.FieldMoveClusterRequest],
) (*connect.Response[orreryv1.FieldMoveClusterResponse], error) {
	return nil, magnumUnimplemented("Field.MoveCluster", magnumFieldServeEpic)
}

// Tie answers unimplemented, naming magnum-field-serve.
func (fieldStub) Tie(
	context.Context,
	*connect.Request[orreryv1.FieldTieRequest],
) (*connect.Response[orreryv1.FieldTieResponse], error) {
	return nil, magnumUnimplemented("Field.Tie", magnumFieldServeEpic)
}

// Untie answers unimplemented, naming magnum-field-serve.
func (fieldStub) Untie(
	context.Context,
	*connect.Request[orreryv1.FieldUntieRequest],
) (*connect.Response[orreryv1.FieldUntieResponse], error) {
	return nil, magnumUnimplemented("Field.Untie", magnumFieldServeEpic)
}

// Rename answers unimplemented, naming magnum-field-serve.
func (fieldStub) Rename(
	context.Context,
	*connect.Request[orreryv1.FieldRenameRequest],
) (*connect.Response[orreryv1.FieldRenameResponse], error) {
	return nil, magnumUnimplemented("Field.Rename", magnumFieldServeEpic)
}

// HandBackTitle answers unimplemented, naming magnum-field-serve.
func (fieldStub) HandBackTitle(
	context.Context,
	*connect.Request[orreryv1.FieldHandBackTitleRequest],
) (*connect.Response[orreryv1.FieldHandBackTitleResponse], error) {
	return nil, magnumUnimplemented("Field.HandBackTitle", magnumFieldServeEpic)
}

// NameCluster answers unimplemented, naming magnum-field-serve.
func (fieldStub) NameCluster(
	context.Context,
	*connect.Request[orreryv1.FieldNameClusterRequest],
) (*connect.Response[orreryv1.FieldNameClusterResponse], error) {
	return nil, magnumUnimplemented("Field.NameCluster", magnumFieldServeEpic)
}

// RecolourCluster answers unimplemented, naming magnum-field-serve.
func (fieldStub) RecolourCluster(
	context.Context,
	*connect.Request[orreryv1.FieldRecolourClusterRequest],
) (*connect.Response[orreryv1.FieldRecolourClusterResponse], error) {
	return nil, magnumUnimplemented("Field.RecolourCluster", magnumFieldServeEpic)
}

// AddToCluster answers unimplemented, naming magnum-field-serve.
func (fieldStub) AddToCluster(
	context.Context,
	*connect.Request[orreryv1.FieldAddToClusterRequest],
) (*connect.Response[orreryv1.FieldAddToClusterResponse], error) {
	return nil, magnumUnimplemented("Field.AddToCluster", magnumFieldServeEpic)
}

// Draft answers unimplemented, naming magnum-words.
func (fieldStub) Draft(
	context.Context,
	*connect.Request[orreryv1.FieldDraftRequest],
) (*connect.Response[orreryv1.FieldDraftResponse], error) {
	return nil, magnumUnimplemented("Field.Draft", magnumWordsEpic)
}

// CreateDesign answers unimplemented, naming magnum-field-serve.
func (fieldStub) CreateDesign(
	context.Context,
	*connect.Request[orreryv1.FieldCreateDesignRequest],
) (*connect.Response[orreryv1.FieldCreateDesignResponse], error) {
	return nil, magnumUnimplemented("Field.CreateDesign", magnumFieldServeEpic)
}

// PutAway answers unimplemented, naming magnum-field-serve.
func (fieldStub) PutAway(
	context.Context,
	*connect.Request[orreryv1.FieldPutAwayRequest],
) (*connect.Response[orreryv1.FieldPutAwayResponse], error) {
	return nil, magnumUnimplemented("Field.PutAway", magnumFieldServeEpic)
}

// BringBack answers unimplemented, naming magnum-field-serve.
func (fieldStub) BringBack(
	context.Context,
	*connect.Request[orreryv1.FieldBringBackRequest],
) (*connect.Response[orreryv1.FieldBringBackResponse], error) {
	return nil, magnumUnimplemented("Field.BringBack", magnumFieldServeEpic)
}

// ReorganizeList answers unimplemented, naming magnum-words.
func (fieldStub) ReorganizeList(
	context.Context,
	*connect.Request[orreryv1.FieldReorganizeListRequest],
) (*connect.Response[orreryv1.FieldReorganizeListResponse], error) {
	return nil, magnumUnimplemented("Field.ReorganizeList", magnumWordsEpic)
}

// ReorganizeAccept answers unimplemented, naming magnum-words.
func (fieldStub) ReorganizeAccept(
	context.Context,
	*connect.Request[orreryv1.FieldReorganizeAcceptRequest],
) (*connect.Response[orreryv1.FieldReorganizeAcceptResponse], error) {
	return nil, magnumUnimplemented("Field.ReorganizeAccept", magnumWordsEpic)
}

// ReorganizeSkip answers unimplemented, naming magnum-words.
func (fieldStub) ReorganizeSkip(
	context.Context,
	*connect.Request[orreryv1.FieldReorganizeSkipRequest],
) (*connect.Response[orreryv1.FieldReorganizeSkipResponse], error) {
	return nil, magnumUnimplemented("Field.ReorganizeSkip", magnumWordsEpic)
}

// Undo answers unimplemented, naming magnum-field-serve.
func (fieldStub) Undo(
	context.Context,
	*connect.Request[orreryv1.FieldUndoRequest],
) (*connect.Response[orreryv1.FieldUndoResponse], error) {
	return nil, magnumUnimplemented("Field.Undo", magnumFieldServeEpic)
}

// registerMagnumStubs mounts the Projects service and the Field service on mux, each answering every call unimplemented
// as magnumUnimplemented does, and returns their paths. Each reads at most maxControlBody bytes, as the other services
// do.
func registerMagnumStubs(mux *http.ServeMux, opts ...connect.HandlerOption) (string, string) {
	options := append([]connect.HandlerOption{connect.WithReadMaxBytes(maxControlBody)}, opts...)
	projectsPath, projects := orreryv1connect.NewProjectsHandler(projectsStub{}, options...)
	mux.Handle(projectsPath, projects)
	fieldPath, field := orreryv1connect.NewFieldHandler(fieldStub{}, options...)
	mux.Handle(fieldPath, field)
	return projectsPath, fieldPath
}
