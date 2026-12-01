package enginehost

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"sync"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/store"
)

// acceptOpenDesign is the design the accept-open tests name open things of. It is invented: an accept stores its
// dispositions and closes its questions under the design's id, which no design row has to hold.
const acceptOpenDesign = "synthetic-repo-0a1b2c3/design-accept-open"

// The ids the accept-open tests name open things by, the owner's quote and reason, and the words they refuse.
const (
	acceptOpenItemOne   = "I1"
	acceptOpenItemTwo   = "I2"
	acceptOpenMissing   = "I9"
	acceptOpenDiscovery = "discovery"
	acceptOpenQuote     = "Synthetic owner words."
	acceptOpenReason    = "Synthetic reason."
	acceptOpenDelegate  = "Synthetic delegation."
	acceptOpenBlank     = " \t "
	acceptOpenOrigin    = "synthetic origin failure"
)

// acceptingOwnerOnlyMessage is the refusal of an accept that names open things by a caller that is not the owner.
const acceptingOwnerOnlyMessage = "accepting: the owner names open items in accepting, or design_dispose and " +
	"design_answer settle each first"

// openAcceptCheck is the AcceptCheck of the accept-open tests. It returns the AcceptedOpen that fix sets, or refusal
// when refusal is set, and keeps the accepting of each call. The server calls it, so open and asked are read and
// written under mu.
type openAcceptCheck struct {
	refusal error

	mu    sync.Mutex
	open  store.AcceptedOpen
	asked [][]string
}

// fix sets the AcceptedOpen the check returns from now on.
func (c *openAcceptCheck) fix(open store.AcceptedOpen) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.open = open
}

// check is the AcceptCheck of the Contracts: it records accepting, then returns the fixed AcceptedOpen or the refusal.
func (c *openAcceptCheck) check(_ context.Context, _ string, accepting []string) (store.AcceptedOpen, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.asked = append(c.asked, slices.Clone(accepting))
	if c.refusal != nil {
		return store.AcceptedOpen{}, c.refusal
	}
	return c.open, nil
}

// askedWith returns the accepting of each call the check received, in order.
func (c *openAcceptCheck) askedWith() [][]string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.asked)
}

// startAcceptOpen starts a Contracts server over a store holding the sessions the accept-open tests use. check is the
// server's AcceptCheck, nil for none, and origin its OriginHead, nil for contractTestOriginHead. The store is the
// server's st.
func startAcceptOpen(
	t *testing.T,
	check *openAcceptCheck,
	origin func(context.Context, string) (string, error),
) contractTestServer {
	t.Helper()
	st := epicTestStore(t)
	seedContractSessions(t, st)
	contracts := contractTestContracts(st)
	if check != nil {
		contracts.AcceptCheck = check.check
	}
	if origin != nil {
		contracts.OriginHead = origin
	}
	return startContractServer(t, st, contracts)
}

// acceptOpenQuestionName returns the id a question is named by in accepting, Q followed by its seq.
func acceptOpenQuestionName(seq int64) string {
	return fmt.Sprintf("Q%d", seq)
}

// askAcceptOpenQuestion asks acceptOpenDesign a question about the contract epicServiceID, and returns its seq.
func askAcceptOpenQuestion(t *testing.T, st *store.Store) int64 {
	t.Helper()
	asked, err := st.AskDesignQuestion(t.Context(), store.DesignQuestion{
		Design: acceptOpenDesign, Contract: epicServiceID, Text: "Synthetic question?",
		Options: []string{"Synthetic option one.", "Synthetic option two."}, Recommendation: "Synthetic option one.",
		Asker: contractTestHeadless, Asked: contractTestAt(), Reason: "Synthetic reason.",
	})
	if err != nil {
		t.Fatalf("AskDesignQuestion: %v", err)
	}
	return asked.Seq
}

// acceptNamingOpen sends an accept of epicServiceID with words, maker and accepting from the caller headers set.
func acceptNamingOpen(
	ctx context.Context,
	client enginev1connect.ContractsClient,
	headers func(http.Header),
	words string,
	maker *v1.StageMaker,
	accepting []string,
) error {
	call := connect.NewRequest(&v1.AcceptContractRequest{
		Id: epicServiceID, Words: words, Maker: maker, Accepting: accepting,
	})
	headers(call.Header())
	_, err := client.AcceptContract(ctx, call)
	return err
}

