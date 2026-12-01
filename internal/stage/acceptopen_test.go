package stage

import (
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/store"
)

// requireAcceptingRefusal fails the test unless AcceptCheck of contract with accepting refuses it as a failed
// precondition whose text contains message, and returns the zero AcceptedOpen.
func requireAcceptingRefusal(
	t *testing.T, fx stageResearchFixture, contract string, accepting []string, message string,
) {
	t.Helper()
	open, err := fx.service.AcceptCheck(t.Context(), contract, accepting)
	requireLedgerRefusal(t, err, connect.CodeFailedPrecondition, message)
	if !open.IsZero() {
		t.Fatalf("AcceptCheck of %s accepting %v refused with %+v, want the zero AcceptedOpen", contract, accepting, open)
	}
}

// requireAcceptedOpen fails the test unless AcceptCheck of contract with accepting returns want and no error.
func requireAcceptedOpen(
	t *testing.T, fx stageResearchFixture, contract string, accepting []string, want store.AcceptedOpen,
) {
	t.Helper()
	got, err := fx.service.AcceptCheck(t.Context(), contract, accepting)
	if err != nil {
		t.Fatalf("AcceptCheck of %s accepting %v: %v, want accepted", contract, accepting, err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("AcceptCheck of %s accepting %v = %+v, want %+v", contract, accepting, got, want)
	}
}

// closeQuestionByAccept marks question seq of design stageDesign closed by the owner's accept, in the store file at
// path, the way the accept will close a question; the Store has no writer for it yet.
func closeQuestionByAccept(t *testing.T, path string, seq int64) {
	t.Helper()
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatalf("open store file: %v", err)
	}
	_, execErr := db.ExecContext(t.Context(),
		`UPDATE design_questions SET closed_by = ? WHERE design = ? AND seq = ?`,
		store.QuestionClosedByAccept, stageDesign, seq)
	if err = errors.Join(execErr, db.Close()); err != nil {
		t.Fatalf("close question %d by accept: %v", seq, err)
	}
}

