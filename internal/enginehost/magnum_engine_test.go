package enginehost

import (
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// wantUnimplemented fails unless err is an unimplemented refusal that names epic, and logs the refusal.
func wantUnimplemented(t *testing.T, err error, epic string) {
	t.Helper()
	if code := connect.CodeOf(err); code != connect.CodeUnimplemented {
		t.Fatalf("code = %v (err %v), want %v", code, err, connect.CodeUnimplemented)
	}
	if !strings.Contains(err.Error(), epic) {
		t.Fatalf("refusal %q does not name the epic %q", err, epic)
	}
	t.Logf("%v", err)
}

// roundTripMessage fails unless in survives a protobuf binary round trip and a protojson round trip, each read back
// into a message of in's type.
func roundTripMessage(t *testing.T, in proto.Message) {
	t.Helper()
	wire, err := proto.Marshal(in)
	if err != nil {
		t.Fatalf("proto.Marshal: %v", err)
	}
	fromWire := in.ProtoReflect().New().Interface()
	if err := proto.Unmarshal(wire, fromWire); err != nil {
		t.Fatalf("proto.Unmarshal: %v", err)
	}
	if !proto.Equal(in, fromWire) {
		t.Fatalf("protobuf round trip changed the message:\n got %v\nwant %v", fromWire, in)
	}
	text, err := protojson.Marshal(in)
	if err != nil {
		t.Fatalf("protojson.Marshal: %v", err)
	}
	fromJSON := in.ProtoReflect().New().Interface()
	if err := protojson.Unmarshal(text, fromJSON); err != nil {
		t.Fatalf("protojson.Unmarshal: %v", err)
	}
	if !proto.Equal(in, fromJSON) {
		t.Fatalf("protojson round trip changed the message:\n got %v\nwant %v", fromJSON, in)
	}
}

// magnumEngineServer serves the engine's handlers over httptest, as the engine's mux registers them, and returns the
// server. It closes at cleanup.
func magnumEngineServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(NewHandler(ServeConfig{}))
	t.Cleanup(srv.Close)
	return srv
}

// TestMagnumEngineDrafting checks that each drafting call is registered on the engine and answers unimplemented,
// naming the stage 2 epic that implements it, on invented sheets and revisions.
func TestMagnumEngineDrafting(t *testing.T) {
	t.Parallel()
	srv := magnumEngineServer(t)
	client := enginev1connect.NewDraftingClient(srv.Client(), srv.URL)
	ctx := t.Context()
	const design = "invented-design"
	sheet := &orreryv1.Sheet{Id: "invented-sheet", Kind: "web", Name: "invented page", Captured: true}
	region := &orreryv1.Region{
		Key:         "invented-region",
		Text:        "invented words",
		Disposition: orreryv1.RegionDisposition_REGION_DISPOSITION_STAYS,
	}
	pin := &orreryv1.BlueprintPin{
		Number: 1,
		Sheet:  "invented-sheet",
		Region: "invented-region",
		Words:  "invented words",
	}
	calls := []struct {
		name string
		epic string
		call func() error
	}{
		{"PutSheet", magnumDraftingEpic, func() error {
			_, err := client.PutSheet(ctx, connect.NewRequest(&v1.PutSheetRequest{Design: design, Sheet: sheet}))
			return err
		}},
		{"PutRevision", magnumDraftingEpic, func() error {
			_, err := client.PutRevision(ctx, connect.NewRequest(&v1.PutRevisionRequest{
				Design:   design,
				Sheet:    "invented-sheet",
				Revision: &orreryv1.Revision{Number: 1, Sentence: "invented sentence"},
				Regions:  []*orreryv1.Region{region},
			}))
			return err
		}},
		{"Pin", magnumDraftingEpic, func() error {
			_, err := client.Pin(ctx, connect.NewRequest(&v1.PinRequest{Design: design, Pin: pin}))
			return err
		}},
		{"MarkWontBuild", magnumDraftingEpic, func() error {
			_, err := client.MarkWontBuild(ctx, connect.NewRequest(&v1.MarkWontBuildRequest{
				Design: design,
				Sheet:  "invented-sheet",
				Region: &orreryv1.Region{
					Key:          "invented-region",
					Disposition:  orreryv1.RegionDisposition_REGION_DISPOSITION_WONT_BUILD,
					WontBuildWhy: "invented reason",
					Unchecked:    true,
				},
			}))
			return err
		}},
		{"Capture", magnumCaptureEpic, func() error {
			_, err := client.Capture(ctx, connect.NewRequest(&v1.CaptureRequest{
				Design: design,
				Commit: "0123456789abcdef",
				Kinds:  []string{"invented-kind"},
			}))
			return err
		}},
		{"Picture", magnumDraftingEpic, func() error {
			_, err := client.Picture(ctx, connect.NewRequest(&v1.PictureRequest{
				Design: design, Sheet: "invented-sheet", Revision: 1,
			}))
			return err
		}},
		{"JudgeReadability", magnumDraftingEpic, func() error {
			_, err := client.JudgeReadability(ctx, connect.NewRequest(&v1.JudgeReadabilityRequest{
				Design: design, Sheet: "invented-sheet", Revision: 1,
			}))
			return err
		}},
	}
	for _, c := range calls {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			wantUnimplemented(t, c.call(), c.epic)
		})
	}
}

