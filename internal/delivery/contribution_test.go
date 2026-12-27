package delivery

import (
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/brief"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func assemblyState() *state {
	s := sampleState()
	for _, id := range []string{"render", "wire", "labels"} {
		ch := &v1.Change{Generation: 1, Commission: &v1.Commission{Id: id}}
		s.Changes = append(s.Changes, ch)
		s.assign(ch, "commission")
		s.invocation(ch.Engineer).State = running
	}
	s.change("render").Commission.Integrates = []string{"wire", "labels"}
	return s
}

func TestIncrementalCorrectionBatch(t *testing.T) {
	s := assemblyState()
	a := s.change("render")
	a.Candidate = "old"
	lead := s.invocation(a.Engineer)
	lead.State, lead.Status = ended, ready
	s.Candidates = []*v1.Candidate{{
		Assembler: "render", Generation: 1,
		Submission: &v1.Submission{Id: "old", Changes: []string{"render", "wire", "labels"}},
	}}
	s.Reviews = []*v1.Review{{
		Candidate: "old", Stage: materiality, Generation: 1, Blockers: []string{"format", "spelling"},
		Conclusion: v1.Conclusion_CONCLUSION_CHANGES_REQUESTED,
	}}
	s.Findings = []*v1.Finding{{Id: "format", CorrectionChange: "wire"}, {Id: "spelling", CorrectionChange: "labels"}}
	for _, id := range a.Commission.Integrates {
		ch := s.change(id)
		e := s.invocation(ch.Engineer)
		e.Status, e.State, e.Revision = ready, ended, "fixed-"+id
		ch.Revision = e.Revision
		s.available(ch, e)
		if len(s.Invocations) != 4 || a.Engineer == lead.Id || s.invocation(a.Engineer).Cause != "reassemble" {
			t.Fatal("expected one assembler from first correction", s.Invocations)
		}
		if pending := s.pendingCorrections("render", s.Candidates[0].Submission.Changes); pending != (id == "wire") {
			t.Fatal("submission no longer checks outstanding corrections", id, pending)
		}
	}
	if len(s.Notices) != 2 || s.Notices[0].Recipient != a.Engineer || s.Notices[1].Recipient != a.Engineer {
		t.Fatal("missing or duplicate correction", s.Notices)
	}
}

func TestIncrementalBrief(t *testing.T) {
	s := assemblyState()
	wire, labels := s.change("wire"), s.change("labels")
	wire.Revision, wire.Phase = "current-head", availablePhase
	e := s.invocation(wire.Engineer)
	e.Status, e.State, e.Revision = ready, ended, wire.Revision
	labels.Generation, labels.Revision = 0, "obsolete-head"
	got := brief.Prompt(s.Design, s.invocation(s.change("render").Engineer))
	if !strings.Contains(got, "current-head") || strings.Contains(got, "obsolete-head") {
		t.Fatal("expected only current input in assembler brief", got)
	}
}

func TestIncrementalRoutingToActiveEngineer(t *testing.T) {
	s := assemblyState()
	d := s.enqueue(director, "question", "base", subject(designKind, "d"))
	s.Findings = []*v1.Finding{
		{
			Id:       "format",
			Evidence: &v1.Evidence{Subject: subject(changeKind, "render"), Text: "Empty list encoded as null"},
		},
	}
	if err := s.correct(d, &v1.Correction{Change: "wire", Finding: "format"}); err != nil {
		t.Fatal(err)
	}
	if len(s.Invocations) != 4 || len(s.Notices) != 1 || s.Notices[0].Recipient != s.change("wire").Engineer {
		t.Fatal("expected in-flight correction", s.Invocations, s.Notices)
	}
	got := brief.Notice(s.Design, s.Notices[0])
	if !strings.Contains(got, "Empty list encoded as null") || !strings.Contains(got, "change render") {
		t.Fatal("correction lacks interaction context", got)
	}
}

