package blueprint

import (
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// fixtureTime is the invented time every field event carries, in unix seconds. The fixtures read no clock.
const fixtureTime = 1796601600

// TestBlueprintRecordProtojson checks that each blueprint record, and each kind of field event, round-trips through
// protojson unchanged. Every fixture is invented and sets every field of its message.
func TestBlueprintRecordProtojson(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		msg  proto.Message
	}{
		{"sheet", sheetFixture()},
		{"revision", revisionFixture()},
		{"region", regionFixture()},
		{"pin", pinFixture()},
		{"capture", captureFixture()},
		{"diff", diffFixture()},
		{"restyled", restyledFixture()},
		{"verdict", verdictFixture()},
		{"landing sentence", landingSentenceFixture()},
		{"stray", strayFixture()},
		{"record", recordFixture()},
		{"field event step_moved", fieldEvent(func(e *orreryv1.FieldEvent) {
			e.Payload = &orreryv1.FieldEvent_StepMoved{StepMoved: &orreryv1.StepMoved{
				Epic: "invented-epic-a", Step: "wrote its sheet",
			}}
		})},
		{"field event batch_passed", fieldEvent(func(e *orreryv1.FieldEvent) {
			e.Payload = &orreryv1.FieldEvent_BatchPassed{BatchPassed: &orreryv1.BatchPassed{
				Epic: "invented-epic-a", Batch: 2,
			}}
		})},
		{"field event capture_taken", fieldEvent(func(e *orreryv1.FieldEvent) {
			e.Payload = &orreryv1.FieldEvent_CaptureTaken{CaptureTaken: &orreryv1.CaptureTaken{
				Capture: "cap-004", Epic: "invented-epic-a", Kind: "batch", Commit: "3f9c1e2",
			}}
		})},
		{"field event landed", fieldEvent(func(e *orreryv1.FieldEvent) {
			e.Payload = &orreryv1.FieldEvent_Landed{Landed: &orreryv1.Landed{
				Epic: "invented-epic-a", Tag: "v0.0.1-invented", Commit: "9a8b7c6",
			}}
		})},
		{"field event verified", fieldEvent(func(e *orreryv1.FieldEvent) {
			e.Payload = &orreryv1.FieldEvent_Verified{Verified: &orreryv1.Verified{
				Epic: "invented-epic-a", Capture: "cap-004",
			}}
		})},
		{"field event design_landed", fieldEvent(func(e *orreryv1.FieldEvent) {
			e.Payload = &orreryv1.FieldEvent_DesignLanded{DesignLanded: &orreryv1.DesignLanded{
				Design: "invented-design",
			}}
		})},
		{"field event pin_ruled", fieldEvent(func(e *orreryv1.FieldEvent) {
			e.Payload = &orreryv1.FieldEvent_PinRuled{PinRuled: &orreryv1.PinRuled{
				Epic: "invented-epic-a", Pin: 3, Capture: "cap-004", Outcome: "holds",
			}}
		})},
		{"field event stray_found", fieldEvent(func(e *orreryv1.FieldEvent) {
			e.Payload = &orreryv1.FieldEvent_StrayFound{StrayFound: &orreryv1.StrayFound{
				Epic: "invented-epic-b", What: "the empty state lost its button",
			}}
		})},
		{"field event need_raised", fieldEvent(func(e *orreryv1.FieldEvent) {
			e.Payload = &orreryv1.FieldEvent_NeedRaised{NeedRaised: &orreryv1.NeedRaised{
				Need: "need-7", Epic: "invented-epic-b", Question: "Keep the old flag for one release?",
			}}
		})},
		{"field event need_settled", fieldEvent(func(e *orreryv1.FieldEvent) {
			e.Payload = &orreryv1.FieldEvent_NeedSettled{NeedSettled: &orreryv1.NeedSettled{
				Need: "need-7", Answer: "No. Remove it.",
			}}
		})},
		{"field event piece_changed", fieldEvent(func(e *orreryv1.FieldEvent) {
			e.Payload = &orreryv1.FieldEvent_PieceChanged{PieceChanged: &orreryv1.PieceChanged{
				Piece: "invented-epic-a", State: "building",
			}}
		})},
		{"field event conversation_state", fieldEvent(func(e *orreryv1.FieldEvent) {
			e.Payload = &orreryv1.FieldEvent_ConversationState{ConversationState: &orreryv1.ConversationStateChanged{
				Conversation: "invented-conversation", State: "waiting for the owner",
			}}
		})},
		{"field event host_reading", fieldEvent(func(e *orreryv1.FieldEvent) {
			e.Payload = &orreryv1.FieldEvent_HostReading{HostReading: &orreryv1.HostReading{
				Host: "invented-host", Cpu: 18.5, Memory: 34.25, Disk: 40, NetMbPerSecond: 0.4, Time: fixtureTime,
			}}
		})},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertRoundTrip(t, tc.msg)
		})
	}
}

// assertRoundTrip marshals msg to protojson, unmarshals the JSON into a new message of msg's type, and checks that the
// two are equal, so that no field is lost or changed on the way.
func assertRoundTrip(t *testing.T, msg proto.Message) {
	t.Helper()
	data, err := protojson.Marshal(msg)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	got := msg.ProtoReflect().New().Interface()
	err = protojson.Unmarshal(data, got)
	if err != nil {
		t.Fatalf("unmarshal %s: %v", data, err)
	}
	if !proto.Equal(msg, got) {
		t.Errorf("round trip changed the message: %s", data)
	}
}