func TestAcceptCheckAcceptNamesWhatIsOpen(t *testing.T) {
	t.Parallel()

	t.Run("lists_every_open_thing_together_with_its_tool", func(t *testing.T) {
		t.Parallel()
		fx, _ := newStageAcceptFixture(t)
		first := askAcceptQuestion(t, fx, acceptContract)
		second := askAcceptQuestion(t, fx, "")
		other := askAcceptQuestion(t, fx, acceptOther)

		// With no counted discovery, the discovery is the first thing open, with design_steelman as its tool.
		_, err := fx.service.AcceptCheck(t.Context(), acceptContract, nil)
		requireLedgerRefusal(t, err, connect.CodeFailedPrecondition, "design_steelman runs the discovery pass")
		requireLedgerRefusal(t, err, connect.CodeFailedPrecondition,
			fmt.Sprintf("Q%d is unanswered and names contract %s; design_answer answers it", first, acceptContract))
		requireLedgerRefusal(t, err, connect.CodeFailedPrecondition,
			fmt.Sprintf("Q%d is unanswered and names no contract; design_answer answers it", second))
		if strings.Contains(err.Error(), fmt.Sprintf("Q%d is", other)) {
			t.Fatalf("refusal %v names Q%d, a question of %s, which does not count", err, other, acceptOther)
		}

		seedLedgerStep(t, fx, ledgerDiscovery, store.StepDiscovery, acceptDiscoveryReturn(t,
			ledgerFinding("S1", acceptContract), ledgerFinding("S2", acceptOther)))
		_, err = fx.service.AcceptCheck(t.Context(), acceptContract, nil)
		requireLedgerRefusal(t, err, connect.CodeFailedPrecondition,
			"item S1 is open and names contract "+acceptContract+"; design_dispose stores its disposition")
		requireLedgerRefusal(t, err, connect.CodeFailedPrecondition,
			fmt.Sprintf("Q%d is unanswered and names contract %s; design_answer answers it", first, acceptContract))
		requireLedgerRefusal(t, err, connect.CodeFailedPrecondition,
			fmt.Sprintf("Q%d is unanswered and names no contract; design_answer answers it", second))
		if strings.Contains(err.Error(), "design_steelman") || strings.Contains(err.Error(), "S2") {
			t.Fatalf("refusal %v names the discovery or S2, which are no longer open for %s", err, acceptContract)
		}
	})

	t.Run("accepting_exactly_what_is_open_returns_it", func(t *testing.T) {
		t.Parallel()
		fx, _ := newStageAcceptFixture(t)
		seedLedgerStep(t, fx, ledgerDiscovery, store.StepDiscovery, acceptDiscoveryReturn(t,
			ledgerFinding("S1", acceptContract), ledgerFinding("S2", acceptContract),
			ledgerFinding("S3", acceptOther)))
		first := askAcceptQuestion(t, fx, acceptContract)
		second := askAcceptQuestion(t, fx, "")
		askAcceptQuestion(t, fx, acceptOther)

		// A repeated id counts once, and the open items come back in ledger order.
		requireAcceptedOpen(t, fx, acceptContract,
			[]string{"S2", "S1", fmt.Sprintf("Q%d", first), fmt.Sprintf("Q%d", second), "S1"},
			store.AcceptedOpen{
				Design: stageDesign, Items: []string{"S1", "S2"}, Questions: []int64{first, second},
			})

		// With no counted discovery, the discovery is open too, and accepting it names it as discovery.
		pending, _ := newStageAcceptFixture(t)
		seq := askAcceptQuestion(t, pending, acceptContract)
		requireAcceptedOpen(t, pending, acceptContract, []string{"discovery", fmt.Sprintf("Q%d", seq)},
			store.AcceptedOpen{Design: stageDesign, Questions: []int64{seq}, Discovery: true})
	})

	t.Run("a_name_not_open_is_refused_naming_it", func(t *testing.T) {
		t.Parallel()
		fx, path := newStageAcceptFixture(t)
		seedLedgerStep(t, fx, ledgerDiscovery, store.StepDiscovery, acceptDiscoveryReturn(t,
			ledgerFinding("S1", acceptContract), ledgerFinding("S2", acceptOther)))
		askAcceptQuestion(t, fx, acceptContract)

		requireAcceptingRefusal(t, fx, acceptContract, []string{"S9"}, "not open for contract "+acceptContract+": S9")
		// S2 names the other contract, so it is not open for this one, and Q4 is no question of the design.
		requireAcceptingRefusal(t, fx, acceptContract, []string{"S1", "S2", "Q4", "S2"},
			"not open for contract "+acceptContract+": S2, Q4")
		// A contract read as staged 0 is checked by no rule, so no id is open for it.
		const old = "contract-before"
		insertPreMigrationContract(t, path, old)
		requireAcceptingRefusal(t, fx, old, []string{"discovery"}, "not open for contract "+old+": discovery")
	})

	t.Run("accepting_short_of_what_is_open_lists_what_is_left", func(t *testing.T) {
		t.Parallel()
		fx, _ := newStageAcceptFixture(t)
		seedLedgerStep(t, fx, ledgerDiscovery, store.StepDiscovery, acceptDiscoveryReturn(t,
			ledgerFinding("S1", acceptContract), ledgerFinding("S2", acceptContract)))
		seq := askAcceptQuestion(t, fx, acceptContract)

		_, err := fx.service.AcceptCheck(t.Context(), acceptContract, []string{"S1"})
		requireLedgerRefusal(t, err, connect.CodeFailedPrecondition,
			"item S2 is open and names contract "+acceptContract+"; design_dispose stores its disposition")
		requireLedgerRefusal(t, err, connect.CodeFailedPrecondition,
			fmt.Sprintf("Q%d is unanswered and names contract %s; design_answer answers it", seq, acceptContract))
		if strings.Contains(err.Error(), "item S1 is open") {
			t.Fatalf("refusal %v lists S1, which the accept names", err)
		}

		requireAcceptedOpen(t, fx, acceptContract, []string{"S1", "S2", fmt.Sprintf("Q%d", seq)},
			store.AcceptedOpen{Design: stageDesign, Items: []string{"S1", "S2"}, Questions: []int64{seq}})
	})

	t.Run("other_contracts_items_and_questions_do_not_count", func(t *testing.T) {
		t.Parallel()
		fx, _ := newStageAcceptFixture(t)
		seedLedgerStep(t, fx, ledgerDiscovery, store.StepDiscovery, acceptDiscoveryReturn(t,
			ledgerFinding("S1", acceptOther)))
		askAcceptQuestion(t, fx, acceptOther)

		requireAcceptedOpen(t, fx, acceptContract, nil, store.AcceptedOpen{Design: stageDesign})
		requireAcceptingRefusal(t, fx, acceptContract, []string{"S1"}, "not open for contract "+acceptContract+": S1")
		requireAcceptingRefusal(t, fx, acceptContract, []string{"Q1"}, "not open for contract "+acceptContract+": Q1")
	})

	t.Run("design_stage_shows_a_question_closed_by_the_accept", func(t *testing.T) {
		t.Parallel()
		fx, path := newStageAcceptFixture(t)
		seedLedgerStep(t, fx, ledgerDiscovery, store.StepDiscovery, acceptDiscoveryReturn(t))
		closed := askAcceptQuestion(t, fx, acceptContract)
		open := askAcceptQuestion(t, fx, acceptContract)
		closeQuestionByAccept(t, path, closed)

		questions := ledgerStage(t, fx).GetQuestions()
		if len(questions) != 2 || questions[0].GetId() != closed || questions[1].GetId() != open {
			t.Fatalf("stage questions = %v, want %d then %d", questions, closed, open)
		}
		if !questions[0].GetClosedByAccept() || questions[0].GetAnswered() != 0 || questions[0].GetAnswer() != "" {
			t.Fatalf("closed question = %v, want closed by accept and unanswered", questions[0])
		}
		if questions[1].GetClosedByAccept() {
			t.Fatalf("open question = %v, want not closed by accept", questions[1])
		}

		// A question closed by accept is no longer open, so only the open question refuses the accept.
		requireAcceptingRefusal(t, fx, acceptContract, []string{fmt.Sprintf("Q%d", closed)},
			fmt.Sprintf("not open for contract %s: Q%d", acceptContract, closed))
		_, err := fx.service.AcceptCheck(t.Context(), acceptContract, nil)
		requireLedgerRefusal(t, err, connect.CodeFailedPrecondition,
			fmt.Sprintf("Q%d is unanswered and names contract %s", open, acceptContract))
		if strings.Contains(err.Error(), fmt.Sprintf("Q%d is", closed)) {
			t.Fatalf("refusal %v lists Q%d, which the accept closed", err, closed)
		}
		answerAcceptQuestion(t, fx, open)
		requireAcceptedOpen(t, fx, acceptContract, nil, store.AcceptedOpen{Design: stageDesign})
	})
}
