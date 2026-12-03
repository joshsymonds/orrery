package enginehost

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostrepo"
	"github.com/joshsymonds/orrery/internal/store"
)

// originFetchGrace is how long a fetch that its context ended waits for the processes it left running, as a remote read
// of interpret waits for its own.
const originFetchGrace = 2 * time.Second

// ReviseContract stores the body and decisions as the contract's next version, in the state it is in, by the sessions
// row the caller resolves to. The version carries the rows and sections that differ from the newest version.
func (s *contractService) ReviseContract(
	ctx context.Context,
	req *connect.Request[v1.ReviseContractRequest],
) (*connect.Response[v1.ReviseContractResponse], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	id := req.Msg.GetId()
	contract := req.Msg.GetContract()
	decisions := req.Msg.GetDecisions()
	if err := s.checkContract(ctx, id, contract, decisions); err != nil {
		return nil, s.refuseRevision(ctx, req.Header(), id, err)
	}
	warnings, err := s.contractLengthWarnings(contract, decisions)
	if err != nil {
		return nil, err
	}
	if req.Msg.GetWords() == "" {
		return nil, refuseEpic(connect.CodeInvalidArgument, "words: empty")
	}
	writer, err := s.contractWriter(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	record, err := s.contracts.Store.Contract(ctx, id)
	if errors.Is(err, store.ErrNoContract) {
		return nil, contractNotFound(id)
	}
	if err != nil {
		return nil, epicStoreError(err)
	}
	newest := record.Versions[len(record.Versions)-1]
	prev, err := contractVersionMessage(newest)
	if err != nil {
		return nil, epicStoreError(fmt.Errorf("read version %d of contract %s: %w", newest.Version, id, err))
	}
	rows, sections := contractChanges(prev, &v1.ContractVersion{Contract: contract, Decisions: decisions})
	version, err := contractVersionOf(
		id, contract, decisions, req.Msg.GetWords(), writer, s.contracts.Now().Unix())
	if err != nil {
		return nil, err
	}
	version.Version = newest.Version + 1
	version.ChangedRows = rows
	version.ChangedSections = sections
	if err = s.contracts.Store.ReviseContract(ctx, id, version); err != nil {
		return nil, reviseRefusal(id, err)
	}
	what := fmt.Sprintf("revised to version %d", version.Version)
	err = s.logContract(ctx, id, what, writer, req.Msg.GetWords())
	if err != nil {
		return nil, err
	}
	stored, err := s.read(ctx, id)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.ReviseContractResponse{Contract: stored, Warnings: warnings}), nil
}

// NotProposedRefusal returns the message a call that needs a proposed contract is refused with while the contract, or
// the draft that holds its id, is in state, a contract state or store.ContractDraftState. It names the state and the
// calls that make the contract proposed.
func NotProposedRefusal(state string) string {
	switch state {
	case store.ContractDraftState:
		return "state: a draft, not a proposed contract: contract_propose_working proposes the draft as version 1, " +
			"and until then its rows are written with contract_row"
	case store.ContractSetAside:
		return "state: set_aside, not proposed: contract_reopen makes it proposed again"
	case store.ContractAccepted:
		return "state: accepted, not proposed: while no epic holds its id, contract_set_aside and then contract_reopen " +
			"make it proposed again; once an epic holds it, the contract is that epic's record, and epic_close closes " +
			"the epic"
	}
	return fmt.Sprintf("state: %s, not proposed", state)
}

// StateOf returns the state a store refusal err names, as a *store.ContractStateError carries it, or "" when err is
// none.
func StateOf(err error) string {
	var state *store.ContractStateError
	if errors.As(err, &state) {
		return state.State
	}
	return ""
}

// WorkingConversationRefusal returns the message a write to design is refused with when the caller's session is not
// working, the design's working conversation. It names working, and says that the owner's Continue moves the working
// conversation to the session it starts.
func WorkingConversationRefusal(session, working, design string) string {
	return fmt.Sprintf("caller: resolves to session %s, not the working conversation %s of design %s; only the "+
		"working conversation writes the design and its contracts, and the owner's Continue moves it to the session "+
		"Continue starts", session, working, design)
}