// fieldEvent returns a field event with the invented sequence number and time, whose payload set fills in.
func fieldEvent(set func(*orreryv1.FieldEvent)) *orreryv1.FieldEvent {
	e := &orreryv1.FieldEvent{Seq: 41, Time: fixtureTime}
	set(e)
	return e
}

func sheetFixture() *orreryv1.Sheet {
	return &orreryv1.Sheet{
		Id:         "sheet-web",
		Kind:       "web",
		Family:     orreryv1.SheetFamily_SHEET_FAMILY_SHAPE,
		Name:       "The invented panel",
		SideEffect: true,
		Captured:   true,
		CaptureRef: &orreryv1.CaptureRef{
			ArtifactKind: "web-page",
			HarnessPaths: []string{"harness/invented/panel.spec", "harness/invented/fixtures.json"},
			Argv:         []string{"--viewport", "800x600"},
		},
		Revisions: []*orreryv1.Revision{revisionFixture()},
		Regions:   []*orreryv1.Region{regionFixture(), wontRegionFixture()},
	}
}

func revisionFixture() *orreryv1.Revision {
	return &orreryv1.Revision{
		Number:           2,
		Sentence:         "The invented panel shows two meters, cpu and memory.",
		ArtifactHash:     "sha256:artifact-a1",
		FirstPictureHash: "sha256:first-b2",
		FinalPictureHash: "sha256:final-c3",
		JudgeNotes: []*orreryv1.Revision_JudgeNote{
			{What: "Readability", Text: "Two labels lie on each other."},
		},
		WhatChanged: "Moved the labels apart.",
		SelfCheck:   "Each label reads on its own line.",
	}
}

func regionFixture() *orreryv1.Region {
	return &orreryv1.Region{
		Key:         "panel.cpu",
		Place:       &orreryv1.Region_Place{X: 20.5, Y: 68, Width: 160, Height: 42},
		Disposition: orreryv1.RegionDisposition_REGION_DISPOSITION_COMES,
		Epics:       []string{"invented-epic-a", "invented-epic-b"},
	}
}

// wontRegionFixture is a text region that won't be built, and which no capture checks.
func wontRegionFixture() *orreryv1.Region {
	return &orreryv1.Region{
		Key:          "panel.price",
		Text:         "list price",
		Disposition:  orreryv1.RegionDisposition_REGION_DISPOSITION_WONT_BUILD,
		WontBuildWhy: "a price the panel never shows",
		Check:        "unchecked: nothing captures this panel yet",
		Unchecked:    true,
	}
}

func pinFixture() *orreryv1.BlueprintPin {
	return &orreryv1.BlueprintPin{
		Number:          3,
		Sheet:           "sheet-web",
		Region:          "panel.cpu",
		Words:           "The panel shows the machine's cpu",
		Requirement:     "R1",
		Epic:            "invented-epic-a",
		MovedAtRevision: 2,
	}
}

func captureFixture() *orreryv1.Capture {
	return &orreryv1.Capture{
		Id:      "cap-004",
		Kind:    orreryv1.CaptureKind_CAPTURE_KIND_BATCH,
		Epic:    "invented-epic-a",
		Ordinal: 4,
		Commit:  "3f9c1e2",
		Time:    fixtureTime,
	}
}

func diffFixture() *orreryv1.Diff {
	return &orreryv1.Diff{
		Capture: "cap-004",
		Sheet:   "sheet-web",
		Changes: []*orreryv1.Diff_Change{
			{
				Region:   "panel.cpu",
				Epics:    []string{"invented-epic-a", "invented-epic-b"},
				Merged:   true,
				Restyled: restyledFixture(),
			},
			{Region: "panel.title", Epics: []string{"invented-epic-a"}},
		},
	}
}

func restyledFixture() *orreryv1.Restyled {
	return &orreryv1.Restyled{BasePictureHash: "sha256:base-d4", TipPictureHash: "sha256:tip-e5"}
}

func verdictFixture() *orreryv1.Verdict {
	return &orreryv1.Verdict{
		Pin:     3,
		Capture: "cap-004",
		Outcome: orreryv1.VerdictOutcome_VERDICT_OUTCOME_UNDETERMINED,
		Findings: []*orreryv1.Verdict_Finding{
			{Claim: "The cpu reads in percent", Observed: "8% beside the bar", Material: true},
		},
	}
}

func landingSentenceFixture() *orreryv1.LandingSentence {
	return &orreryv1.LandingSentence{
		Epic:  "invented-epic-a",
		Sheet: "sheet-web",
		Will:  "will add the cpu meter",
		Did:   "added the cpu meter",
	}
}

func strayFixture() *orreryv1.Stray {
	return &orreryv1.Stray{
		What:          "the empty state lost its button",
		Epic:          "invented-epic-b",
		RaisedToOwner: true,
		PlannerReason: "the button was in the contract's own words, so the owner decides",
	}
}

func recordFixture() *orreryv1.BlueprintRecord {
	return &orreryv1.BlueprintRecord{
		Design:           "invented-design",
		Sheets:           []*orreryv1.Sheet{sheetFixture()},
		Pins:             []*orreryv1.BlueprintPin{pinFixture()},
		Captures:         []*orreryv1.Capture{captureFixture()},
		Diffs:            []*orreryv1.Diff{diffFixture()},
		Verdicts:         []*orreryv1.Verdict{verdictFixture()},
		LandingSentences: []*orreryv1.LandingSentence{landingSentenceFixture()},
		Strays:           []*orreryv1.Stray{strayFixture()},
	}
}
