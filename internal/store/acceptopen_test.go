package store_test

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// acceptOpenDesign and acceptOpenContract are the design and contract the accept-open tests accept, acceptOpenSibling
// a second contract of that design, and acceptOpenOtherDesign and acceptOpenOtherContract a design and contract apart
// from them.
const (
	acceptOpenDesign        = "orrery-5e6f7a8/design-accept-open"
	acceptOpenContract      = "orrery-5e6f7a8/contract-accept-open"
	acceptOpenSibling       = "orrery-5e6f7a8/contract-accept-sibling"
	acceptOpenOtherDesign   = "orrery-5e6f7a8/design-accept-other"
	acceptOpenOtherContract = "orrery-5e6f7a8/contract-accept-other"
)

// acceptOpenAt is the second the accept-open tests accept at, and acceptOpenAnsweredAt the second they answer a
// question at before an accept.
const (
	acceptOpenAt         int64 = 1700004000
	acceptOpenAnsweredAt int64 = 1700003900
)

// acceptOpenSession is the sessions row id that accepts in the accept-open tests.
const acceptOpenSession = "orrery-9"

// acceptOpenWords is what the accept-open tests' accepts say.
const acceptOpenWords = "Accept with the named items open"

// acceptOpenMaker is the maker the accept-open tests accept as: the owner in the conversation, with what they said.
func acceptOpenMaker() store.StageMaker {
	return store.StageMaker{Kind: store.StageMakerOwnerConversation, Quote: "Synthetic owner words."}
}

// acceptOpenRecords is what the accept-open tests read of a contract and of a design: the contract's states, the
// design's dispositions and the design's questions.
type acceptOpenRecords struct {
	States       []store.ContractStateChange
	Dispositions []store.DesignDisposition
	Questions    []store.DesignQuestion
}

// readAcceptOpenRecords returns what contract and design hold, read from s.
func readAcceptOpenRecords(t *testing.T, s *store.Store, contract, design string) acceptOpenRecords {
	t.Helper()
	ctx := t.Context()
	record, err := s.Contract(ctx, contract)
	if err != nil {
		t.Fatalf("Contract %s: %v", contract, err)
	}
	dispositions, err := s.DesignDispositions(ctx, design)
	if err != nil {
		t.Fatalf("DesignDispositions %s: %v", design, err)
	}
	questions, err := s.DesignQuestions(ctx, design)
	if err != nil {
		t.Fatalf("DesignQuestions %s: %v", design, err)
	}
	return acceptOpenRecords{States: record.States, Dispositions: dispositions, Questions: questions}
}

// requireUnchangedAcceptOpen fails the test unless contract and design hold the records before.
func requireUnchangedAcceptOpen(t *testing.T, s *store.Store, contract, design string, before acceptOpenRecords) {
	t.Helper()
	if got := readAcceptOpenRecords(t, s, contract, design); !reflect.DeepEqual(got, before) {
		t.Fatalf("records after the refused accept = %+v, want %+v", got, before)
	}
}

// createAcceptOpenDesign creates design, whose conversation is contractWriter.
func createAcceptOpenDesign(t *testing.T, s *store.Store, design string) {
	t.Helper()
	if err := s.CreateDesign(t.Context(), store.Design{
		ID: design, Title: "Synthetic design", Conversation: contractWriter, Created: time.Unix(contractProposedAt, 0),
	}); err != nil {
		t.Fatalf("CreateDesign %s: %v", design, err)
	}
}

// proposeAcceptOpenContract proposes contract in design by contractWriter. When revised is true it revises the contract
// so every decision is answered, which leaves it ready to accept.
func proposeAcceptOpenContract(t *testing.T, s *store.Store, design, contract string, revised bool) {
	t.Helper()
	ctx := t.Context()
	proposal := syntheticProposal(contractWriter, contractProposedAt)
	if err := s.ProposeContractInDesign(ctx, design, contract, proposal); err != nil {
		t.Fatalf("ProposeContractInDesign %s: %v", contract, err)
	}
	if !revised {
		return
	}
	if err := s.ReviseContract(ctx, contract, contractRevision(2, contractWriter, contractProposedAt+30)); err != nil {
		t.Fatalf("ReviseContract %s: %v", contract, err)
	}
}

