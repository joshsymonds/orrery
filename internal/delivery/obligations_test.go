package delivery

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/delivery/brief"
	"github.com/joshsymonds/orrery/internal/delivery/workspace"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

func sampleState() *state {
	return &state{
		Design: &v1.Design{
			Generation: 1,
			Agreements: []*v1.AgreeRequest{{DesignId: "d", Base: "base"}},
			Execution:  active,
		},
		id: "d",
	}
}

func TestReplacementRetiresQueuedResponsibility(t *testing.T) {
	s := sampleState()
	ch := &v1.Change{Commission: &v1.Commission{Id: "render"}, Generation: 1}
	s.Changes = []*v1.Change{ch}
	s.assign(ch, "commission")
	first := s.invocation(ch.Engineer)
	s.assign(ch, "replacement")
	if first.State == queued {
		t.Fatal("superseded work still pending")
	}
}

func TestBlockedEngineerHandoff(t *testing.T) {
	s := sampleState()
	ch := &v1.Change{Commission: &v1.Commission{Id: "render"}, Generation: 1, Candidate: "fixed"}
	s.Changes = []*v1.Change{ch}
	// Newer Changes fill the ordinary brief before the first Engineer returns.
	for _, id := range strings.Fields("one two three four five six seven eight") {
		s.Changes = append(s.Changes, &v1.Change{Commission: &v1.Commission{Id: id}, Generation: 1})
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	repo := t.TempDir()
	roleGit(t, repo, "init", "-q")
	roleGit(t, repo, "config", "user.name", "Example")
	roleGit(t, repo, "config", "user.email", "test@example.test")
	roleGit(t, repo, "commit", "--allow-empty", "-qm", "base")
	s.agreement().Repository = repo
	s.agreement().Base = strings.TrimSpace(roleGit(t, repo, "rev-parse", "HEAD"))
	ch.Commission.Owned = []string{"list"}
	s.assign(ch, "commission")
	e := s.invocation(ch.Engineer)
	e.State, e.Workspace = running, filepath.Join(t.TempDir(), "work")
	if err := workspace.Checkout(t.Context(), repo, e.Workspace, e.Base); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.Workspace, "list"), []byte("[]"), 0600); err != nil {
		t.Fatal(err)
	}
	roleGit(t, e.Workspace, "add", "list")
	roleGit(t, e.Workspace, "commit", "-qm", "render")
	head := strings.TrimSpace(roleGit(t, e.Workspace, "rev-parse", "HEAD"))
	s.Observations = []*v1.Observation{{Id: "partial", Actor: e.Id, Revision: head}}
	s.Candidates = []*v1.Candidate{{
		Submission: &v1.Submission{Id: "fixed", Changes: []string{"render"}}, Revision: head, Generation: 1,
	}}
	r := s.enqueue(reviewer, "candidate", head, subject(candidateKind, "fixed"))
	r.State = running
	s.Reviews = []*v1.Review{{Candidate: "fixed", Generation: 1, Execution: r.Id}}
	const summary = "Focused checks passed. Load check timed out. Cause unclear. Need idle capacity."
	row := store.StepRow{End: "returned", Status: blocked,
		Result: `{"status":"blocked","summary":"` + summary + `"}`}
	if err := s.recordReturn(t.Context(), e, row); err != nil {
		t.Fatal(err)
	}
	c := &Controller{now: time.Now}
	c.end(t.Context(), s, e, row)
	if len(s.Invocations) != 3 || s.Invocations[2].Role != director || len(s.Notices) != 0 {
		t.Fatal("expected one Director handoff", s.Invocations, s.Notices)
	}
	if err := workspace.Remove(t.Context(), repo, e.Workspace); err != nil {
		t.Fatal(err)
	}
	data, err := proto.Marshal(s.Design)
	if err != nil {
		t.Fatal(err)
	}
	s = sampleState()
	if err := proto.Unmarshal(data, s.Design); err != nil {
		t.Fatal(err)
	}
	if s.Changes[0].Phase != blocked || s.Changes[0].Revision != head ||
		s.Observations[0].Revision != head || !s.current(s.Candidates[0]) ||
		s.reviewAccepted(s.Candidates[0]) || s.invocation(r.Id).State != running {
		t.Fatal("handoff lost work, interrupted Review or certified a blocked Candidate", s.Design)
	}
	d := s.Invocations[2]
	prompt := brief.Prompt(s.Design, d)
	if strings.Count(prompt, summary) != 1 || !strings.Contains(prompt, "retained "+head) {
		t.Fatal("Director lost the blocked return", prompt)
	}
	// A Director ending the turn does not itself repeat the work.
	c.end(t.Context(), s, d, store.StepRow{End: "returned"})
	if len(s.Invocations) != 3 || s.Changes[0].Engineer != e.Id {
		t.Fatal("reissued without a decision")
	}
	// After capacity returns, an explicit retry keeps the commit and Review.
	if err := s.retry(e.Id); err != nil {
		t.Fatal(err)
	}
	if s.retry(e.Id) == nil || len(s.Invocations) != 4 || s.Invocations[3].Base != head || len(s.Reviews) != 1 {
		t.Fatal("lost or duplicated resumed work", s.Invocations)
	}
}