// acceptOpenStored is what the accept-open tests read from the store: the contracts, and the dispositions and questions
// of acceptOpenDesign.
type acceptOpenStored struct {
	contracts    []store.ContractListing
	dispositions []store.DesignDisposition
	questions    []store.DesignQuestion
}

// readAcceptOpenStored returns what the store holds of the contracts and of acceptOpenDesign.
func readAcceptOpenStored(t *testing.T, st *store.Store) acceptOpenStored {
	t.Helper()
	contracts, err := st.Contracts(t.Context())
	if err != nil {
		t.Fatalf("Contracts: %v", err)
	}
	dispositions, err := st.DesignDispositions(t.Context(), acceptOpenDesign)
	if err != nil {
		t.Fatalf("DesignDispositions: %v", err)
	}
	questions, err := st.DesignQuestions(t.Context(), acceptOpenDesign)
	if err != nil {
		t.Fatalf("DesignQuestions: %v", err)
	}
	return acceptOpenStored{contracts: contracts, dispositions: dispositions, questions: questions}
}

// requireNothingStored fails the test unless the store holds before what it holds now.
func requireNothingStored(t *testing.T, st *store.Store, before acceptOpenStored) {
	t.Helper()
	if after := readAcceptOpenStored(t, st); !reflect.DeepEqual(after, before) {
		t.Errorf("refused accept changed the store: %+v, want %+v", after, before)
	}
}

// requireAcceptOpenWrites fails the test unless the store holds, for the accept that named items and question seq open
// with maker in session, one accepted_as_risk disposition of acceptOpenDesign per item, numbered from 1, and the
// question closed by that accept. The words are contractTestAcceptWords and the time is contractTestAt.
func requireAcceptOpenWrites(
	t *testing.T, st *store.Store, items []string, seq int64, maker store.StageMaker, session string,
) {
	t.Helper()
	stored := readAcceptOpenStored(t, st)
	want := make([]store.DesignDisposition, 0, len(items))
	for i, item := range items {
		want = append(want, store.DesignDisposition{
			Design: acceptOpenDesign, Seq: int64(i + 1), Item: item, Disposition: store.DispositionAcceptedAsRisk,
			Reason: contractTestAcceptWords, Maker: maker, Session: session, At: contractTestAt(),
		})
	}
	if !reflect.DeepEqual(stored.dispositions, want) {
		t.Errorf("dispositions = %+v, want %+v", stored.dispositions, want)
	}
	if len(stored.questions) != 1 {
		t.Fatalf("questions = %+v, want the one question", stored.questions)
	}
	question := stored.questions[0]
	if question.Seq != seq || question.ClosedBy != store.QuestionClosedByAccept ||
		question.Answer != contractTestAcceptWords || question.Maker != maker || question.Answerer != session ||
		!question.Answered.Equal(contractTestAt()) {
		t.Errorf("question = %+v, want question %d closed by the accept with maker %+v by %q",
			question, seq, maker, session)
	}
}

