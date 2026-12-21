package store

import (
	"reflect"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// The unix seconds the design life tests start a design step at and end it at. The return of a step is stored between
// them.
const (
	designLifeStepAt int64 = designLogStart + 30
	designLifeEndAt  int64 = designLogStart + 60
)

// designLifeStart stores the design step id of kind on design-one, and starts it as a step at designLifeStepAt. It
// fails the test on error.
func designLifeStart(t *testing.T, s *Store, id, kind string) {
	t.Helper()
	if err := s.AddDesignStep(t.Context(), DesignStep{
		Step: id, Design: "design-one", Kind: kind, Subject: "Synthetic question", Repository: "/work/synthetic-repo",
		Revision: "synthetic-rev", Created: time.Unix(designLifeStepAt, 0),
	}); err != nil {
		t.Fatalf("AddDesignStep %s: %v", id, err)
	}
	designLifeApply(t, s, designLifeStepAt, stepAddOf(id))
}

// designLifeApply applies ops at the unix second at. It fails the test on error.
func designLifeApply(t *testing.T, s *Store, at int64, ops ...EngineOp) {
	t.Helper()
	if err := s.ApplyEngine(t.Context(), ops, time.Unix(at, 0)); err != nil {
		t.Fatalf("ApplyEngine: %v", err)
	}
}

// wantDesignLifeLine checks that the design log of design-one reads as want alone, and that the working conversation
// has one engine_design event of want, stamped with its time, and that DesignEvents owes the owner nothing: a line
// orreryd made is no caller event.
func wantDesignLifeLine(t *testing.T, s *Store, path string, want DesignLogLine) {
	t.Helper()
	lines, err := s.DesignLog(t.Context(), "design-one")
	if err != nil {
		t.Fatalf("DesignLog: %v", err)
	}
	if !reflect.DeepEqual(lines, []DesignLogLine{want}) {
		t.Fatalf("DesignLog = %+v, want %+v", lines, []DesignLogLine{want})
	}
	events := designTranscriptEvents(t, path, designEventSession)
	if len(events) != 1 {
		t.Fatalf("engine_design events of %s = %+v, want one", designEventSession, events)
	}
	if events[0].At != want.At {
		t.Fatalf("engine_design event at %d, want the line's time %d", events[0].At, want.At)
	}
	var got orreryv1.EngineDesign
	if err := protojson.Unmarshal([]byte(events[0].Payload), &got); err != nil {
		t.Fatalf("decode engine_design payload %s: %v", events[0].Payload, err)
	}
	wantPayload := &orreryv1.EngineDesign{
		Design: want.Design, What: want.What, Ids: want.IDs, Words: want.Words,
		Maker: &orreryv1.RecordMaker{Kind: want.Maker}, Session: want.Session,
	}
	if !proto.Equal(&got, wantPayload) {
		t.Fatalf("engine_design payload = %v, want %v", &got, wantPayload)
	}
	requireDesignEvents(t, s, nil)
}

// TestDesignLifeLoggedStepReturnLogsPass checks that ending a design step that kept a return appends one line to the
// design's log, made by orreryd at the end's time, named '<kind> returned'. Its words are the pass's verdict for a
// discovery or closure pass, read from the return, and empty for a research or reproduction step, whose return is not
// read. The end's reason is not its words.
func TestDesignLifeLoggedStepReturnLogsPass(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, kind, result, words string
	}{
		{name: "research", kind: StepResearch, result: "Synthetic findings in prose.", words: ""},
		{name: "reproduce", kind: StepReproduce, result: "Synthetic reproduction output.", words: ""},
		{
			name: "discovery", kind: StepDiscovery,
			result: `{"verdict":"SYNTHETIC_OK","findings":[]}`, words: "SYNTHETIC_OK",
		},
		{name: "discovery without verdict", kind: StepDiscovery, result: "Synthetic prose, not a verdict.", words: ""},
		{
			name: "closure", kind: StepClosure,
			result: `{"verdict":"SYNTHETIC_CLOSED","concerns":[]}`, words: "SYNTHETIC_CLOSED",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, path := openDesignLogStore(t)
			addDesignSession(t, s, designEventSession)
			createDesignOne(t, s, designEventSession)
			step := "step-" + tc.name
			designLifeStart(t, s, step, tc.kind)
			designLifeApply(t, s, designLifeStepAt+10, StepReturn{ID: step, Result: tc.result})
			if events := designTranscriptEvents(t, path, designEventSession); len(events) != 0 {
				t.Fatalf("engine_design events before the end = %+v, want none", events)
			}

			designLifeApply(t, s, designLifeEndAt, StepEnd{
				ID: step, End: "done", Status: "passed", Reason: "gate green",
			})
			wantDesignLifeLine(t, s, path, DesignLogLine{
				Design: "design-one", Seq: 1, At: designLifeEndAt, Maker: LogMakerOrreryd,
				What: tc.kind + " returned", IDs: []string{step}, Words: tc.words,
			})
		})
	}
}

