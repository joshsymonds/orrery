package store

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// These tests cover a directly assigned Change, which has no planner turn. Attention reads it only while it needs
// something, so none of them claims a turn.

// requireListed fails unless Attention's listing of claimEpic is want, and returns its entry.
func requireListed(t *testing.T, s *Store, want bool, when string) EpicAttention {
	t.Helper()
	rows, err := s.Attention(t.Context())
	if err != nil {
		t.Fatalf("%s: Attention: %v", when, err)
	}
	var found EpicAttention
	for _, row := range rows {
		if row.Epic == claimEpic {
			found = row
		}
	}
	if listed := found.Epic != ""; listed != want {
		t.Fatalf("%s: Attention lists the Change = %t, want %t", when, listed, want)
	}
	if found.Latest.Seq != 0 {
		t.Fatalf("%s: latest turn = %+v, want none", when, found.Latest)
	}
	return found
}

// attentionExec writes fixture rows that no single store method writes.
func attentionExec(t *testing.T, s *Store, query string, args ...any) {
	t.Helper()
	if _, err := s.fixtureExec(t.Context(), query, args...); err != nil {
		t.Fatalf("fixture: %v", err)
	}
}

// tellAll marks every tell in entry told, as the owner's pass does, possibly before the steerer's pass reads them.
func tellAll(t *testing.T, s *Store, entry EpicAttention) {
	t.Helper()
	if len(entry.Tells) == 0 {
		t.Fatal("no untold tell to mark")
	}
	for _, tell := range entry.Tells {
		if err := s.MarkTellTold(t.Context(), claimEpic, tell.Seq); err != nil {
			t.Fatalf("MarkTellTold: %v", err)
		}
	}
}

func TestAttentionTurnlessQuestionAndItsNotice(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	createEpic(t, s, fullEpic(claimEpic))
	requireListed(t, s, false, "nothing needed")

	attentionExec(t, s,
		`INSERT INTO epic_questions (epic, seq, turn, text, label) VALUES ($1, 1, 0, 'Which?', 'which')`, claimEpic)
	if _, err := s.EscalateQuestion(
		t.Context(), claimEpic, 1, "the owner's call", Maker{By: MakerOwner}, claimedAt(),
	); err != nil {
		t.Fatalf("EscalateQuestion: %v", err)
	}
	entry := requireListed(t, s, true, "escalated question")
	if len(entry.Open) != 1 || entry.Open[0].Escalated.IsZero() {
		t.Fatalf("Open = %+v, want the escalated question", entry.Open)
	}

	attentionExec(t, s, `INSERT INTO notice_history (epic, state, title, body, time, alert_id)
		VALUES ($1, 'waiting', 'Which?', 'Which?', 1, 'alert-1')`, claimEpic)
	if err := s.fixtureQueries().SetEpicQuestionAnswered(t.Context(), sqlcgen.SetEpicQuestionAnsweredParams{
		Choice: ChoiceOther, Epic: claimEpic, Seq: 1,
	}); err != nil {
		t.Fatalf("answer question: %v", err)
	}
	requireListed(t, s, true, "answered, with its delivered notice open")
	attentionExec(t, s, `UPDATE notice_history SET cleared = 2 WHERE epic = $1`, claimEpic)
	requireListed(t, s, false, "answered and cleared")

	if err := s.PutNotice(t.Context(), NoticeRow{ID: 1, Epic: claimEpic, State: "waiting"}); err != nil {
		t.Fatalf("PutNotice: %v", err)
	}
	requireListed(t, s, true, "a notice still being routed")
}

func TestAttentionTurnlessStuckResume(t *testing.T) {
	t.Parallel()
	for kind, target := range map[string]string{"epic": claimEpic, "step": "s1"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			s := openEpicStore(t)
			createEpic(t, s, fullEpic(claimEpic))
			step := stepAddOf("s1")
			step.Epic = claimEpic
			applyDue(t, s, step)
			attentionExec(
				t,
				s,
				`INSERT INTO due_resumes (id, kind, target, resets, state) VALUES ('d1', $1, $2, 1, 'due')`,
				kind,
				target,
			)
			requireListed(t, s, false, "a due resume that is not stuck")
			attentionExec(t, s, `UPDATE due_resumes SET stuck = 1, told = 1 WHERE id = 'd1'`)
			if entry := requireListed(t, s, true, "a stuck resume"); len(entry.Stuck) != 1 {
				t.Errorf("Stuck = %+v, want the one row", entry.Stuck)
			}
			attentionExec(t, s, `UPDATE due_resumes SET state = 'done' WHERE id = 'd1'`)
			requireListed(t, s, false, "a finished resume")
		})
	}
}

// A discarded prompt loses its mark while the release is still stopped, so a told stop is still read.
func TestAttentionTurnlessReleaseStop(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	startRelease(t, s, releaseSteps())
	releaseStepStop(t, s, "the candidate failed the package gate")
	entry := requireListed(t, s, true, "untold stop")
	if entry.FailedStep == 0 {
		t.Error("FailedStep = 0, want the step that failed")
	}
	tellAll(t, s, entry)
	if entry = requireListed(t, s, true, "told stop"); entry.ReleaseStop == nil {
		t.Error("ReleaseStop = nil while the release is stopped")
	}
}

// A shipped Change is read until its steerer hears of the end. After that it costs no reads, even while the owner has
// not opened the notice of its ending.
func TestAttentionTurnlessShippedIsReadUntilItsSteererHears(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	addHeardSession(t, s, "working")
	row := fullEpic(claimEpic)
	row.Steerer = heardSession
	createEpic(t, s, row)
	if err := s.EndEpic(t.Context(), claimEpic, phaseDone, "delivered", nil, claimedAt()); err != nil {
		t.Fatalf("EndEpic: %v", err)
	}
	attentionExec(t, s, `INSERT INTO notice_history (epic, state, title, body, time, alert_id)
		VALUES ($1, 'waiting', 'Done', 'delivered', 1, 'alert-1')`, claimEpic)
	tellAll(t, s, requireListed(t, s, true, "untold ending"))

	requireListed(t, s, true, "end not yet sent to the steerer")
	attentionExec(t, s, `UPDATE sessions SET state = $1 WHERE id = $2`, stateStopped, heardSession)
	requireListed(t, s, false, "a stopped steerer, which is sent nothing")
	attentionExec(t, s, `UPDATE sessions SET state = 'working' WHERE id = $1`, heardSession)
	requireListed(t, s, true, "the steerer running again")
	if err := s.MarkCallerEvent(
		t.Context(), EpicPhaseEvent(claimEpic, phaseDone), heardSession, claimedAt(),
	); err != nil {
		t.Fatalf("MarkCallerEvent: %v", err)
	}
	requireListed(t, s, false, "end sent to the steerer")
}
