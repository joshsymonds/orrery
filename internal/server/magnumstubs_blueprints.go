package server

import (
	"context"
	"net/http"

	"connectrpc.com/connect"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
)

// The stage 2 epics that fill in the calls serve answers unimplemented until they land, by the name of each epic's
// contract. A call answers unimplemented naming the epic that owns it.
const (
	// magnumDiffJudgeEpic fills in Blueprints.Get, Blueprints.Picture and Blueprints.ResolveStray.
	magnumDiffJudgeEpic = "magnum-diff-judge"
	// magnumContractStageEpic fills in Blueprints.Language, Blueprints.Comment, Blueprints.Offer and Designs.Begin.
	magnumContractStageEpic = "magnum-contract-stage"
	// magnumServerEpic fills in Usage.FieldTotals.
	magnumServerEpic = "magnum-server"
)

// magnumUnfilled is the error serve answers a call it has not built yet: connect.CodeUnimplemented, naming the call and
// the stage 2 epic that fills it in.
func magnumUnfilled(call, epic string) error {
	return listError(connect.CodeUnimplemented, call+" is filled in by "+epic)
}

// blueprintsStubs answers each call of orrery.v1.Blueprints unimplemented, naming the stage 2 epic that fills it in.
type blueprintsStubs struct{}

// Get answers unimplemented until magnum-diff-judge fills it in.
func (blueprintsStubs) Get(
	_ context.Context,
	_ *connect.Request[orreryv1.BlueprintsGetRequest],
) (*connect.Response[orreryv1.BlueprintsGetResponse], error) {
	return nil, magnumUnfilled("Blueprints.Get", magnumDiffJudgeEpic)
}

// Language answers unimplemented until magnum-contract-stage fills it in.
func (blueprintsStubs) Language(
	_ context.Context,
	_ *connect.Request[orreryv1.BlueprintsLanguageRequest],
) (*connect.Response[orreryv1.BlueprintsLanguageResponse], error) {
	return nil, magnumUnfilled("Blueprints.Language", magnumContractStageEpic)
}

// Picture answers unimplemented until magnum-diff-judge fills it in.
func (blueprintsStubs) Picture(
	_ context.Context,
	_ *connect.Request[orreryv1.BlueprintsPictureRequest],
) (*connect.Response[orreryv1.BlueprintsPictureResponse], error) {
	return nil, magnumUnfilled("Blueprints.Picture", magnumDiffJudgeEpic)
}

// Comment answers unimplemented until magnum-contract-stage fills it in.
func (blueprintsStubs) Comment(
	_ context.Context,
	_ *connect.Request[orreryv1.BlueprintsCommentRequest],
) (*connect.Response[orreryv1.BlueprintsCommentResponse], error) {
	return nil, magnumUnfilled("Blueprints.Comment", magnumContractStageEpic)
}

// ResolveStray answers unimplemented until magnum-diff-judge fills it in.
func (blueprintsStubs) ResolveStray(
	_ context.Context,
	_ *connect.Request[orreryv1.BlueprintsResolveStrayRequest],
) (*connect.Response[orreryv1.BlueprintsResolveStrayResponse], error) {
	return nil, magnumUnfilled("Blueprints.ResolveStray", magnumDiffJudgeEpic)
}

// Offer answers unimplemented until magnum-contract-stage fills it in.
func (blueprintsStubs) Offer(
	_ context.Context,
	_ *connect.Request[orreryv1.BlueprintsOfferRequest],
) (*connect.Response[orreryv1.BlueprintsOfferResponse], error) {
	return nil, magnumUnfilled("Blueprints.Offer", magnumContractStageEpic)
}

// registerBlueprintsStubs mounts the Blueprints service on mux, every call of which answers unimplemented, and returns
// the service's path.
func registerBlueprintsStubs(mux *http.ServeMux, opts ...connect.HandlerOption) string {
	path, handler := orreryv1connect.NewBlueprintsHandler(blueprintsStubs{}, opts...)
	mux.Handle(path, handler)
	return path
}
