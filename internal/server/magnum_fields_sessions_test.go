package server_test

import (
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// magnumFresh returns an empty message of like's type.
func magnumFresh[M proto.Message](t *testing.T, like M) M {
	t.Helper()
	fresh, ok := like.ProtoReflect().New().Interface().(M)
	if !ok {
		t.Fatalf("a fresh %T is not a %T", like, like)
	}
	return fresh
}

// magnumRoundTrip fails t unless want comes back equal from binary and from protojson encoding, each decoded into a
// fresh message of want's type. It returns the protojson-decoded message.
func magnumRoundTrip[M proto.Message](t *testing.T, want M) M {
	t.Helper()

	wire, err := proto.Marshal(want)
	if err != nil {
		t.Fatalf("binary marshal: %v", err)
	}
	fromWire := magnumFresh(t, want)
	if err := proto.Unmarshal(wire, fromWire); err != nil {
		t.Fatalf("binary unmarshal: %v", err)
	}
	if !proto.Equal(want, fromWire) {
		t.Errorf("binary round trip changed the message:\nwant %v\ngot  %v", want, fromWire)
	}

	text, err := protojson.Marshal(want)
	if err != nil {
		t.Fatalf("protojson marshal: %v", err)
	}
	fromJSON := magnumFresh(t, want)
	if err := protojson.Unmarshal(text, fromJSON); err != nil {
		t.Fatalf("protojson unmarshal: %v", err)
	}
	if !proto.Equal(want, fromJSON) {
		t.Errorf("protojson round trip changed the message:\nwant %v\ngot  %v", want, fromJSON)
	}
	return fromJSON
}

// TestMagnumFieldsSessions checks that a headless session carries its code, colour, symbol, place, description,
// owner-written title flag and start failure, and that a session encoded without them decodes unchanged.
func TestMagnumFieldsSessions(t *testing.T) {
	const changed = 1765000000

	withFields := &orreryv1.HeadlessSession{
		Id:           "0123456789abcdef0123456789abcdef",
		Dir:          "/synthetic/orchard",
		Label:        "Synthetic orchard · a first prompt",
		State:        "failed",
		Changed:      changed,
		Started:      changed - 60,
		Code:         "zinc",
		Colour:       proto.Uint32(3),
		Symbol:       "flask@24,24,44",
		PlaceColumn:  proto.Int32(-4),
		PlaceRow:     proto.Int32(7),
		Description:  "A synthetic conversation about an invented orchard.",
		TitleByOwner: true,
		StartFailure: "synthetic host did not answer",
	}
	got := magnumRoundTrip(t, withFields)
	t.Logf("session code=%s colour=%d symbol=%s place=(%d, %d) description=%q title_by_owner=%t start_failure=%q",
		got.GetCode(), got.GetColour(), got.GetSymbol(), got.GetPlaceColumn(), got.GetPlaceRow(),
		got.GetDescription(), got.GetTitleByOwner(), got.GetStartFailure())

	withoutFields := &orreryv1.HeadlessSession{
		Id:      "fedcba9876543210fedcba9876543210",
		Dir:     "/synthetic/quarry",
		Label:   "quarry",
		State:   "idle",
		Changed: changed,
	}
	magnumRoundTrip(t, withoutFields)
}

// TestMagnumFieldsSayStart checks that Say and Start, on the public API and on the engine, carry an about reference,
// and that Start carries a new conversation's title, description, code, colour and place. A request encoded without
// them decodes unchanged.
func TestMagnumFieldsSayStart(t *testing.T) {
	t.Run("public say", func(t *testing.T) {
		got := magnumRoundTrip(t, &orreryv1.SayRequest{
			Id:       "0123456789abcdef0123456789abcdef",
			Text:     "Synthetic prompt.",
			PromptId: "synthetic-prompt-1",
			About:    "synthetic-design-1",
		})
		t.Logf("public say about=%s", got.GetAbout())
		magnumRoundTrip(t, &orreryv1.SayRequest{Id: "0123456789abcdef0123456789abcdef", Text: "Synthetic prompt."})
	})

	t.Run("public start", func(t *testing.T) {
		got := magnumRoundTrip(t, &orreryv1.StartRequest{
			Dir:         "/synthetic/orchard",
			Prompt:      "Synthetic first prompt.",
			Model:       "haiku",
			Id:          "fedcba9876543210fedcba9876543210",
			Host:        "synthetic-host",
			About:       "synthetic-epic-1",
			Title:       "Synthetic orchard talk",
			Description: "A synthetic conversation about an invented orchard.",
			Code:        "zinc",
			Colour:      proto.Uint32(5),
			PlaceColumn: proto.Int32(2),
			PlaceRow:    proto.Int32(-3),
		})
		t.Logf("public start about=%s title=%q description=%q code=%s colour=%d place=(%d, %d)",
			got.GetAbout(), got.GetTitle(), got.GetDescription(), got.GetCode(), got.GetColour(),
			got.GetPlaceColumn(), got.GetPlaceRow())
		magnumRoundTrip(t, &orreryv1.StartRequest{Dir: "/synthetic/quarry", Prompt: "Synthetic first prompt."})
	})

	t.Run("engine say", func(t *testing.T) {
		got := magnumRoundTrip(t, &enginev1.SayRequest{
			Id:       "0123456789abcdef0123456789abcdef",
			Text:     "Synthetic prompt.",
			PromptId: "synthetic-prompt-1",
			Client:   "orrery-android",
			About:    "synthetic-design-1",
		})
		t.Logf("engine say about=%s", got.GetAbout())
		magnumRoundTrip(t, &enginev1.SayRequest{Id: "0123456789abcdef0123456789abcdef", Text: "Synthetic prompt."})
	})

	t.Run("engine start", func(t *testing.T) {
		got := magnumRoundTrip(t, &enginev1.StartRequest{
			Dir:         "/synthetic/orchard",
			Prompt:      "Synthetic first prompt.",
			Model:       "haiku",
			Id:          "fedcba9876543210fedcba9876543210",
			Client:      "orrery-android",
			Host:        "synthetic-host",
			About:       "synthetic-epic-1",
			Title:       "Synthetic orchard talk",
			Description: "A synthetic conversation about an invented orchard.",
			Code:        "zinc",
			Colour:      proto.Uint32(5),
			PlaceColumn: proto.Int32(2),
			PlaceRow:    proto.Int32(-3),
		})
		t.Logf("engine start about=%s title=%q description=%q code=%s colour=%d place=(%d, %d)",
			got.GetAbout(), got.GetTitle(), got.GetDescription(), got.GetCode(), got.GetColour(),
			got.GetPlaceColumn(), got.GetPlaceRow())
		magnumRoundTrip(t, &enginev1.StartRequest{Dir: "/synthetic/quarry", Prompt: "Synthetic first prompt."})
	})
}

// TestMagnumFieldsConversationItems checks that a conversation item of each new kind, a blueprint card, a revision, a
// self-check and a pin reference, round-trips, and that an item encoded without the new kinds decodes unchanged.
func TestMagnumFieldsConversationItems(t *testing.T) {
	const at = 1765000000

	for _, kind := range []string{"blueprint", "revision", "self_check", "pin"} {
		t.Run(kind, func(t *testing.T) {
			got := magnumRoundTrip(t, &orreryv1.ConversationItem{Kind: kind, Time: at, Text: "Synthetic item."})
			t.Logf("item kind=%s time=%d", got.GetKind(), got.GetTime())
		})
	}

	magnumRoundTrip(t, &orreryv1.ConversationItem{Kind: "reply", Time: at, Text: "Synthetic reply."})
}

// TestMagnumFieldsAlertNeedKey checks that an alert raised for a need carries the need's key, and that an alert
// encoded without one decodes unchanged.
func TestMagnumFieldsAlertNeedKey(t *testing.T) {
	const raised = 1765000000

	got := magnumRoundTrip(t, &orreryv1.Alert{
		Id:      "synthetic-alert-1",
		Key:     "synthetic-session",
		State:   "waiting",
		Title:   "Synthetic need",
		Body:    "Synthetic body.",
		Message: 4,
		Time:    raised,
		NeedKey: "synthetic-need-1",
	})
	t.Logf("alert need_key=%s", got.GetNeedKey())

	magnumRoundTrip(t, &orreryv1.Alert{
		Id:    "synthetic-alert-2",
		Key:   "synthetic-session",
		State: "done",
		Title: "Synthetic finish",
		Time:  raised,
	})
}
