package magnumfixtures

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/dynamicpb"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/push"
	"github.com/joshsymonds/orrery/internal/server"
	"github.com/joshsymonds/orrery/internal/tmuxctl"
)

// everydayProject is the project the Field calls name. The fixture server answers it whichever project it names.
const everydayProject = "orrery"

// fixtureLogin is the one login the live serve admits in TestMagnumFixturesLiveServeUnimplemented, and fixtureClient is
// the client header each of its calls carries.
const (
	fixtureLogin  = "user@example.test"
	fixtureClient = "synthetic-client"
)

// fakeNow is the fake clock the live serve is built with. No test here reads the wall clock.
func fakeNow() time.Time {
	return time.Date(2027, time.January, 15, 9, 0, 0, 0, time.UTC)
}

// liveEpics names the stage 2 epic that fills in each new call, by procedure, as the live serve answers it unimplemented.
//
//nolint:gochecknoglobals // a read-only table of the stage 2 epics, read by the live serve test
var liveEpics = map[string]string{
	orreryv1connect.ProjectsListProcedure:           "magnum-field-serve",
	orreryv1connect.FieldGetProcedure:               "magnum-field-serve",
	orreryv1connect.FieldWatchProcedure:             "magnum-pulse",
	orreryv1connect.FieldSinceProcedure:             "magnum-pulse",
	orreryv1connect.FieldLookedProcedure:            "magnum-pulse",
	orreryv1connect.FieldMoveProcedure:              "magnum-field-serve",
	orreryv1connect.FieldMoveClusterProcedure:       "magnum-field-serve",
	orreryv1connect.FieldTieProcedure:               "magnum-field-serve",
	orreryv1connect.FieldUntieProcedure:             "magnum-field-serve",
	orreryv1connect.FieldRenameProcedure:            "magnum-field-serve",
	orreryv1connect.FieldHandBackTitleProcedure:     "magnum-field-serve",
	orreryv1connect.FieldNameClusterProcedure:       "magnum-field-serve",
	orreryv1connect.FieldRecolourClusterProcedure:   "magnum-field-serve",
	orreryv1connect.FieldAddToClusterProcedure:      "magnum-field-serve",
	orreryv1connect.FieldDraftProcedure:             "magnum-words",
	orreryv1connect.FieldCreateDesignProcedure:      "magnum-field-serve",
	orreryv1connect.FieldPutAwayProcedure:           "magnum-field-serve",
	orreryv1connect.FieldBringBackProcedure:         "magnum-field-serve",
	orreryv1connect.FieldReorganizeListProcedure:    "magnum-words",
	orreryv1connect.FieldReorganizeAcceptProcedure:  "magnum-words",
	orreryv1connect.FieldReorganizeSkipProcedure:    "magnum-words",
	orreryv1connect.FieldUndoProcedure:              "magnum-field-serve",
	orreryv1connect.BlueprintsGetProcedure:          "magnum-diff-judge",
	orreryv1connect.BlueprintsLanguageProcedure:     "magnum-contract-stage",
	orreryv1connect.BlueprintsPictureProcedure:      "magnum-diff-judge",
	orreryv1connect.BlueprintsCommentProcedure:      "magnum-contract-stage",
	orreryv1connect.BlueprintsResolveStrayProcedure: "magnum-diff-judge",
	orreryv1connect.BlueprintsOfferProcedure:        "magnum-contract-stage",
	orreryv1connect.UsageFieldTotalsProcedure:       "magnum-server",
}

// newRPCs enumerates the new calls from the generated service descriptors: every call of Projects, Field and Blueprints,
// and the calls Designs.Begin and Usage.FieldTotals. A call added to one of those services later is enumerated too.
func newRPCs(t *testing.T) []protoreflect.MethodDescriptor {
	t.Helper()
	var methods []protoreflect.MethodDescriptor
	for _, name := range []protoreflect.FullName{"orrery.v1.Projects", "orrery.v1.Field", "orrery.v1.Blueprints"} {
		svc := findService(t, name)
		for i := range svc.Methods().Len() {
			methods = append(methods, svc.Methods().Get(i))
		}
	}
	for _, call := range []struct {
		service protoreflect.FullName
		method  protoreflect.Name
	}{
		{"orrery.v1.Designs", "Begin"},
		{"orrery.v1.Usage", "FieldTotals"},
	} {
		method := findService(t, call.service).Methods().ByName(call.method)
		if method == nil {
			t.Fatalf("%s has no %s", call.service, call.method)
		}
		methods = append(methods, method)
	}
	return methods
}

// findService returns the service named name from the generated descriptors.
func findService(t *testing.T, name protoreflect.FullName) protoreflect.ServiceDescriptor {
	t.Helper()
	desc, err := protoregistry.GlobalFiles.FindDescriptorByName(name)
	if err != nil {
		t.Fatalf("find %s: %v", name, err)
	}
	svc, ok := desc.(protoreflect.ServiceDescriptor)
	if !ok {
		t.Fatalf("%s is a %T, not a service", name, desc)
	}
	return svc
}