// TestMagnumEngineStrays checks that the Strays Settle call is registered on the engine and answers unimplemented,
// naming the stage 2 epic that implements it, for each of its two answers.
func TestMagnumEngineStrays(t *testing.T) {
	t.Parallel()
	srv := magnumEngineServer(t)
	client := enginev1connect.NewStraysClient(srv.Client(), srv.URL)
	stray := &orreryv1.Stray{What: "invented region moved outside the contract", Epic: "invented-epic"}
	for _, answer := range []v1.StrayAnswer{
		v1.StrayAnswer_STRAY_ANSWER_HAND_TO_PLANNER,
		v1.StrayAnswer_STRAY_ANSWER_KEEP_AS_SIDE_EFFECT,
	} {
		t.Run(answer.String(), func(t *testing.T) {
			t.Parallel()
			_, err := client.Settle(t.Context(), connect.NewRequest(&v1.SettleRequest{
				Design: "invented-design",
				Stray:  stray,
				Answer: answer,
			}))
			wantUnimplemented(t, err, magnumStrayEpic)
		})
	}
}

// magnumFieldEvent is one FieldEvent of a kind, with the kind's name in the payload oneof.
type magnumFieldEvent struct {
	kind  string
	event *orreryv1.FieldEvent
}

// magnumFieldEvents returns one FieldEvent of each payload kind, with invented data.
func magnumFieldEvents() []magnumFieldEvent {
	const epic, design = "invented-epic", "invented-design"
	at := int64(1800000000)
	return []magnumFieldEvent{
		{"step_moved", &orreryv1.FieldEvent{Seq: 1, Time: at, Payload: &orreryv1.FieldEvent_StepMoved{
			StepMoved: &orreryv1.StepMoved{Epic: epic, Step: "invented step"},
		}}},
		{"batch_passed", &orreryv1.FieldEvent{Seq: 2, Time: at, Payload: &orreryv1.FieldEvent_BatchPassed{
			BatchPassed: &orreryv1.BatchPassed{Epic: epic, Batch: 2},
		}}},
		{"capture_taken", &orreryv1.FieldEvent{Seq: 3, Time: at, Payload: &orreryv1.FieldEvent_CaptureTaken{
			CaptureTaken: &orreryv1.CaptureTaken{
				Capture: "invented-capture",
				Epic:    epic,
				Kind:    "batch",
				Commit:  "0123abc",
			},
		}}},
		{"landed", &orreryv1.FieldEvent{Seq: 4, Time: at, Payload: &orreryv1.FieldEvent_Landed{
			Landed: &orreryv1.Landed{Epic: epic, Tag: "v0.0.0-invented", Commit: "0123abc"},
		}}},
		{"verified", &orreryv1.FieldEvent{Seq: 5, Time: at, Payload: &orreryv1.FieldEvent_Verified{
			Verified: &orreryv1.Verified{Epic: epic, Capture: "invented-capture"},
		}}},
		{"design_landed", &orreryv1.FieldEvent{Seq: 6, Time: at, Payload: &orreryv1.FieldEvent_DesignLanded{
			DesignLanded: &orreryv1.DesignLanded{Design: design},
		}}},
		{"pin_ruled", &orreryv1.FieldEvent{Seq: 7, Time: at, Payload: &orreryv1.FieldEvent_PinRuled{
			PinRuled: &orreryv1.PinRuled{Epic: epic, Pin: 3, Capture: "invented-capture", Outcome: "holds"},
		}}},
		{"stray_found", &orreryv1.FieldEvent{Seq: 8, Time: at, Payload: &orreryv1.FieldEvent_StrayFound{
			StrayFound: &orreryv1.StrayFound{Epic: epic, What: "invented change"},
		}}},
		{"need_raised", &orreryv1.FieldEvent{Seq: 9, Time: at, Payload: &orreryv1.FieldEvent_NeedRaised{
			NeedRaised: &orreryv1.NeedRaised{Need: "invented-need", Epic: epic, Question: "invented question"},
		}}},
		{"need_settled", &orreryv1.FieldEvent{Seq: 10, Time: at, Payload: &orreryv1.FieldEvent_NeedSettled{
			NeedSettled: &orreryv1.NeedSettled{Need: "invented-need", Answer: "invented answer"},
		}}},
		{"piece_changed", &orreryv1.FieldEvent{Seq: 11, Time: at, Payload: &orreryv1.FieldEvent_PieceChanged{
			PieceChanged: &orreryv1.PieceChanged{Piece: design, State: "invented state"},
		}}},
		{"conversation_state", &orreryv1.FieldEvent{Seq: 12, Time: at, Payload: &orreryv1.FieldEvent_ConversationState{
			ConversationState: &orreryv1.ConversationStateChanged{Conversation: "invented-conversation", State: "idle"},
		}}},
		{"host_reading", &orreryv1.FieldEvent{Seq: 13, Time: at, Payload: &orreryv1.FieldEvent_HostReading{
			HostReading: &orreryv1.HostReading{
				Host:           "invented-host",
				Cpu:            12.5,
				Memory:         40,
				Disk:           55,
				NetMbPerSecond: 1.25,
				Time:           at,
			},
		}}},
	}
}

