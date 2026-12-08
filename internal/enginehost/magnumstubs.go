package enginehost

import (
	"context"
	"fmt"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
)

// The stage 2 epics that will implement the Magnum calls the stubs below answer. Each name is the epic's contract name
// as the contracts give it today.
const (
	// magnumDraftingEpic implements the Drafting calls except Capture and Settle.
	magnumDraftingEpic = "magnum-contract-stage"

	// magnumCaptureEpic implements the design-time capture, the Drafting Capture call.
	magnumCaptureEpic = "magnum-capture-verify"

	// magnumStrayEpic implements the Strays Settle call.
	magnumStrayEpic = "magnum-diff-judge"
)

// magnumUnimplemented is the refusal a Magnum call gets until the stage 2 epic that implements it lands. It names the
// call and that epic.
func magnumUnimplemented(call, epic string) error {
	return refuseEpic(connect.CodeUnimplemented,
		fmt.Sprintf("%s is not implemented yet: stage 2 epic %s implements it", call, epic))
}

// draftingStub answers every Drafting call unimplemented, each naming the stage 2 epic that implements it.
type draftingStub struct{}

// PutSheet answers unimplemented.
func (draftingStub) PutSheet(
	context.Context,
	*connect.Request[v1.PutSheetRequest],
) (*connect.Response[v1.PutSheetResponse], error) {
	return nil, magnumUnimplemented("Drafting.PutSheet", magnumDraftingEpic)
}

// PutRevision answers unimplemented.
func (draftingStub) PutRevision(
	context.Context,
	*connect.Request[v1.PutRevisionRequest],
) (*connect.Response[v1.PutRevisionResponse], error) {
	return nil, magnumUnimplemented("Drafting.PutRevision", magnumDraftingEpic)
}

// Pin answers unimplemented.
func (draftingStub) Pin(
	context.Context,
	*connect.Request[v1.PinRequest],
) (*connect.Response[v1.PinResponse], error) {
	return nil, magnumUnimplemented("Drafting.Pin", magnumDraftingEpic)
}

// MarkWontBuild answers unimplemented.
func (draftingStub) MarkWontBuild(
	context.Context,
	*connect.Request[v1.MarkWontBuildRequest],
) (*connect.Response[v1.MarkWontBuildResponse], error) {
	return nil, magnumUnimplemented("Drafting.MarkWontBuild", magnumDraftingEpic)
}

// Capture answers unimplemented.
func (draftingStub) Capture(
	context.Context,
	*connect.Request[v1.CaptureRequest],
) (*connect.Response[v1.CaptureResponse], error) {
	return nil, magnumUnimplemented("Drafting.Capture", magnumCaptureEpic)
}

// Picture answers unimplemented.
func (draftingStub) Picture(
	context.Context,
	*connect.Request[v1.PictureRequest],
) (*connect.Response[v1.PictureResponse], error) {
	return nil, magnumUnimplemented("Drafting.Picture", magnumDraftingEpic)
}

// JudgeReadability answers unimplemented.
func (draftingStub) JudgeReadability(
	context.Context,
	*connect.Request[v1.JudgeReadabilityRequest],
) (*connect.Response[v1.JudgeReadabilityResponse], error) {
	return nil, magnumUnimplemented("Drafting.JudgeReadability", magnumDraftingEpic)
}

// straysStub answers every Strays call unimplemented, each naming the stage 2 epic that implements it.
type straysStub struct{}

// Settle answers unimplemented.
func (straysStub) Settle(
	context.Context,
	*connect.Request[v1.SettleRequest],
) (*connect.Response[v1.SettleResponse], error) {
	return nil, magnumUnimplemented("Strays.Settle", magnumStrayEpic)
}

// Compile-time checks that the stubs answer the handler interfaces the engine registers.
var (
	_ enginev1connect.DraftingHandler = draftingStub{}
	_ enginev1connect.StraysHandler   = straysStub{}
)