// askAcceptOpenQuestion asks design a question about contract, and returns the seq the question is numbered.
func askAcceptOpenQuestion(t *testing.T, s *store.Store, design, contract string) int64 {
	t.Helper()
	asked, err := s.AskDesignQuestion(t.Context(), store.DesignQuestion{
		Design: design, Contract: contract, Text: "Synthetic question?",
		Options: []string{"yes", "no"}, Recommendation: "yes", Asker: contractWriter,
		Asked: time.Unix(contractProposedAt, 0), Reason: "Synthetic reason.",
	})
	if err != nil {
		t.Fatalf("AskDesignQuestion %s: %v", design, err)
	}
	return asked.Seq
}

// acceptOpenPriorDisposition returns the adopted disposition of item that the accept-open tests store on design before
// an accept. It is numbered 1, the first disposition of its design.
func acceptOpenPriorDisposition(design, item string) store.DesignDisposition {
	return store.DesignDisposition{
		Design: design, Seq: 1, Item: item, Disposition: store.DispositionAdopted, Reason: "Synthetic adoption.",
		Maker: store.StageMaker{Kind: store.StageMakerOwnerServe}, At: time.Unix(contractProposedAt, 0),
	}
}

// addAcceptOpenDisposition stores the adopted disposition of item on design.
func addAcceptOpenDisposition(t *testing.T, s *store.Store, design, item string) {
	t.Helper()
	if err := s.AddDesignDisposition(t.Context(), acceptOpenPriorDisposition(design, item)); err != nil {
		t.Fatalf("AddDesignDisposition %s of %s: %v", item, design, err)
	}
}

// acceptOpenChange returns the accept the accept-open tests make of acceptOpenContract, naming items and questions of
// acceptOpenDesign open and discovery accepted without a counted pass.
func acceptOpenChange(items []string, questions []int64) store.ContractChange {
	return store.ContractChange{
		Session: acceptOpenSession, Words: acceptOpenWords, At: acceptOpenAt, Maker: acceptOpenMaker(),
		Open: store.AcceptedOpen{Design: acceptOpenDesign, Items: items, Questions: questions, Discovery: true},
	}
}