// workingRefusal returns the refusal of a write to a contract by a session that is not the working conversation of its
// design, as working reports it: permission denied, with WorkingConversationRefusal's message.
func workingRefusal(working *store.WorkingConversationError) error {
	return refuseEpic(connect.CodePermissionDenied,
		WorkingConversationRefusal(working.Session, working.Working, working.Design))
}

// reviseRefusal returns the refusal a store revise of the contract id gets.
func reviseRefusal(id string, err error) error {
	var working *store.WorkingConversationError
	switch {
	case errors.Is(err, store.ErrNoContract):
		return contractNotFound(id)
	case errors.Is(err, store.ErrContractState):
		return refuseEpic(connect.CodeFailedPrecondition, NotProposedRefusal(StateOf(err)))
	case errors.As(err, &working):
		return workingRefusal(working)
	case errors.Is(err, store.ErrContractVersion):
		return refuseEpic(connect.CodeAborted, "version: moved, read the contract again")
	default:
		return epicStoreError(err)
	}
}

// AcceptContract accepts the contract at its newest version, by the sessions row the caller resolves to or by the owner
// when it resolves to none. Every decision of that version must have an answer. The accept records who made it, as
// acceptMaker works out. A non-empty accepting names the open things the owner accepts the contract with, and only the
// owner may give it, with words that are not blank: acceptingRefusal. Once the contract is read, the Contracts'
// AcceptCheck, when it is set, must pass with accepting, and the AcceptedOpen it returns is stored with the accept. A
// refusal of it, of the origin fetch or of the store stores nothing. The accept stores the commit origin's default
// branch names in the contract's repository as the contract's base. When that commit cannot be read, the accept is
// refused and stores nothing.
func (s *contractService) AcceptContract(
	ctx context.Context,
	req *connect.Request[v1.AcceptContractRequest],
) (*connect.Response[v1.AcceptContractResponse], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	id := req.Msg.GetId()
	session, err := s.changeSession(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	maker, err := acceptMaker(session, req.Msg.GetMaker())
	if err != nil {
		return nil, err
	}
	accepting := req.Msg.GetAccepting()
	if len(accepting) > 0 {
		if refusal := acceptingRefusal(session, maker, req.Msg.GetWords()); refusal != nil {
			return nil, refusal
		}
	}
	record, err := s.contracts.Store.Contract(ctx, id)
	if errors.Is(err, store.ErrNoContract) {
		return nil, contractNotFound(id)
	}
	if err != nil {
		return nil, epicStoreError(err)
	}
	open, err := s.acceptOpenOf(ctx, id, accepting)
	if err != nil {
		return nil, err
	}
	base, err := s.originHead(ctx, record.Repository)
	if err != nil {
		return nil, refuseEpic(connect.CodeFailedPrecondition, "base: fetch origin's default branch: "+err.Error())
	}
	change := s.contractChange(session, req.Msg.GetWords())
	change.Base = base
	change.Maker = maker
	change.Open = open
	err = s.contracts.Store.AcceptContract(ctx, id, change)
	if StateOf(err) == store.ContractAccepted {
		return nil, s.acceptedAlready(ctx, id)
	}
	if err != nil {
		return nil, acceptRefusal(id, err)
	}
	err = s.logContract(ctx, id, "accepted", session, req.Msg.GetWords())
	if err != nil {
		return nil, err
	}
	stored, err := s.read(ctx, id)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.AcceptContractResponse{Contract: stored}), nil
}

// acceptCheckError returns the error an accept answers with when its check refuses it. A Connect error the check returns
// keeps its code, so a failed read stays internal. Any other error is a refusal, answered as a failed precondition with
// the check's message.
func acceptCheckError(err error) error {
	var coded *connect.Error
	if errors.As(err, &coded) {
		return err
	}
	return refuseEpic(connect.CodeFailedPrecondition, err.Error())
}