// TestMagnumEngineChangeFeed checks that the change feed's epic and design change messages carry each FieldEvent kind
// and round-trip, and that the kinds the test builds are every kind the FieldEvent payload holds.
func TestMagnumEngineChangeFeed(t *testing.T) {
	t.Parallel()
	payload := (&orreryv1.FieldEvent{}).ProtoReflect().Descriptor().Oneofs().ByName("payload")
	if payload == nil {
		t.Fatal("FieldEvent has no payload oneof")
	}
	events := magnumFieldEvents()
	if got, want := len(events), payload.Fields().Len(); got != want {
		t.Fatalf("the test builds %d FieldEvent kinds, the payload holds %d", got, want)
	}
	for _, e := range events {
		t.Run(e.kind, func(t *testing.T) {
			t.Parallel()
			got := e.event.ProtoReflect().WhichOneof(payload)
			if got == nil || string(got.Name()) != e.kind {
				t.Fatalf("event's payload is %v, want kind %s", got, e.kind)
			}
			resp := &v1.ChangesWatchResponse{
				Seq:      e.event.GetSeq(),
				Sessions: []string{"invented-session"},
				EpicChanges: []*v1.EpicChange{{
					Epic:   "invented-epic",
					Events: []*orreryv1.FieldEvent{e.event},
				}},
				DesignChanges: []*v1.DesignChange{{
					Design: "invented-design",
					Events: []*orreryv1.FieldEvent{e.event},
				}},
			}
			roundTripMessage(t, resp)
			t.Logf("epic change %s and design change %s carry %s", resp.GetEpicChanges()[0].GetEpic(),
				resp.GetDesignChanges()[0].GetDesign(), e.kind)
		})
	}
}

// TestMagnumEngineSlimContract checks that the slim contract round-trips beside EpicContract, which stays as it is
// until stage 3 deletes it, with invented data in every field of each.
func TestMagnumEngineSlimContract(t *testing.T) {
	t.Parallel()
	slim := &v1.SlimContract{
		Id:     "invented-repo/invented-slim",
		Title:  "invented slim contract",
		Result: "invented result the owner asked for",
		Criteria: []*v1.SlimCriterion{{
			Id:      "R1",
			Sheet:   "invented-sheet",
			Region:  "invented-region",
			Sources: []string{"internal/invented/source.go"},
		}},
		Decisions: []*v1.SlimDecision{{
			Id:             "D1",
			Question:       "invented question",
			Options:        []string{"invented option A", "invented option B"},
			Recommendation: "invented option A",
			Reason:         "invented reason",
			Answer:         "invented option A",
			Maker:          "invented-owner",
		}},
		How: "invented way the work is done",
		Folder: &v1.SlimFolder{
			Approach: "invented approach",
			Premises: []*v1.SlimPremise{{
				Id:      "P1",
				Text:    "invented premise",
				IfWrong: "invented consequence",
			}},
			Alternatives: []*v1.SlimAlternative{{
				Alternative: "invented alternative",
				WhyNot:      "invented reason not chosen",
				Reconsider:  "invented trigger",
			}},
			MustNotShip: []string{"invented thing that must not ship"},
		},
	}
	epic := &v1.EpicContract{
		Id:           "invented-repo/invented-epic",
		Title:        "invented epic",
		Intent:       "invented intent",
		Care:         "limited",
		Requirements: []*v1.EpicRequirement{{Id: "R1", Text: "invented requirement"}},
		Premises:     []*v1.EpicPremise{{Id: "P1", Text: "invented premise", IfWrong: "invented consequence"}},
		Approach:     "invented approach",
		Base:         "0123456789abcdef0123456789abcdef01234567",
	}
	t.Run("slim contract", func(t *testing.T) {
		t.Parallel()
		roundTripMessage(t, slim)
		t.Logf("slim contract %s: %d criteria, %d decisions, %d must not ship",
			slim.GetId(), len(slim.GetCriteria()), len(slim.GetDecisions()), len(slim.GetFolder().GetMustNotShip()))
	})
	t.Run("EpicContract beside it", func(t *testing.T) {
		t.Parallel()
		roundTripMessage(t, epic)
	})
}