// procedureOf returns the path a call is served at, as the generated procedure constants have it.
func procedureOf(method protoreflect.MethodDescriptor) string {
	return "/" + string(method.Parent().FullName()) + "/" + string(method.Name())
}

// callName returns a call as its subtest names it, such as Field.Move.
func callName(method protoreflect.MethodDescriptor) string {
	return string(method.Parent().Name()) + "." + string(method.Name())
}

// fixtureFor returns the messages of a fixture file, decoded from its manifest entry.
func fixtureFor(t *testing.T, file string) []proto.Message {
	t.Helper()
	entries, err := Manifest(Root)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.File == file {
			msgs, err := Decode(Root, e)
			if err != nil {
				t.Fatal(err)
			}
			return msgs
		}
	}
	t.Fatalf("the manifest names no %s", file)
	return nil
}

// callEmpty calls method at base with an empty request, as a dynamic message, and returns what it answers with: the one
// response of a unary call, or each message of a stream in order. A call that answers with an error returns that error.
func callEmpty(
	ctx context.Context,
	httpClient connect.HTTPClient,
	base string,
	method protoreflect.MethodDescriptor,
) ([]proto.Message, error) {
	client := connect.NewClient[dynamicpb.Message, dynamicpb.Message](
		httpClient,
		base+procedureOf(method),
		connect.WithResponseInitializer(func(_ connect.Spec, msg any) error {
			dst, ok := msg.(*dynamicpb.Message)
			if !ok {
				return fmt.Errorf("a response is a %T, not a dynamic message", msg)
			}
			*dst = *dynamicpb.NewMessage(method.Output())
			return nil
		}),
	)
	req := connect.NewRequest(dynamicpb.NewMessage(method.Input()))
	if method.IsStreamingServer() {
		stream, err := client.CallServerStream(ctx, req)
		if err != nil {
			return nil, err
		}
		var msgs []proto.Message
		for stream.Receive() {
			msgs = append(msgs, stream.Msg())
		}
		if err := errors.Join(stream.Err(), stream.Close()); err != nil {
			return nil, err
		}
		return msgs, nil
	}
	resp, err := client.CallUnary(ctx, req)
	if err != nil {
		return nil, err
	}
	return []proto.Message{resp.Msg}, nil
}

// assertSameMessages fails unless got and want hold equal messages in the same order.
func assertSameMessages(t *testing.T, got, want []proto.Message) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %d messages, want %d", len(got), len(want))
	}
	for i := range got {
		if !proto.Equal(got[i], want[i]) {
			t.Fatalf("message %d = %v, want %v", i, got[i], want[i])
		}
	}
}

// seqOf returns the sequence number of a streamed Field.Watch event.
func seqOf(t *testing.T, msg proto.Message) int64 {
	t.Helper()
	event, ok := msg.(*orreryv1.FieldWatchResponse)
	if !ok {
		t.Fatalf("%T is not a FieldWatchResponse", msg)
	}
	return event.GetEvent().GetSeq()
}

// eventsAfter returns the events whose sequence number is after seq, in order.
func eventsAfter(t *testing.T, events []proto.Message, seq int64) []proto.Message {
	t.Helper()
	var out []proto.Message
	for _, e := range events {
		if seqOf(t, e) > seq {
			out = append(out, e)
		}
	}
	return out
}

// watchFrom reads the events Field.Watch streams after seq, until the stream ends.
func watchFrom(t *testing.T, field orreryv1connect.FieldClient, after int64) []proto.Message {
	t.Helper()
	stream, err := field.Watch(t.Context(), connect.NewRequest(&orreryv1.FieldWatchRequest{
		Project:  everydayProject,
		AfterSeq: after,
	}))
	if err != nil {
		t.Fatalf("Watch after seq %d: %v", after, err)
	}
	var got []proto.Message
	for stream.Receive() {
		got = append(got, stream.Msg())
	}
	if err := errors.Join(stream.Err(), stream.Close()); err != nil {
		t.Fatalf("Watch after seq %d ended with %v", after, err)
	}
	return got
}

// TestMagnumFixturesServerAnswersEveryCall calls every new Magnum call over the wire, and checks that each answers with the
// fixture it names. It has a subtest for each call, enumerated from the generated service descriptors, so a call added to
// those services later that the server does not answer fails here.
func TestMagnumFixturesServerAnswersEveryCall(t *testing.T) {
	srv, err := NewServer(Root)
	if err != nil {
		t.Fatal(err)
	}
	fixtures := httptest.NewServer(srv.Handler())
	t.Cleanup(fixtures.Close)

	for _, method := range newRPCs(t) {
		t.Run(callName(method), func(t *testing.T) {
			procedure := procedureOf(method)
			file, ok := answers[procedure]
			if !ok {
				t.Fatalf("no fixture answers %s", procedure)
			}
			got, err := callEmpty(t.Context(), http.DefaultClient, fixtures.URL, method)
			if err != nil {
				t.Fatalf("%s: %v", procedure, err)
			}
			assertSameMessages(t, got, fixtureFor(t, file))
			t.Logf("%s answers from %s with %d message(s)", procedure, file, len(got))
		})
	}
}

