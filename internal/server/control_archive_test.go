package server_test

import (
	"context"
	"errors"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
)

// archiveCalls returns Archive and Unarchive of the list row kind and id, each with the engine request it forwards.
func archiveCalls(kind, id string) []controlCall {
	return []controlCall{
		{
			name: "Archive",
			call: func(ctx context.Context, c orreryv1connect.ControlClient) (proto.Message, error) {
				return replyOf(c.Archive(ctx, connect.NewRequest(&orreryv1.ArchiveRequest{Kind: kind, Id: id})))
			},
			engine: &enginev1.ArchiveRowRequest{Kind: kind, Id: id},
			reply:  &orreryv1.ArchiveResponse{},
		},
		{
			name: "Unarchive",
			call: func(ctx context.Context, c orreryv1connect.ControlClient) (proto.Message, error) {
				return replyOf(c.Unarchive(ctx, connect.NewRequest(&orreryv1.UnarchiveRequest{Kind: kind, Id: id})))
			},
			engine: &enginev1.UnarchiveRowRequest{Kind: kind, Id: id},
			reply:  &orreryv1.UnarchiveResponse{},
		},
	}
}

// TestControlArchiveForwardsKindAndIDUnchanged archives and unarchives a pane's row and a headless session's row. The
// engine receives each kind and id as the client sent them.
func TestControlArchiveForwardsKindAndIDUnchanged(t *testing.T) {
	t.Parallel()
	for _, row := range []struct{ kind, id string }{
		{"session", "synthetic-pane-row"},
		{"headless", synthSessionID},
	} {
		for _, tc := range archiveCalls(row.kind, row.id) {
			t.Run(tc.name+" "+row.kind, func(t *testing.T) {
				t.Parallel()
				fake := &fakeEngine{}
				control := controlClient(t, newControlHandler(t, newFakeOrreryd(t, fake), 0))

				got, err := tc.call(t.Context(), control)
				if err != nil {
					t.Fatalf("%s: %v", tc.name, err)
				}
				if !proto.Equal(got, tc.reply) {
					t.Fatalf("%s response = %v, want %v", tc.name, got, tc.reply)
				}
				if calls := fake.recorded(); len(calls) != 1 || !proto.Equal(calls[0], tc.engine) {
					t.Fatalf("%s forwarded %v, want one request %v", tc.name, calls, tc.engine)
				}
			})
		}
	}
}

// TestControlArchivePassesRefusal makes the engine refuse the row. Control answers with the same code and the engine's
// message.
func TestControlArchivePassesRefusal(t *testing.T) {
	t.Parallel()
	for _, tc := range archiveCalls("headless", synthSessionID) {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			refusal := connect.NewError(connect.CodeFailedPrecondition, errors.New("synthetic row still working"))
			control := controlClient(t, newControlHandler(t, newFakeOrreryd(t, &fakeEngine{err: refusal}), 0))

			_, err := tc.call(t.Context(), control)
			assertConnectError(t, err, connect.CodeFailedPrecondition, "synthetic row still working")
		})
	}
}