// acceptingRefusal returns the refusal of an accept that names open things in accepting, made by the caller that resolves
// to session, with maker and words. Only the owner accepts open: a caller that resolves to no session, or a session that
// names the owner_conversation maker, whose quote acceptMaker has checked. Any other session is permission denied. Words
// are stored with each named item, so blank words are an invalid argument naming words.
func acceptingRefusal(session string, maker store.StageMaker, words string) error {
	if session != "" && maker.Kind != store.StageMakerOwnerConversation {
		return refuseEpic(connect.CodePermissionDenied,
			"accepting: the owner names open items in accepting, or design_dispose and design_answer settle each first")
	}
	if strings.TrimSpace(words) == "" {
		return refuseEpic(connect.CodeInvalidArgument, "words: blank")
	}
	return nil
}

// acceptOpenOf returns what the accept of the contract id with accepting leaves open, as the Contracts' AcceptCheck
// returns it. With no AcceptCheck set nothing is checked, as before, so an accept naming open things is refused: nothing
// would record them.
func (s *contractService) acceptOpenOf(ctx context.Context, id string, accepting []string) (store.AcceptedOpen, error) {
	if s.contracts.AcceptCheck == nil {
		if len(accepting) > 0 {
			return store.AcceptedOpen{}, refuseEpic(connect.CodeFailedPrecondition,
				"accepting: no check of the open items is set, so none can be accepted open")
		}
		return store.AcceptedOpen{}, nil
	}
	open, err := s.contracts.AcceptCheck(ctx, id, accepting)
	if err != nil {
		return store.AcceptedOpen{}, acceptCheckError(err)
	}
	return open, nil
}

// acceptedAlready returns the refusal of an accept of the contract id, which is accepted already: it says so, and names
// the epic that holds its id with that epic's phase, or that no epic holds it yet and epic_create makes one. A failed
// read of the designs is internal.
func (s *contractService) acceptedAlready(ctx context.Context, id string) error {
	designs, err := s.contracts.Store.Designs(ctx)
	if err != nil {
		return epicStoreError(fmt.Errorf("list designs: %w", err))
	}
	for _, record := range designs {
		for _, member := range record.Contracts {
			if member.ID == id && member.Epic != "" {
				return refuseEpic(connect.CodeFailedPrecondition, fmt.Sprintf(
					"state: accepted already, and epic %s holds it, in phase %s; epic_get reads the epic",
					member.Epic, member.EpicPhase))
			}
		}
	}
	return refuseEpic(connect.CodeFailedPrecondition,
		"state: accepted already, and no epic holds it yet; epic_create makes its epic")
}

// acceptRefusal returns the refusal a store accept of the contract id gets.
func acceptRefusal(id string, err error) error {
	switch {
	case errors.Is(err, store.ErrNoContract):
		return contractNotFound(id)
	case errors.Is(err, store.ErrContractState):
		return refuseEpic(connect.CodeFailedPrecondition, NotProposedRefusal(StateOf(err)))
	case errors.Is(err, store.ErrOpenDecisions):
		return refuseEpic(connect.CodeFailedPrecondition, "decisions: "+err.Error())
	default:
		return epicStoreError(err)
	}
}