// TestMagnumFixturesServerWatchResumes checks that Field.Watch streams the fixture events in sequence, and that a stream
// started after a sequence number sends the events after it: none repeated and none missed, also across a reconnect.
func TestMagnumFixturesServerWatchResumes(t *testing.T) {
	srv, err := NewServer(Root)
	if err != nil {
		t.Fatal(err)
	}
	fixtures := httptest.NewServer(srv.Handler())
	t.Cleanup(fixtures.Close)
	field := orreryv1connect.NewFieldClient(http.DefaultClient, fixtures.URL)

	events := fixtureFor(t, watchFile)
	if len(events) == 0 {
		t.Fatalf("%s holds no events", watchFile)
	}
	last := seqOf(t, events[len(events)-1])

	t.Run("a stream from the start sends every event in order", func(t *testing.T) {
		assertSameMessages(t, watchFrom(t, field, 0), events)
	})
	for after := range last + 1 {
		t.Run(fmt.Sprintf("after seq %d sends the events after it", after), func(t *testing.T) {
			assertSameMessages(t, watchFrom(t, field, after), eventsAfter(t, events, after))
		})
	}
	t.Run("a reconnect after the last seq seen repeats and misses none", func(t *testing.T) {
		stream, err := field.Watch(t.Context(), connect.NewRequest(&orreryv1.FieldWatchRequest{
			Project: everydayProject,
		}))
		if err != nil {
			t.Fatalf("Watch: %v", err)
		}
		var seen []proto.Message
		for len(seen) < 2 && stream.Receive() {
			seen = append(seen, stream.Msg())
		}
		if len(seen) != 2 {
			t.Fatalf("read %d events before the reconnect, want 2: %v", len(seen), stream.Err())
		}
		if err := stream.Close(); err != nil {
			t.Fatalf("close the first stream: %v", err)
		}
		resumed := watchFrom(t, field, seqOf(t, seen[len(seen)-1]))
		assertSameMessages(t, append(seen, resumed...), events)
	})
}

// assertUnimplemented fails unless err is a Connect error with code unimplemented whose message names epic.
func assertUnimplemented(t *testing.T, err error, epic string) {
	t.Helper()
	var connectErr *connect.Error
	if !errors.As(err, &connectErr) {
		t.Fatalf("error %v is not a Connect error; want unimplemented naming %s", err, epic)
	}
	if connectErr.Code() != connect.CodeUnimplemented {
		t.Fatalf("code %v, want %v", connectErr.Code(), connect.CodeUnimplemented)
	}
	if !strings.Contains(connectErr.Message(), epic) {
		t.Fatalf("message %q does not name stage 2 epic %q", connectErr.Message(), epic)
	}
	t.Logf("answered %v: %s", connectErr.Code(), connectErr.Message())
}

// guardedTransport sends each request as the one login the live serve admits, from an orrery client.
type guardedTransport struct {
	base http.RoundTripper
}

// RoundTrip adds the login and client headers the live serve's guard requires to the request, and sends it on.
func (g guardedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.Header.Set(server.HeaderLogin, fixtureLogin)
	clone.Header.Set(server.HeaderClient, fixtureClient)
	return g.base.RoundTrip(clone)
}

// TestMagnumFixturesLiveServeUnimplemented builds serve as internal/server's tests do, with a fake clock, and checks that
// each stub names its stage 2 epic and Begin requires delivery. The fixture server is not mounted there.
func TestMagnumFixturesLiveServeUnimplemented(t *testing.T) {
	tmux, err := tmuxctl.New(tmuxctl.Server{Name: "orrery-magnum-fixtures"})
	if err != nil {
		t.Fatal(err)
	}
	store, err := push.NewStore(filepath.Join(t.TempDir(), "push.json"), []string{"push.example.test"})
	if err != nil {
		t.Fatal(err)
	}
	handler, err := server.New(server.Config{
		Logins: []string{fixtureLogin},
		Tmux:   tmux,
		Push:   store,
		Now:    fakeNow,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	live := httptest.NewServer(handler)
	t.Cleanup(live.Close)
	httpClient := &http.Client{Transport: guardedTransport{base: http.DefaultTransport}}

	for _, method := range newRPCs(t) {
		t.Run(callName(method), func(t *testing.T) {
			procedure := procedureOf(method)
			_, err := callEmpty(t.Context(), httpClient, live.URL, method)
			if procedure == orreryv1connect.DesignsBeginProcedure {
				var refusal *connect.Error
				if !errors.As(err, &refusal) || refusal.Code() != connect.CodeUnavailable ||
					refusal.Message() != "delivery service unavailable" {
					t.Fatalf("Begin: %v, want unavailable naming the missing delivery service", err)
				}
				return
			}
			epic, ok := liveEpics[procedure]
			if !ok {
				t.Fatalf("no stage 2 epic is named for %s", procedure)
			}
			assertUnimplemented(t, err, epic)
		})
	}
}
