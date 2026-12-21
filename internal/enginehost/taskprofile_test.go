package enginehost

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestTaskMessageKeepsWriterHistoryAndIndependentProofs(t *testing.T) {
	t.Parallel()
	task := store.ChangeTask{
		Seq:                 1,
		Version:             2,
		PlannedWriter:       "small",
		PlannedWriterReason: "bounded change",
		Writer:              "feature",
		WriterReason:        "shared state",
		Versions:            []store.TaskVersion{{Version: 2, Writer: "feature", WriterReason: "shared state"}},
		AdditionalEvidence:  []evidence.Item{{Judge: "first"}, {Judge: "second"}},
		AdditionalRuns: []store.TaskProofRuns{
			{Red: &store.EvidenceRun{ID: "red-one"}},
			{Green: &store.EvidenceRun{ID: "green-two"}},
		},
	}
	msg, err := taskMessage(task)
	if err != nil {
		t.Fatal(err)
	}
	if msg.Writer != task.Writer || msg.WriterReason != task.WriterReason || msg.PlannedWriter != task.PlannedWriter ||
		msg.PlannedWriterReason != task.PlannedWriterReason ||
		len(msg.Versions) != 1 ||
		msg.Versions[0].Writer != task.Writer ||
		msg.Versions[0].WriterReason != task.WriterReason {
		t.Fatalf("lost writer decision: %v", msg)
	}
	if len(msg.AdditionalEvidence) != 2 || msg.AdditionalEvidence[1].Judge != "second" ||
		len(msg.AdditionalRuns) != 2 ||
		msg.AdditionalRuns[0].Red.GetId() != "red-one" ||
		msg.AdditionalRuns[0].Green != nil ||
		msg.AdditionalRuns[1].Red != nil ||
		msg.AdditionalRuns[1].Green.GetId() != "green-two" {
		t.Fatalf("lost or mixed up proof results: %v", msg)
	}
}

func TestTaskMessageKeepsBaselinePredictions(t *testing.T) {
	t.Parallel()
	task := store.ChangeTask{
		Evidence:           evidence.Item{BaselineShows: "no tests to run"},
		AdditionalEvidence: []evidence.Item{{BaselineShows: "existing control"}},
		Versions:           []store.TaskVersion{{Version: 2, Evidence: &evidence.Item{BaselineShows: "prior output"}}},
	}
	msg, err := taskMessage(task)
	if err != nil {
		t.Fatal(err)
	}
	if got := store.EvidenceItemOf(msg.GetEvidence()); !evidence.Current(got, task.Evidence) {
		t.Errorf("primary baseline lost its prediction, got %+v", got)
	}
	if got := store.EvidenceItemOf(msg.GetAdditionalEvidence()[0]); !evidence.Current(got, task.AdditionalEvidence[0]) {
		t.Errorf("control lost its prediction, got %+v", got)
	}
	if got := store.EvidenceItemOf(
		msg.GetVersions()[0].GetEvidence(),
	); !evidence.Current(
		got,
		*task.Versions[0].Evidence,
	) {
		t.Errorf("version lost its prediction, got %+v", got)
	}
}
