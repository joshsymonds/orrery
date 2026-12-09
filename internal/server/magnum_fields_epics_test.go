package server_test

import (
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// magnumFieldsNow is the fake clock these tests stamp their invented records with: a fixed unix second, never the wall
// clock.
const magnumFieldsNow int64 = 1_765_100_000

// magnumFieldsFresh returns an empty message of m's type.
func magnumFieldsFresh[M proto.Message](t *testing.T, m M) M {
	t.Helper()
	fresh, ok := m.ProtoReflect().New().Interface().(M)
	if !ok {
		t.Fatalf("an empty %T is not a %T", m, m)
	}
	return fresh
}

// magnumFieldsRoundTrip checks that m survives binary and protojson encoding unchanged, and returns the message its
// binary encoding decodes to.
func magnumFieldsRoundTrip[M proto.Message](t *testing.T, m M) M {
	t.Helper()
	bin, err := proto.Marshal(m)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	fromBin := magnumFieldsFresh(t, m)
	if err := proto.Unmarshal(bin, fromBin); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if !proto.Equal(m, fromBin) {
		t.Fatalf("binary round trip = %v, want %v", fromBin, m)
	}

	js, err := protojson.Marshal(m)
	if err != nil {
		t.Fatalf("protojson Marshal: %v", err)
	}
	fromJSON := magnumFieldsFresh(t, m)
	if err := protojson.Unmarshal(js, fromJSON); err != nil {
		t.Fatalf("protojson Unmarshal: %v", err)
	}
	if !proto.Equal(m, fromJSON) {
		t.Fatalf("protojson round trip = %v, want %v", fromJSON, m)
	}
	return fromBin
}

// magnumFieldsDecodesUnchanged checks that a message encoded without the Magnum fields decodes to the same message, and
// returns the decoded message.
func magnumFieldsDecodesUnchanged[M proto.Message](t *testing.T, old M) M {
	t.Helper()
	bin, err := proto.Marshal(old)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	decoded := magnumFieldsFresh(t, old)
	if err := proto.Unmarshal(bin, decoded); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if !proto.Equal(old, decoded) {
		t.Fatalf("decoded = %v, want the message unchanged: %v", decoded, old)
	}
	return decoded
}

func TestMagnumFieldsEpic(t *testing.T) {
	t.Parallel()
	epic := &orreryv1.Epic{
		Id:          "orrery/magnum-fields",
		Repository:  "orrery",
		Slug:        "magnum-fields",
		Outcome:     "running",
		Created:     magnumFieldsNow,
		Number:      7,
		ColourIndex: 3,
		ShortTitle:  "Magnum fields",
		Description: "Gives every epic the number, colour, short title, description and sigil that Magnum draws.",
		Sigil:       "flask@24,24,44 coin@24,32,14",
	}
	got := magnumFieldsRoundTrip(t, epic)
	t.Logf("epic round trip: number=%d colour_index=%d short_title=%q description=%q sigil=%q",
		got.GetNumber(), got.GetColourIndex(), got.GetShortTitle(), got.GetDescription(), got.GetSigil())
	if got.GetNumber() != 7 || got.GetColourIndex() != 3 || got.GetShortTitle() != "Magnum fields" ||
		got.GetDescription() != epic.GetDescription() || got.GetSigil() != "flask@24,24,44 coin@24,32,14" {
		t.Fatalf("round trip lost the epic's Magnum fields: %v", got)
	}

	old := &orreryv1.Epic{
		Id:         "orrery/magnum-fields",
		Repository: "orrery",
		Slug:       "magnum-fields",
		Outcome:    "running",
		Created:    magnumFieldsNow,
	}
	decoded := magnumFieldsDecodesUnchanged(t, old)
	if decoded.GetNumber() != 0 || decoded.GetColourIndex() != 0 || decoded.GetShortTitle() != "" ||
		decoded.GetDescription() != "" || decoded.GetSigil() != "" {
		t.Fatalf("an epic without the Magnum fields reads them set: %v", decoded)
	}
}

func TestMagnumFieldsDesign(t *testing.T) {
	t.Parallel()
	design := &orreryv1.Design{
		Id:           "hosts-push",
		Title:        "Hosts push their state to Orrery",
		Conversation: "d8cfd49a",
		Created:      magnumFieldsNow,
		Description:  "Hosts report their conversations and status to Orrery on their own.",
		Sigil:        "tower@24,30,34 arrowUp@24,7,14",
		AreaName:     "Host fleet",
		PlaceCol:     proto.Int32(9),
		PlaceRow:     proto.Int32(-9),
	}
	got := magnumFieldsRoundTrip(t, design)
	t.Logf("design round trip: conversation=%q description=%q", got.GetConversation(), got.GetDescription())
	t.Logf("design round trip: sigil=%q area_name=%q place=(%d,%d)",
		got.GetSigil(), got.GetAreaName(), got.GetPlaceCol(), got.GetPlaceRow())
	if got.GetDescription() != design.GetDescription() || got.GetSigil() != design.GetSigil() ||
		got.GetAreaName() != "Host fleet" || got.GetPlaceCol() != 9 || got.GetPlaceRow() != -9 {
		t.Fatalf("round trip lost the design's Magnum fields: %v", got)
	}

	// A design of one made from an old epic has no conversation and no place: both survive as empty and unset.
	bare := &orreryv1.Design{
		Id:      "orrery-answer-options",
		Title:   "Answer an epic's question by choosing among its options",
		Created: magnumFieldsNow,
	}
	bareGot := magnumFieldsRoundTrip(t, bare)
	t.Logf("design without conversation or place: conversation=%q place_set=%t",
		bareGot.GetConversation(), bareGot.PlaceCol != nil)
	if bareGot.GetConversation() != "" || bareGot.PlaceCol != nil || bareGot.PlaceRow != nil {
		t.Fatalf("a design with no conversation or place reads them set: %v", bareGot)
	}

	old := &orreryv1.Design{
		Id:           "hosts-push",
		Title:        "Hosts push their state to Orrery",
		Conversation: "d8cfd49a",
		Created:      magnumFieldsNow,
	}
	decoded := magnumFieldsDecodesUnchanged(t, old)
	if decoded.GetDescription() != "" || decoded.GetSigil() != "" || decoded.GetAreaName() != "" ||
		decoded.PlaceCol != nil {
		t.Fatalf("a design without the Magnum fields reads them set: %v", decoded)
	}
}

func TestMagnumFieldsQuestion(t *testing.T) {
	t.Parallel()
	question := &orreryv1.EpicQuestion{
		Id:          "Q1",
		Text:        "Switch vermissian by hand?",
		Turn:        2,
		Asked:       magnumFieldsNow,
		Label:       "release",
		OffersOther: true,
		Difference:  "Switching now interrupts three conversations; switching when idle interrupts none.",
		Need:        "release-host-switch",
		Choices: []*orreryv1.EpicQuestionChoice{
			{Id: "now", Does: "Switch it now and let the release go on.", Reversible: false},
			{Id: "idle", Does: "Wait until its conversations finish, then switch it.", Reversible: true},
		},
	}
	got := magnumFieldsRoundTrip(t, question)
	t.Logf("question round trip: difference=%q need=%q", got.GetDifference(), got.GetNeed())
	for _, choice := range got.GetChoices() {
		t.Logf("choice round trip: id=%q reversible=%t", choice.GetId(), choice.GetReversible())
	}
	if got.GetDifference() != question.GetDifference() || got.GetNeed() != "release-host-switch" {
		t.Fatalf("round trip lost the question's difference or need: %v", got)
	}
	if len(got.GetChoices()) != 2 || got.GetChoices()[0].GetReversible() || !got.GetChoices()[1].GetReversible() {
		t.Fatalf("round trip lost a choice's reversibility: %v", got.GetChoices())
	}

	old := &orreryv1.EpicQuestion{
		Id:      "Q1",
		Text:    "Switch vermissian by hand?",
		Turn:    2,
		Asked:   magnumFieldsNow,
		Choices: []*orreryv1.EpicQuestionChoice{{Id: "now", Does: "Switch it now and let the release go on."}},
	}
	decoded := magnumFieldsDecodesUnchanged(t, old)
	if decoded.GetDifference() != "" || decoded.GetNeed() != "" || decoded.GetChoices()[0].GetReversible() {
		t.Fatalf("a question without the Magnum fields reads them set: %v", decoded)
	}
}