func TestAnsweredWaitCannotReplaceTheRetry(t *testing.T) {
	s := sampleState()
	i := s.enqueue(implementer, "assignment", "base", subject(assignmentKind, "test"))
	a := &v1.Assignment{Brief: &v1.Delegate{Id: "test"}, Change: "render", Execution: i.Id}
	s.Assignments = []*v1.Assignment{a}
	if s.authorized(i) {
		t.Fatal("unattached Assignment has authority")
	}
	s.Changes = []*v1.Change{{Commission: &v1.Commission{Id: "render"}, Generation: 1}}
	if err := s.wait(i, &v1.Signal{Event: "device", Detail: "needed"}, false, new(v1.ActResponse)); err != nil {
		t.Fatal(err)
	}
	i.State = ended
	i.Status = blocked
	if err := s.retry(i.Id); err != nil {
		t.Fatal(err)
	}
	current := a.Execution
	if err := s.signal(&v1.Signal{Event: "device", Detail: "ready"}); err != nil {
		t.Fatal(err)
	}
	if a.Execution != current || len(s.Invocations) != 2 {
		t.Fatal("wait duplicated authority")
	}
}

func TestEveryRoutedCorrectionReachesItsEngineer(t *testing.T) {
	for _, status := range []string{"accepted", "changes_requested"} {
		t.Run(status, func(t *testing.T) {
			s := sampleState()
			s.Agreements[0].Destinations = []string{"/destination"}
			k := &v1.Candidate{
				Submission: &v1.Submission{Id: "combination", Changes: []string{"one", "two"}},
				Revision:   "candidate",
				Generation: 1,
			}
			s.Candidates = []*v1.Candidate{k}
			r := s.enqueue(reviewer, "candidate", k.Revision, subject(candidateKind, k.Submission.Id))
			for _, id := range k.Submission.Changes {
				ch := &v1.Change{Generation: 1, Commission: &v1.Commission{Id: id}, Candidate: k.Submission.Id}
				s.Changes = append(s.Changes, ch)
				s.assign(ch, "commission")
				s.invocation(ch.Engineer).State = ended
				s.Findings = append(s.Findings, &v1.Finding{Id: id, Actor: r.Id, Generation: 1})
				if err := s.correct(r, &v1.Correction{Change: id, Finding: id}); err != nil {
					t.Fatal(err)
				}
			}
			r.Status = status
			s.Reviews = []*v1.Review{{Generation: 1, Execution: r.Id, Candidate: k.Submission.Id}}
			s.recordOutcome(r)
			s.reviewed(r)
			if len(s.Releases) != 0 {
				t.Error("published over explicit corrections")
			}
			for _, ch := range s.Changes {
				if s.invocation(ch.Engineer).State != queued || ch.Candidate != "" {
					t.Error("missing correction", ch.Commission.Id)
				}
			}
		})
	}
}

func TestReviewCauseDoesNotSelectTools(t *testing.T) {
	s := sampleState()
	i := s.enqueue(reviewer, "specialist", "base", subject(candidateKind, "fixed"))
	if protocol.DeliveryRoleHint(i.Id) != reviewer {
		t.Fatalf("lead Reviewer has %s tools", protocol.DeliveryRoleHint(i.Id))
	}
}

func TestRetainUsesLateCommit(t *testing.T) {
	s := sampleState()
	ch := &v1.Change{Commission: &v1.Commission{Id: "render"}, Generation: 1}
	s.Changes = []*v1.Change{ch}
	s.assign(ch, "commission")
	i := s.invocation(ch.Engineer)
	s.Agreements = append(s.Agreements, s.agreement())
	s.Generation++
	i.State, i.Status, i.Revision = ended, ready, "late"
	if err := s.retainChange(&v1.Accounting{Subject: i.Subject, Explanation: "still relevant"}); err != nil {
		t.Fatal(err)
	}
	if next := s.invocation(ch.Engineer); next.Base != "late" {
		t.Fatal("lost retained base", next.Base)
	}
}