// acceptMaker returns the maker an accept stores, given the sessions row the caller resolves to, session, which is ""
// for none, and the maker the request names, named, which is nil for none. A caller that resolves to no session is
// serve's owner, whose accept is owner_serve when it names no maker. A caller that resolves to a session stores the
// maker it names, and none when it names none. A named maker is checked as the stage checks one: owner_serve is the
// owner through serve, so the caller must resolve to no session; owner_conversation is the owner in the conversation,
// so the caller must resolve to a session and give the owner's quote; conversation is the conversation deciding for the
// owner, so the caller must resolve to a session and give the reason. The delegation it rests on is optional: a given
// delegation is stored, and none is stored as none. A caller of the wrong kind is refused as permission denied. A kind
// that is none of the three, or evidence it lacks, is refused as an invalid argument that names the field.
func acceptMaker(session string, named *v1.StageMaker) (store.StageMaker, error) {
	if named == nil {
		if session == "" {
			return store.StageMaker{Kind: store.StageMakerOwnerServe}, nil
		}
		return store.StageMaker{}, nil
	}
	kind := named.GetKind()
	switch kind {
	case store.StageMakerOwnerServe:
		if session != "" {
			return store.StageMaker{}, refuseEpic(connect.CodePermissionDenied,
				"maker: owner_serve is serve's call, which carries no session")
		}
		return store.StageMaker{Kind: kind}, nil
	case store.StageMakerOwnerConversation:
		if session == "" {
			return store.StageMaker{}, refuseEpic(connect.CodePermissionDenied, "caller: resolves to no session")
		}
		if strings.TrimSpace(named.GetQuote()) == "" {
			return store.StageMaker{}, refuseEpic(connect.CodeInvalidArgument, "quote: empty")
		}
		return store.StageMaker{Kind: kind, Quote: named.GetQuote()}, nil
	case store.StageMakerConversation:
		if session == "" {
			return store.StageMaker{}, refuseEpic(connect.CodePermissionDenied, "caller: resolves to no session")
		}
		if strings.TrimSpace(named.GetReason()) == "" {
			return store.StageMaker{}, refuseEpic(connect.CodeInvalidArgument, "reason: empty")
		}
		return store.StageMaker{Kind: kind, Reason: named.GetReason(), Delegation: named.GetDelegation()}, nil
	case store.StageMakerUpkeep:
		// Only the engine's upkeep path accepts a contract under an upkeep authorization (UpkeepEpics.Start).
		return store.StageMaker{}, refuseEpic(connect.CodePermissionDenied,
			"maker: upkeep_authorization is the engine's upkeep path's call, which no RPC makes")
	}
	return store.StageMaker{}, refuseEpic(connect.CodeInvalidArgument,
		fmt.Sprintf("kind: %q is not owner_serve, owner_conversation or conversation", kind))
}

// SetAsideContract sets the contract aside with words, by the sessions row the caller resolves to or by the owner when
// it resolves to none.
func (s *contractService) SetAsideContract(
	ctx context.Context,
	req *connect.Request[v1.SetAsideContractRequest],
) (*connect.Response[v1.SetAsideContractResponse], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	id := req.Msg.GetId()
	if req.Msg.GetWords() == "" {
		return nil, refuseEpic(connect.CodeInvalidArgument, "words: empty")
	}
	session, err := s.changeSession(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	err = s.contracts.Store.SetAsideContract(ctx, id, s.contractChange(session, req.Msg.GetWords()))
	if err != nil {
		return nil, setAsideRefusal(id, err)
	}
	err = s.logContract(ctx, id, "set aside", session, req.Msg.GetWords())
	if err != nil {
		return nil, err
	}
	stored, err := s.read(ctx, id)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.SetAsideContractResponse{Contract: stored}), nil
}

// setAsideRefusal returns the refusal a store set aside of the contract id gets.
func setAsideRefusal(id string, err error) error {
	switch {
	case errors.Is(err, store.ErrNoContract):
		return contractNotFound(id)
	case errors.Is(err, store.ErrContractEpic):
		return refuseEpic(connect.CodeFailedPrecondition, fmt.Sprintf(
			"state: accepted, and an epic holds its id: the contract is the record of epic %s and is not set aside; "+
				"epic_close closes that epic to stop its work", id))
	case errors.Is(err, store.ErrContractState):
		return refuseEpic(connect.CodeFailedPrecondition, fmt.Sprintf(
			"state: %s: only a proposed contract, or an accepted one that no epic holds, is set aside; a set aside "+
				"contract is set aside already, and contract_reopen makes it proposed again", StateOf(err)))
	default:
		return epicStoreError(err)
	}
}

// ReopenContract makes a set aside contract proposed again, by the sessions row the caller resolves to or by the owner
// when it resolves to none.
func (s *contractService) ReopenContract(
	ctx context.Context,
	req *connect.Request[v1.ReopenContractRequest],
) (*connect.Response[v1.ReopenContractResponse], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	id := req.Msg.GetId()
	session, err := s.changeSession(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	err = s.contracts.Store.ReopenContract(ctx, id, s.contractChange(session, req.Msg.GetWords()))
	if err != nil {
		return nil, reopenRefusal(id, err)
	}
	err = s.logContract(ctx, id, "reopened", session, req.Msg.GetWords())
	if err != nil {
		return nil, err
	}
	stored, err := s.read(ctx, id)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.ReopenContractResponse{Contract: stored}), nil
}