// TestAcceptContractAcceptNamesWhatIsOpen checks that an accept naming open things in accepting is made only by the
// owner, that it stores each named item, question and absent discovery with the accepted state, and that each refusal
// stores nothing.
func TestAcceptContractAcceptNamesWhatIsOpen(t *testing.T) {
	t.Parallel()

	t.Run("owner_conversation_naming_what_is_open_records_it_with_the_accepted_state", func(t *testing.T) {
		t.Parallel()
		check := &openAcceptCheck{}
		server := startAcceptOpen(t, check, nil)
		proposeUndecided(t, server)
		seq := askAcceptOpenQuestion(t, server.st)
		check.fix(store.AcceptedOpen{
			Design: acceptOpenDesign, Items: []string{acceptOpenItemOne, acceptOpenItemTwo},
			Questions: []int64{seq}, Discovery: true,
		})
		accepting := []string{acceptOpenItemOne, acceptOpenItemTwo, acceptOpenQuestionName(seq), acceptOpenDiscovery}
		maker := &v1.StageMaker{Kind: store.StageMakerOwnerConversation, Quote: acceptOpenQuote}

		err := acceptNamingOpen(
			t.Context(), server.contracts, headlessCaller, contractTestAcceptWords, maker, accepting,
		)
		if err != nil {
			t.Fatalf("AcceptContract naming what is open: %v", err)
		}
		if got := check.askedWith(); !reflect.DeepEqual(got, [][]string{accepting}) {
			t.Errorf("AcceptCheck asked with %v, want %v", got, [][]string{accepting})
		}
		checkRecordsLeftAcceptStates(t, server, &v1.ContractStateChange{
			State: "accepted", Version: 1, By: "session", Session: contractTestHeadless,
			Words: contractTestAcceptWords, Time: contractHour(0),
			Maker: &v1.StageMaker{Kind: store.StageMakerOwnerConversation, Quote: acceptOpenQuote},
			AcceptedOpen: &v1.ContractAcceptedOpen{
				Items: []string{acceptOpenItemOne, acceptOpenItemTwo}, Questions: []string{acceptOpenQuestionName(seq)},
				Discovery: true,
			},
		})
		requireAcceptOpenWrites(t, server.st, []string{acceptOpenItemOne, acceptOpenItemTwo}, seq,
			store.StageMaker{Kind: store.StageMakerOwnerConversation, Quote: acceptOpenQuote}, contractTestHeadless)
	})

	t.Run("owner_without_session_naming_what_is_open_records_it", func(t *testing.T) {
		t.Parallel()
		check := &openAcceptCheck{}
		server := startAcceptOpen(t, check, nil)
		proposeUndecided(t, server)
		seq := askAcceptOpenQuestion(t, server.st)
		check.fix(store.AcceptedOpen{
			Design: acceptOpenDesign, Items: []string{acceptOpenItemOne}, Questions: []int64{seq},
		})

		err := acceptNamingOpen(t.Context(), server.contracts, ownerCaller, contractTestAcceptWords, nil,
			[]string{acceptOpenItemOne, acceptOpenQuestionName(seq)})
		if err != nil {
			t.Fatalf("AcceptContract by the owner naming what is open: %v", err)
		}
		checkRecordsLeftAcceptStates(t, server, &v1.ContractStateChange{
			State: "accepted", Version: 1, By: "owner", Words: contractTestAcceptWords, Time: contractHour(0),
			Maker: &v1.StageMaker{Kind: store.StageMakerOwnerServe},
			AcceptedOpen: &v1.ContractAcceptedOpen{
				Items: []string{acceptOpenItemOne}, Questions: []string{acceptOpenQuestionName(seq)},
			},
		})
		requireAcceptOpenWrites(t, server.st, []string{acceptOpenItemOne}, seq,
			store.StageMaker{Kind: store.StageMakerOwnerServe}, "")
	})

	t.Run("conversation_maker_giving_accepting_is_refused_and_records_nothing", func(t *testing.T) {
		t.Parallel()
		server := startAcceptOpen(t, &openAcceptCheck{}, nil)
		proposeUndecided(t, server)
		askAcceptOpenQuestion(t, server.st)
		before := readAcceptOpenStored(t, server.st)
		maker := &v1.StageMaker{
			Kind: store.StageMakerConversation, Reason: acceptOpenReason, Delegation: acceptOpenDelegate,
		}

		err := acceptNamingOpen(t.Context(), server.contracts, headlessCaller, contractTestAcceptWords, maker,
			[]string{acceptOpenItemOne})
		wantContractRefusal(t, err, connect.CodePermissionDenied, acceptingOwnerOnlyMessage)
		requireNothingStored(t, server.st, before)
	})

	t.Run("session_caller_naming_no_maker_giving_accepting_is_refused", func(t *testing.T) {
		t.Parallel()
		server := startAcceptOpen(t, &openAcceptCheck{}, nil)
		proposeUndecided(t, server)
		askAcceptOpenQuestion(t, server.st)
		before := readAcceptOpenStored(t, server.st)

		err := acceptNamingOpen(t.Context(), server.contracts, headlessCaller, contractTestAcceptWords, nil,
			[]string{acceptOpenItemOne})
		wantContractRefusal(t, err, connect.CodePermissionDenied, acceptingOwnerOnlyMessage)
		requireNothingStored(t, server.st, before)
	})

	t.Run("blank_words_with_accepting_are_refused", func(t *testing.T) {
		t.Parallel()
		server := startAcceptOpen(t, &openAcceptCheck{}, nil)
		proposeUndecided(t, server)
		askAcceptOpenQuestion(t, server.st)
		before := readAcceptOpenStored(t, server.st)

		err := acceptNamingOpen(t.Context(), server.contracts, ownerCaller, acceptOpenBlank, nil,
			[]string{acceptOpenItemOne})
		wantContractRefusal(t, err, connect.CodeInvalidArgument, "words: blank")
		requireNothingStored(t, server.st, before)
	})

	t.Run("failed_origin_fetch_records_nothing", func(t *testing.T) {
		t.Parallel()
		origin := func(context.Context, string) (string, error) { return "", errors.New(acceptOpenOrigin) }
		check := &openAcceptCheck{}
		server := startAcceptOpen(t, check, origin)
		proposeUndecided(t, server)
		seq := askAcceptOpenQuestion(t, server.st)
		check.fix(store.AcceptedOpen{
			Design: acceptOpenDesign, Items: []string{acceptOpenItemOne}, Questions: []int64{seq},
		})
		before := readAcceptOpenStored(t, server.st)

		err := acceptNamingOpen(t.Context(), server.contracts, ownerCaller, contractTestAcceptWords, nil,
			[]string{acceptOpenItemOne, acceptOpenQuestionName(seq)})
		wantContractRefusal(t, err, connect.CodeFailedPrecondition,
			"base: fetch origin's default branch: "+acceptOpenOrigin)
		requireNothingStored(t, server.st, before)
	})

	t.Run("open_decision_records_nothing", func(t *testing.T) {
		t.Parallel()
		check := &openAcceptCheck{}
		server := startAcceptOpen(t, check, nil)
		seedProposed(t, server)
		seq := askAcceptOpenQuestion(t, server.st)
		check.fix(store.AcceptedOpen{
			Design: acceptOpenDesign, Items: []string{acceptOpenItemOne}, Questions: []int64{seq},
		})
		before := readAcceptOpenStored(t, server.st)

		err := acceptNamingOpen(t.Context(), server.contracts, ownerCaller, contractTestAcceptWords, nil,
			[]string{acceptOpenItemOne, acceptOpenQuestionName(seq)})
		wantContractRefusal(t, err, connect.CodeFailedPrecondition,
			"decisions: contract "+epicServiceID+": contract has unanswered decisions: D1")
		requireNothingStored(t, server.st, before)
	})

	t.Run("accept_check_refusal_records_nothing", func(t *testing.T) {
		t.Parallel()
		check := &openAcceptCheck{
			refusal: errors.New("accept: not open for contract " + epicServiceID + ": " + acceptOpenMissing),
		}
		server := startAcceptOpen(t, check, nil)
		proposeUndecided(t, server)
		askAcceptOpenQuestion(t, server.st)
		before := readAcceptOpenStored(t, server.st)

		err := acceptNamingOpen(t.Context(), server.contracts, ownerCaller, contractTestAcceptWords, nil,
			[]string{acceptOpenMissing})
		wantContractRefusal(t, err, connect.CodeFailedPrecondition,
			"accept: not open for contract "+epicServiceID+": "+acceptOpenMissing)
		requireNothingStored(t, server.st, before)
	})

	t.Run("no_accept_check_refuses_naming_what_is_open", func(t *testing.T) {
		t.Parallel()
		server := startAcceptOpen(t, nil, nil)
		proposeUndecided(t, server)
		askAcceptOpenQuestion(t, server.st)
		before := readAcceptOpenStored(t, server.st)

		err := acceptNamingOpen(t.Context(), server.contracts, ownerCaller, contractTestAcceptWords, nil,
			[]string{acceptOpenItemOne})
		wantContractRefusal(t, err, connect.CodeFailedPrecondition,
			"accepting: no check of the open items is set, so none can be accepted open")
		requireNothingStored(t, server.st, before)
	})

	t.Run("contract_record_shows_what_was_accepted_open", func(t *testing.T) {
		t.Parallel()
		check := &openAcceptCheck{}
		server := startAcceptOpen(t, check, nil)
		proposeUndecided(t, server)
		check.fix(store.AcceptedOpen{Design: acceptOpenDesign, Discovery: true})

		err := acceptNamingOpen(t.Context(), server.contracts, ownerCaller, contractTestAcceptWords, nil,
			[]string{acceptOpenDiscovery})
		if err != nil {
			t.Fatalf("AcceptContract naming the discovery open: %v", err)
		}
		checkRecordsLeftAcceptStates(t, server, &v1.ContractStateChange{
			State: "accepted", Version: 1, By: "owner", Words: contractTestAcceptWords, Time: contractHour(0),
			Maker:        &v1.StageMaker{Kind: store.StageMakerOwnerServe},
			AcceptedOpen: &v1.ContractAcceptedOpen{Discovery: true},
		})
	})
}