// TestStoreAcceptNamesWhatIsOpen checks that an accept stores what it names open: the accepted state keeps the open
// set, each named item gets an accepted_as_risk disposition of its design, each named question is closed by the
// accept, and a refused accept stores none of it.
func TestStoreAcceptNamesWhatIsOpen(t *testing.T) {
	t.Parallel()

	t.Run("records_named_items_questions_and_discovery_with_the_accepted_state", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		s, _ := openEpicCallStore(t)
		createAcceptOpenDesign(t, s, acceptOpenDesign)
		addAcceptOpenDisposition(t, s, acceptOpenDesign, "I0")
		proposeAcceptOpenContract(t, s, acceptOpenDesign, acceptOpenContract, true)
		first := askAcceptOpenQuestion(t, s, acceptOpenDesign, acceptOpenContract)
		second := askAcceptOpenQuestion(t, s, acceptOpenDesign, acceptOpenContract)

		if err := s.AcceptContract(ctx, acceptOpenContract,
			acceptOpenChange([]string{"I1", "I2"}, []int64{first, second})); err != nil {
			t.Fatalf("AcceptContract: %v", err)
		}

		got := readAcceptOpenRecords(t, s, acceptOpenContract, acceptOpenDesign)
		proposal := syntheticProposal(contractWriter, contractProposedAt)
		wantStates := []store.ContractStateChange{
			contractStateOf(store.ContractProposed, 1, contractWriter, proposal.Words, contractProposedAt),
			{
				State:   store.ContractAccepted,
				Version: 2,
				Session: acceptOpenSession,
				Words:   acceptOpenWords,
				At:      acceptOpenAt,
				Maker:   acceptOpenMaker(),
				Open: store.AcceptedOpen{
					Items:     []string{"I1", "I2"},
					Questions: []int64{first, second},
					Discovery: true,
				},
			},
		}
		if !reflect.DeepEqual(got.States, wantStates) {
			t.Fatalf("States after the accept = %+v, want %+v", got.States, wantStates)
		}
		wantDispositions := []store.DesignDisposition{
			acceptOpenPriorDisposition(acceptOpenDesign, "I0"),
			{
				Design: acceptOpenDesign, Seq: 2, Item: "I1", Disposition: store.DispositionAcceptedAsRisk,
				Reason: acceptOpenWords, Maker: acceptOpenMaker(), Session: acceptOpenSession,
				At: time.Unix(acceptOpenAt, 0),
			},
			{
				Design: acceptOpenDesign, Seq: 3, Item: "I2", Disposition: store.DispositionAcceptedAsRisk,
				Reason: acceptOpenWords, Maker: acceptOpenMaker(), Session: acceptOpenSession,
				At: time.Unix(acceptOpenAt, 0),
			},
		}
		if !reflect.DeepEqual(got.Dispositions, wantDispositions) {
			t.Fatalf("Dispositions after the accept = %+v, want %+v", got.Dispositions, wantDispositions)
		}
		if len(got.Questions) != 2 {
			t.Fatalf("Questions after the accept = %+v, want the two questions", got.Questions)
		}
		for _, question := range got.Questions {
			if question.Answer != acceptOpenWords || question.ClosedBy != store.QuestionClosedByAccept ||
				question.Maker != acceptOpenMaker() || question.Answerer != acceptOpenSession ||
				!question.Answered.Equal(time.Unix(acceptOpenAt, 0)) || question.Accepted || question.Place != "" {
				t.Fatalf("question %d after the accept = %+v, want closed by the accept", question.Seq, question)
			}
		}
	})

	t.Run("refused_accept_records_nothing", func(t *testing.T) {
		t.Parallel()
		t.Run("contract_not_proposed", func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			s, _ := openEpicCallStore(t)
			createAcceptOpenDesign(t, s, acceptOpenDesign)
			proposeAcceptOpenContract(t, s, acceptOpenDesign, acceptOpenContract, true)
			question := askAcceptOpenQuestion(t, s, acceptOpenDesign, acceptOpenContract)
			if err := s.AcceptContract(ctx, acceptOpenContract, store.ContractChange{
				Session: acceptOpenSession, Words: acceptOpenWords, At: acceptOpenAt, Maker: acceptOpenMaker(),
			}); err != nil {
				t.Fatalf("AcceptContract: %v", err)
			}
			before := readAcceptOpenRecords(t, s, acceptOpenContract, acceptOpenDesign)

			err := s.AcceptContract(ctx, acceptOpenContract,
				acceptOpenChange([]string{"I1"}, []int64{question}))
			if !errors.Is(err, store.ErrContractState) {
				t.Fatalf("AcceptContract of an accepted contract = %v, want ErrContractState", err)
			}
			requireUnchangedAcceptOpen(t, s, acceptOpenContract, acceptOpenDesign, before)
		})
		t.Run("open_decision", func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			s, _ := openEpicCallStore(t)
			createAcceptOpenDesign(t, s, acceptOpenDesign)
			proposeAcceptOpenContract(t, s, acceptOpenDesign, acceptOpenContract, false)
			question := askAcceptOpenQuestion(t, s, acceptOpenDesign, acceptOpenContract)
			before := readAcceptOpenRecords(t, s, acceptOpenContract, acceptOpenDesign)

			err := s.AcceptContract(ctx, acceptOpenContract,
				acceptOpenChange([]string{"I1"}, []int64{question}))
			if !errors.Is(err, store.ErrOpenDecisions) {
				t.Fatalf("AcceptContract with an open decision = %v, want ErrOpenDecisions", err)
			}
			requireUnchangedAcceptOpen(t, s, acceptOpenContract, acceptOpenDesign, before)
		})
	})

	t.Run("a_question_answered_since_refuses_the_whole_write", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		s, _ := openEpicCallStore(t)
		createAcceptOpenDesign(t, s, acceptOpenDesign)
		proposeAcceptOpenContract(t, s, acceptOpenDesign, acceptOpenContract, true)
		first := askAcceptOpenQuestion(t, s, acceptOpenDesign, acceptOpenContract)
		second := askAcceptOpenQuestion(t, s, acceptOpenDesign, acceptOpenContract)
		if _, err := s.AnswerDesignQuestion(ctx, store.DesignQuestion{
			Design: acceptOpenDesign, Seq: second, Answer: "Yes", Accepted: true,
			Maker: store.StageMaker{Kind: store.StageMakerOwnerServe}, Answered: time.Unix(acceptOpenAnsweredAt, 0),
		}); err != nil {
			t.Fatalf("AnswerDesignQuestion: %v", err)
		}
		before := readAcceptOpenRecords(t, s, acceptOpenContract, acceptOpenDesign)

		err := s.AcceptContract(ctx, acceptOpenContract,
			acceptOpenChange([]string{"I1"}, []int64{first, second}))
		if !errors.Is(err, store.ErrQuestionAnswered) {
			t.Fatalf("AcceptContract with an answered question = %v, want ErrQuestionAnswered", err)
		}
		requireUnchangedAcceptOpen(t, s, acceptOpenContract, acceptOpenDesign, before)
	})

	t.Run("leaves_other_contracts_items_and_questions", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		s, _ := openEpicCallStore(t)
		createAcceptOpenDesign(t, s, acceptOpenDesign)
		createAcceptOpenDesign(t, s, acceptOpenOtherDesign)
		proposeAcceptOpenContract(t, s, acceptOpenDesign, acceptOpenContract, true)
		proposeAcceptOpenContract(t, s, acceptOpenDesign, acceptOpenSibling, false)
		proposeAcceptOpenContract(t, s, acceptOpenOtherDesign, acceptOpenOtherContract, true)
		question := askAcceptOpenQuestion(t, s, acceptOpenDesign, acceptOpenContract)
		siblingQuestion := askAcceptOpenQuestion(t, s, acceptOpenDesign, acceptOpenSibling)
		askAcceptOpenQuestion(t, s, acceptOpenOtherDesign, acceptOpenOtherContract)
		addAcceptOpenDisposition(t, s, acceptOpenOtherDesign, "I1")

		otherBefore := readAcceptOpenRecords(t, s, acceptOpenOtherContract, acceptOpenOtherDesign)
		siblingBefore, err := s.Contract(ctx, acceptOpenSibling)
		if err != nil {
			t.Fatalf("Contract %s: %v", acceptOpenSibling, err)
		}
		siblingQuestionBefore, err := s.DesignQuestion(ctx, acceptOpenDesign, siblingQuestion)
		if err != nil {
			t.Fatalf("DesignQuestion %d: %v", siblingQuestion, err)
		}

		if err = s.AcceptContract(ctx, acceptOpenContract,
			acceptOpenChange([]string{"I1"}, []int64{question})); err != nil {
			t.Fatalf("AcceptContract: %v", err)
		}

		otherAfter := readAcceptOpenRecords(t, s, acceptOpenOtherContract, acceptOpenOtherDesign)
		if !reflect.DeepEqual(otherAfter, otherBefore) {
			t.Fatalf("other design's records after the accept = %+v, want %+v", otherAfter, otherBefore)
		}
		siblingAfter, err := s.Contract(ctx, acceptOpenSibling)
		if err != nil {
			t.Fatalf("Contract %s: %v", acceptOpenSibling, err)
		}
		if !reflect.DeepEqual(siblingAfter.States, siblingBefore.States) {
			t.Fatalf("sibling states after the accept = %+v, want %+v", siblingAfter.States, siblingBefore.States)
		}
		siblingQuestionAfter, err := s.DesignQuestion(ctx, acceptOpenDesign, siblingQuestion)
		if err != nil {
			t.Fatalf("DesignQuestion %d: %v", siblingQuestion, err)
		}
		if !reflect.DeepEqual(siblingQuestionAfter, siblingQuestionBefore) {
			t.Fatalf("sibling's question after the accept = %+v, want %+v", siblingQuestionAfter, siblingQuestionBefore)
		}
	})
}