// reopenRefusal returns the refusal a store reopen of the contract id gets.
func reopenRefusal(id string, err error) error {
	switch {
	case errors.Is(err, store.ErrNoContract):
		return contractNotFound(id)
	case errors.Is(err, store.ErrContractState):
		return refuseEpic(connect.CodeFailedPrecondition, fmt.Sprintf(
			"state: %s, not set aside: only a set aside contract is reopened; a proposed contract is revised as it "+
				"is, with contract_revise, and an accepted one that no epic holds is set aside first, with "+
				"contract_set_aside", StateOf(err)))
	default:
		return epicStoreError(err)
	}
}

// contractChange returns the change of a contract's state that session makes with words, at the clock's time.
func (s *contractService) contractChange(session, words string) store.ContractChange {
	return store.ContractChange{Session: session, Words: words, At: s.contracts.Now().Unix()}
}

// originHead returns the commit origin's default branch names in repository: what OriginHead returns when the
// Contracts sets it, and otherwise the commit fetchOriginHead fetches on the controller's Host.
func (s *contractService) originHead(ctx context.Context, repository string) (string, error) {
	if s.contracts.OriginHead != nil {
		return s.contracts.OriginHead(ctx, repository)
	}
	host, err := s.controllerHost()
	if err != nil {
		return "", err
	}
	return fetchOriginHead(ctx, host, repository)
}

// FetchOriginHead fetches origin's default branch in repository on this machine's Host, as fetchOriginHead does, and
// returns the full commit it names.
func FetchOriginHead(ctx context.Context, repository string) (string, error) {
	// This serves the controller's own work: the contract stage fetches origin on this machine, not on an epic's host.
	return fetchOriginHead(ctx, hostexec.NewLocal(), repository)
}

// FetchOriginHeadOn fetches origin's default branch in repository on host, as fetchOriginHead does, and returns the full
// commit it names. A held epic starts from the commit it returns, on the host it lives on.
func FetchOriginHeadOn(ctx context.Context, host hostexec.Host, repository string) (string, error) {
	return fetchOriginHead(ctx, host, repository)
}

// fetchOriginHead reads origin's default branch, the branch origin's HEAD names, with git ls-remote --symref origin
// HEAD, as the release reads it (hostrepo.ParseRemoteHead). It fetches that branch into its remote-tracking ref of
// repository on host, points refs/remotes/origin/HEAD at that ref (hostrepo.RecordOriginHead), so the ref-move guard
// knows the branch without reaching origin, and returns the full commit the ref names. The ls-remote and the fetch are
// remote runs: git never prompts for a login (GIT_TERMINAL_PROMPT=0), so a run that needs one fails, and the run's
// process group is killed whole once ctx ends, so a transport it started does not outlive the accept.
func fetchOriginHead(ctx context.Context, host hostexec.Host, repository string) (string, error) {
	listing, err := host.Git(ctx, hostexec.GitCall{
		Dir: repository, Args: hostrepo.LsRemoteHeadArgs("origin"), Remote: true, WaitDelay: originFetchGrace,
	})
	if err != nil {
		return "", fmt.Errorf("git ls-remote origin: %w", err)
	}
	branch, _, err := hostrepo.ParseRemoteHead("origin", string(listing))
	if err != nil {
		return "", fmt.Errorf("read origin's default branch: %w", err)
	}
	tracking := hostrepo.TrackingRef(branch)
	_, err = host.Git(ctx, hostexec.GitCall{
		Dir:       repository,
		Args:      []string{"fetch", "--no-tags", "origin", "+" + branch + ":" + tracking},
		Remote:    true,
		WaitDelay: originFetchGrace,
	})
	if err != nil {
		return "", fmt.Errorf("git fetch origin %s: %w", branch, err)
	}
	if recordErr := hostrepo.RecordOriginHead(ctx, host, repository, branch); recordErr != nil {
		return "", fmt.Errorf("%w", recordErr)
	}
	return stepGitResolve(ctx, host, repository, tracking)
}
