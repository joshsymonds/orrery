package delivery

import (
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// An answer can arrive after the Reviewer sends its return but before the
// controller records it. Only an unread answer can justify a later wake.
func TestReviewerAnswerCrossesReturn(t *testing.T) {
	for _, disposition := range []string{"unread", "consumed", "stopped", "upgrade"} {
		t.Run(disposition, func(t *testing.T) {
			s := sampleState()
			s.Agreements[0].SingleReviewer = disposition != "upgrade"
			s.Agreements[0].Checks = []string{"test"}
			k := &v1.Candidate{Generation: 1, Submission: &v1.Submission{Id: "fixed"}, Revision: "rev"}
			s.Candidates = []*v1.Candidate{k}
			sub := subject(candidateKind, "fixed")
			i := s.enqueue(reviewer, "candidate", k.Revision, sub)
			i.State = running
			r := &v1.Review{Candidate: "fixed", Generation: 1, Execution: i.Id}
			s.Reviews = []*v1.Review{r}
			record := func(id string, code int32) {
				k.Checks = []string{id}
				s.Observations = append(s.Observations, &v1.Observation{
					Id: id, Actor: "controller", Generation: 1, Revision: k.Revision,
					ExitCode: proto.Int32(code), Evidence: &v1.Evidence{Subject: sub},
				})
			}
			record("check/fixed/0", 1)
			k.RetryCheck = k.Checks[0]
			w := &v1.Dependency{Recipient: i.Id, Reason: &v1.Signal{QuestionId: "q", Event: "window"}}
			s.Waits = []*v1.Dependency{w}
			answer := &v1.Signal{QuestionId: "q", Event: "window", Detail: "Retry now"}
			s.Signals = []*v1.Signal{answer}
			s.match(w, answer)
			if disposition == "consumed" {
				s.Notices[0].DeliveredTo = i.Id
			}
			i.State, i.Status = ended, inconclusive
			r.Conclusion = v1.Conclusion_CONCLUSION_INCONCLUSIVE
			s.resumeAnswered(i)
			k.RetryCheck = ""
			record("check/fixed/0/1", 1)
			s.offer(k)
			if len(s.Reviews) != 1 {
				t.Fatal("Review restarted during a retry or after another failure")
			}
			i.Stopped = disposition == "stopped"
			record("check/fixed/0/2", 0)
			s.offer(k)
			s.offer(k)
			if disposition == "upgrade" && (len(s.Invocations) != 2 || s.Invocations[1].Role != director ||
				w.Recipient != s.Invocations[1].Id) {
				t.Fatal("expected one handoff to the Director", s.Invocations)
			}
			want := 1
			if disposition == "unread" {
				want++
			}
			if len(s.Reviews) != want {
				t.Fatalf("got %d Reviews, want %d", len(s.Reviews), want)
			}
		})
	}
}
