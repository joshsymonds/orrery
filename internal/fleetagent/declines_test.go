package fleetagent_test

import (
	"context"
	"log/slog"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleetagent"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// newerKindField is the field number of a kind that a newer controller added to Work's kind oneof. This build has no
// message for it, so a Work that sets it arrives with the field kept as an unknown field, and its kind reads as unset.
const newerKindField protowire.Number = 1000

// unknownKindWork is a Work of id whose kind this build does not know: the Work sets newerKindField, which this build
// keeps as an unknown field.
func unknownKindWork(id string) *fleetv1.Work {
	work := &fleetv1.Work{Id: id}
	unknown := protowire.AppendTag(nil, newerKindField, protowire.BytesType)
	unknown = protowire.AppendBytes(unknown, []byte("a kind this build does not know"))
	work.ProtoReflect().SetUnknown(unknown)
	return work
}

// folderWorkWithID is the check_folder Work of folderWork, under the id given.
func folderWorkWithID(id string) *fleetv1.Work {
	work := folderWork()
	work.Id = id
	return work
}

// answersOnOneStream runs Take over a new state directory against a fake controller that delivers works on one stream,
// and held open. It returns the Results of the first n reports the host sends. It fails the test when the host closes
// that stream before it has sent n answers, which is when the host ends its stream, or when Take ends.
func answersOnOneStream(t *testing.T, n int, works ...*fleetv1.Work) []*fleetv1.Result {
	t.Helper()
	ended := make(chan struct{})
	server := &takeServer{streams: make(chan takeStream, 1), reports: make(chan *fleetv1.ReportRequest, 16)}
	server.streams <- takeStream{works: works, hold: true, ended: ended}
	cfg := fleetagent.Config{
		Host:     testHost,
		Fleet:    newTakeClient(t, server),
		Build:    testBuild,
		StateDir: t.TempDir(),
		Clock:    newFakeClock(),
		Logger:   slog.New(slog.DiscardHandler),
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- fleetagent.Take(ctx, cfg) }()
	results := make([]*fleetv1.Result, 0, n)
	for len(results) < n {
		select {
		case req := <-server.reports:
			results = append(results, req.GetResult())
		case <-ended:
			t.Fatalf("the host closed its stream after %d answers, want it kept open", len(results))
		case err := <-done:
			t.Fatalf("Take ended after %d answers: %v", len(results), err)
		}
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Take: %v", err)
	}
	return results
}

// TestAgentDeclinesUnreadableWork checks that a Work the agent cannot read is answered with a failed Result whose
// detail names the Work's id and the agent's build, and that the host keeps its stream: the Work that the stream
// delivers after it is answered on the same stream, in either order when that Work is a folder check.
func TestAgentDeclinesUnreadableWork(t *testing.T) {
	t.Parallel()
	t.Run("unknown_kind", func(t *testing.T) {
		t.Parallel()
		results := answersOnOneStream(t, 2, unknownKindWork("9"), folderWork())
		// A folder check passes ordered work, so its answer can arrive first.
		declined, folder := results[0], results[1]
		if declined.GetId() == folderID {
			declined, folder = folder, declined
		}
		checkDeclined(t, declined, "9")
		if !proto.Equal(folder, folderResult(t)) {
			t.Errorf("answer beside the declined work = %v, want the Result of work %s", folder, folderID)
		}
	})
	t.Run("unparsed_id", func(t *testing.T) {
		t.Parallel()
		results := answersOnOneStream(t, 2, folderWorkWithID("h7"), folderWork())
		checkDeclined(t, results[0], "h7")
		if !proto.Equal(results[1], folderResult(t)) {
			t.Errorf("answer after the declined work = %v, want the Result of work %s", results[1], folderID)
		}
	})
}

// checkDeclined checks that got is a failed Result of the work id, whose detail names that id and the agent's build.
func checkDeclined(t *testing.T, got *fleetv1.Result, id string) {
	t.Helper()
	if got.GetId() != id || got.GetOk() || got.GetBuild() != testBuild ||
		!strings.Contains(got.GetDetail(), "work "+id) || !strings.Contains(got.GetDetail(), testBuild) {
		t.Errorf("answer = %v, want a failed Result of work %s whose detail names the id and build %s",
			got, id, testBuild)
	}
}