// TestDesignLifeLoggedStepEndWithoutReturnLogsEnded checks that ending a design step that kept no return appends one
// line to the design's log, made by orreryd at the end's time, named '<kind> ended'. Its words are the end's reason, or
// its end value when the reason is empty.
func TestDesignLifeLoggedStepEndWithoutReturnLogsEnded(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, kind, end, reason, words string
	}{
		{name: "reason", kind: StepReproduce, end: "done", reason: "synthetic gate red", words: "synthetic gate red"},
		{name: "end value", kind: StepDiscovery, end: "engine_restarted", reason: "", words: "engine_restarted"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, path := openDesignLogStore(t)
			addDesignSession(t, s, designEventSession)
			createDesignOne(t, s, designEventSession)
			step := "step-" + tc.name
			designLifeStart(t, s, step, tc.kind)

			designLifeApply(t, s, designLifeEndAt, StepEnd{ID: step, End: tc.end, Status: "failed", Reason: tc.reason})
			wantDesignLifeLine(t, s, path, DesignLogLine{
				Design: "design-one", Seq: 1, At: designLifeEndAt, Maker: LogMakerOrreryd,
				What: tc.kind + " ended", IDs: []string{step}, Words: tc.words,
			})
		})
	}
}

// TestDesignLifeLoggedStepWithoutDesignRowLogsNothing checks that ending a step with no design_steps row appends no
// line to any design's log and no engine_design event.
func TestDesignLifeLoggedStepWithoutDesignRowLogsNothing(t *testing.T) {
	t.Parallel()
	s, path := openDesignLogStore(t)
	addDesignSession(t, s, designEventSession)
	createDesignOne(t, s, designEventSession)
	designLifeApply(t, s, designLifeStepAt, stepAddOf("step-bare"))
	designLifeApply(t, s, designLifeStepAt+10, StepReturn{ID: "step-bare", Result: `{"verdict":"SYNTHETIC_OK"}`})
	designLifeApply(t, s, designLifeEndAt, StepEnd{ID: "step-bare", End: "done", Status: "passed"})

	lines, err := s.DesignLog(t.Context(), "design-one")
	if err != nil || len(lines) != 0 {
		t.Fatalf("DesignLog after an unlinked step's end = %+v, %v, want none", lines, err)
	}
	if events := designTranscriptEvents(t, path, designEventSession); len(events) != 0 {
		t.Fatalf("engine_design events after an unlinked step's end = %+v, want none", events)
	}
}

// TestDesignLifeLoggedStepSecondEndLogsNothing checks that a design step's first end appends its line, and that an end
// stored after it appends no further line, since the step had an end already.
func TestDesignLifeLoggedStepSecondEndLogsNothing(t *testing.T) {
	t.Parallel()
	s, path := openDesignLogStore(t)
	addDesignSession(t, s, designEventSession)
	createDesignOne(t, s, designEventSession)
	designLifeStart(t, s, "step-twice", StepResearch)

	designLifeApply(t, s, designLifeEndAt, StepEnd{ID: "step-twice", End: "done", Status: "passed", Reason: "first"})
	designLifeApply(t, s, designLifeEndAt+5, StepEnd{ID: "step-twice", End: "engine_restarted", Status: "failed"})
	wantDesignLifeLine(t, s, path, DesignLogLine{
		Design: "design-one", Seq: 1, At: designLifeEndAt, Maker: LogMakerOrreryd,
		What: "research ended", IDs: []string{"step-twice"}, Words: "first",
	})
}

func TestDesignLifeRejectedPassKeepsRawVerdictOutOfLog(t *testing.T) {
	t.Parallel()
	s, path := openDesignLogStore(t)
	addDesignSession(t, s, designEventSession)
	createDesignOne(t, s, designEventSession)
	const id = "rejected-discovery"
	if err := s.AddDesignStep(t.Context(), DesignStep{
		Step: id, Design: "design-one", Kind: StepDiscovery, Subject: "Synthetic question",
		Repository: "/work/synthetic-repo", Revision: "synthetic-rev", Created: time.Unix(designLifeStepAt, 0),
	}); err != nil {
		t.Fatal(err)
	}
	step := stepAddOf(id)
	step.Schema = `{"title":"Steelman discovery","type":"object"}`
	designLifeApply(t, s, designLifeStepAt, step)
	designLifeApply(t, s, designLifeStepAt+10, StepReturn{
		ID: id, Result: `{"status":"done","verdict":"READY"}`,
		Checks: []StepCheck{{Round: 1, Name: "schema", OK: false, Detail: "missing evidence"}},
	})
	designLifeApply(t, s, designLifeEndAt, StepEnd{ID: id, End: "failed", Reason: "missing evidence"})
	wantDesignLifeLine(t, s, path, DesignLogLine{
		Design: "design-one", Seq: 1, At: designLifeEndAt, Maker: LogMakerOrreryd,
		What: StepDiscovery + " ended", IDs: []string{id}, Words: "missing evidence",
	})
}