func TestIncrementalRetainedInput(t *testing.T) {
	for _, order := range [][]string{{"render", "wire"}, {"wire", "render"}} {
		t.Run(order[0]+" first", func(t *testing.T) {
			s := assemblyState()
			s.Generation++
			s.Agreements = append(s.Agreements, &v1.AgreeRequest{DesignId: "d", Base: "base", ExpectedGeneration: 1})
			wire := s.change("wire")
			e := s.invocation(wire.Engineer)
			e.State, e.Status, e.Revision = ended, ready, "during-amendment"
			for index, id := range order {
				err := s.retainChange(&v1.Accounting{Subject: subject(changeKind, id), Explanation: "unchanged"})
				if err != nil {
					t.Fatal(err)
				}
				var offers int
				for _, n := range s.Notices {
					if n.Source == e.Id && n.Recipient == s.change("render").Engineer {
						offers++
					}
				}
				if offers != index || wire.Engineer != e.Id {
					t.Fatal("need both current before offering retained work once", s.Notices, s.Invocations)
				}
			}
		})
	}
}

func TestIncrementalSubmittedInput(t *testing.T) {
	s := assemblyState()
	labels := s.change("labels")
	labels.Commission.Integrates = []string{"wire"}
	s.Generation++
	s.Agreements = append(
		s.Agreements,
		&v1.AgreeRequest{DesignId: "d", Base: "base", ExpectedGeneration: 1, SingleReviewer: true},
	)
	ch := s.change("wire")
	e := s.invocation(ch.Engineer)
	ch.Generation, e.Generation = s.Generation, s.Generation
	s.change("render").Generation = s.Generation
	s.invocation(s.change("render").Engineer).Generation = s.Generation
	ch.Candidate = "original"
	s.Candidates = []*v1.Candidate{{
		Assembler: "wire", Generation: s.Generation, Revision: "submitted-head",
		Submission: &v1.Submission{Id: "original", Changes: []string{"wire"}},
	}}
	e.State, e.Status, e.Revision = ended, ready, "later-head"
	s.engineered(e, time.Time{})
	if len(s.Notices) != 1 {
		t.Fatal(s.Notices)
	}
	got := brief.Notice(s.Design, s.Notices[0])
	if !strings.Contains(got, "submitted-head") || strings.Contains(got, "later-head") {
		t.Fatal("offered a different revision from the one available for assembly", got)
	}
	if err := s.retainChange(
		&v1.Accounting{Subject: subject(changeKind, "labels"), Explanation: "same labels"},
	); err != nil {
		t.Fatal(err)
	}
	for _, n := range s.Notices {
		if n.Recipient == labels.Engineer && strings.Contains(brief.Notice(s.Design, n), "submitted-head") {
			return
		}
	}
	t.Fatal("retained assembler missed the submission", s.Notices)
}

func TestIncrementalUnchangedReturn(t *testing.T) {
	s := assemblyState()
	ch := s.change("wire")
	for _, rev := range []string{"wire-v1", "wire-v1", "wire-v2"} {
		e := s.invocation(ch.Engineer)
		e.State, e.Status, e.Revision = ended, ready, rev
		ch.Revision = rev
		s.available(ch, e)
		s.assign(ch, "assignment returned")
	}
	if len(s.Notices) != 2 {
		t.Fatal("expected one notice for each revision", s.Notices)
	}
}

func TestIncrementalDirectorRoutingContext(t *testing.T) {
	s := assemblyState()
	d := s.enqueue(director, "owner message", "base", subject(designKind, "d"))
	e := s.invocation(s.change("render").Engineer)
	questions := []*v1.Signal{
		{Event: "format", QuestionId: "route-wire", Detail: "Can wire correct Finding null?"},
		{Event: "format", QuestionId: "route-labels", Detail: "Can labels correct Finding casing?"},
	}
	for _, q := range questions {
		if err := s.wait(e, q, false, &v1.ActResponse{Id: q.QuestionId}); err != nil {
			t.Fatal(err)
		}
		s.ask(e, q)
	}
	if len(s.Invocations) != 4 || len(s.Notices) != len(questions) {
		t.Fatal("did not use queued Director", s.Invocations, s.Notices)
	}
	for j, q := range questions {
		for _, text := range []string{brief.Prompt(s.Design, d), brief.Notice(s.Design, s.Notices[j])} {
			if !strings.Contains(text, q.Detail) || !strings.Contains(text, q.QuestionId) {
				t.Error("missing routing question or ID", q.QuestionId)
			}
		}
	}
}
