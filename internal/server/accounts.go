package server

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/accountroute"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	enginev1connect "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	orreryv1connect "github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/llmroutes"
	"github.com/joshsymonds/orrery/internal/rpcretry"
	"github.com/joshsymonds/orrery/internal/store"
)

// accountStoreUnavailable is the fixed message for an account or route read the store cannot answer.
const accountStoreUnavailable = "account store unavailable"

// accountLedgerUnavailable is the fixed message for an account listing that needs the ledger when serve has none.
const accountLedgerUnavailable = "account ledger unavailable"

// accountCommandsUnavailable is the fixed message for an account command when serve has no account command client.
const accountCommandsUnavailable = "account command service unavailable"

// accountsReadMessage is the internal message of an account listing the store or the ledger fails to read.
const accountsReadMessage = "read accounts"

// accountsServer answers orrery.v1.Accounts. List reads the store reader, and a nil reader answers it unavailable. A
// billed account's fingerprint is the key fingerprint the ledger reader holds for its seat, so List reads the ledger
// too, and a nil ledger answers a listing of billed accounts unavailable. Add, Rename, Remove, SetDefault and the group
// rpcs forward to commands with no caller headers, so orreryd records the owner as the one who made each change. A nil
// commands answers them unavailable. Each forwarded call runs under timeout and is retried only while
// rpcretry.NeverConnected accepts its error. LimitQuestions judges the questions the host's
// conversations raise, from the store, the ledger's readings and the same rules orreryd raises them by, and AnswerLimit
// forwards the answer to commands. host is the serving host, whose conversations the questions are judged for.
type accountsServer struct {
	orreryv1connect.UnimplementedAccountsHandler
	reader   *store.Reader
	host     string
	ledger   *ledger.Reader
	commands enginev1connect.AccountsClient
	timeout  time.Duration
	clock    rpcretry.Clock
}

// List answers every stored account, created ascending and then by id, with its group and no token, the groups in their
// order, and the default account. Each account's kind and seat are answered, and a billed account's fingerprint is set
// by fillFingerprints.
func (a accountsServer) List(
	ctx context.Context,
	_ *connect.Request[orreryv1.AccountsListRequest],
) (*connect.Response[orreryv1.AccountsListResponse], error) {
	if a.reader == nil {
		return nil, listError(connect.CodeUnavailable, accountStoreUnavailable)
	}
	listing, err := store.ReadAccountListing(ctx, a.reader)
	if err != nil {
		return nil, accountReadError(err, accountsReadMessage)
	}
	accounts := make([]*orreryv1.Account, 0, len(listing.Accounts))
	for _, account := range listing.Accounts {
		accounts = append(accounts, accountMessage(account))
	}
	if fillErr := a.fillFingerprints(ctx, accounts); fillErr != nil {
		return nil, fillErr
	}
	if a.ledger != nil && len(accounts) > 0 {
		// A missing or unreadable ping must not disable account management.
		pings, pingErr := a.ledger.AccountPings(ctx)
		if pingErr == nil {
			for _, account := range accounts {
				if ping, ok := pings[account.Id]; ok && !isBilled(account) {
					account.LastPingAt = new(ping.At)
					account.AccessStatus = ping.Access
				}
			}
		}
	}
	groups := make([]*orreryv1.AccountGroup, 0, len(listing.Groups))
	for _, group := range listing.Groups {
		groups = append(groups, accountGroupMessage(group))
	}
	return connect.NewResponse(&orreryv1.AccountsListResponse{
		Accounts: accounts, Groups: groups, DefaultAccount: listing.Default,
	}), nil
}

// fillFingerprints sets the fingerprint of each billed account in accounts to the key fingerprint the ledger holds for
// its seat. It is empty for a seat that is not an inject seat, since only an inject seat's key is read and recorded,
// and empty for an inject seat the gateway has not read a key for. A subscription account keeps the fingerprint of its
// token. It reads the route registry and the ledger only when accounts holds a billed account.
func (a accountsServer) fillFingerprints(ctx context.Context, accounts []*orreryv1.Account) error {
	if !slices.ContainsFunc(accounts, isBilled) {
		return nil
	}
	if a.ledger == nil {
		return listError(connect.CodeUnavailable, accountLedgerUnavailable)
	}
	routes, err := a.reader.Routes(ctx)
	if err != nil {
		return accountReadError(err, accountsReadMessage)
	}
	keys, err := a.ledger.SeatKeys(ctx)
	if err != nil {
		return listError(connect.CodeInternal, accountsReadMessage)
	}
	injected := make(map[string]bool, len(routes.Seats))
	for _, seat := range routes.Seats {
		injected[seat.ID] = seat.AuthMode == llmroutes.AuthInject
	}
	for _, account := range accounts {
		if !isBilled(account) {
			continue
		}
		account.Fingerprint = ""
		if seat := account.GetSeat(); injected[seat] {
			account.Fingerprint = keys[seat].Fingerprint
		}
	}
	return nil
}

// isBilled reports whether account is a billed account.
func isBilled(account *orreryv1.Account) bool {
	return account.GetKind() == store.KindBilled
}

// Add forwards the new account's name, provider, plan, token and seat to orreryd, and answers the account as orreryd
// stored it, which holds no token.
func (a accountsServer) Add(
	ctx context.Context,
	req *connect.Request[orreryv1.AccountsAddRequest],
) (*connect.Response[orreryv1.AccountsAddResponse], error) {
	reply, err := forwardAccount(
		ctx,
		a.commands,
		a.timeout,
		a.clock,
		"add account",
		func(ctx context.Context, c enginev1connect.AccountsClient) (*connect.Response[enginev1.AddAccountResponse], error) {
			return c.AddAccount(ctx, connect.NewRequest(&enginev1.AddAccountRequest{
				Name:     req.Msg.GetName(),
				Provider: req.Msg.GetProvider(),
				Plan:     req.Msg.GetPlan(),
				Token:    req.Msg.GetToken(),
				Seat:     req.Msg.GetSeat(),
			}))
		},
	)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&orreryv1.AccountsAddResponse{Account: reply.Msg.GetAccount()}), nil
}

// Rename forwards the rename of the named account to orreryd, and answers the account as orreryd stored it.
func (a accountsServer) Rename(
	ctx context.Context,
	req *connect.Request[orreryv1.AccountsRenameRequest],
) (*connect.Response[orreryv1.AccountsRenameResponse], error) {
	reply, err := forwardAccount(
		ctx,
		a.commands,
		a.timeout,
		a.clock,
		"rename account",
		func(ctx context.Context, c enginev1connect.AccountsClient) (*connect.Response[enginev1.RenameAccountResponse], error) {
			return c.RenameAccount(ctx, connect.NewRequest(&enginev1.RenameAccountRequest{
				Id: req.Msg.GetId(), Name: req.Msg.GetName(),
			}))
		},
	)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&orreryv1.AccountsRenameResponse{Account: reply.Msg.GetAccount()}), nil
}

// Remove forwards the removal of the named account to orreryd.
func (a accountsServer) Remove(
	ctx context.Context,
	req *connect.Request[orreryv1.AccountsRemoveRequest],
) (*connect.Response[orreryv1.AccountsRemoveResponse], error) {
	_, err := forwardAccount(
		ctx,
		a.commands,
		a.timeout,
		a.clock,
		"remove account",
		func(ctx context.Context, c enginev1connect.AccountsClient) (*connect.Response[enginev1.RemoveAccountResponse], error) {
			return c.RemoveAccount(ctx, connect.NewRequest(&enginev1.RemoveAccountRequest{Id: req.Msg.GetId()}))
		},
	)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&orreryv1.AccountsRemoveResponse{}), nil
}

// AddGroup forwards the new group's name and colour to orreryd, and answers the group as orreryd stored it.
func (a accountsServer) AddGroup(
	ctx context.Context,
	req *connect.Request[orreryv1.AccountsAddGroupRequest],
) (*connect.Response[orreryv1.AccountsAddGroupResponse], error) {
	reply, err := forwardAccount(
		ctx,
		a.commands,
		a.timeout,
		a.clock,
		"add group",
		func(ctx context.Context, c enginev1connect.AccountsClient) (*connect.Response[enginev1.AddGroupResponse], error) {
			return c.AddGroup(ctx, connect.NewRequest(&enginev1.AddGroupRequest{
				Name: req.Msg.GetName(), Colour: req.Msg.GetColour(),
			}))
		},
	)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&orreryv1.AccountsAddGroupResponse{Group: reply.Msg.GetGroup()}), nil
}

// RenameGroup forwards the rename of the named group to orreryd, and answers the group as orreryd stored it.
func (a accountsServer) RenameGroup(
	ctx context.Context,
	req *connect.Request[orreryv1.AccountsRenameGroupRequest],
) (*connect.Response[orreryv1.AccountsRenameGroupResponse], error) {
	reply, err := forwardAccount(
		ctx,
		a.commands,
		a.timeout,
		a.clock,
		"rename group",
		func(ctx context.Context, c enginev1connect.AccountsClient) (*connect.Response[enginev1.RenameGroupResponse], error) {
			return c.RenameGroup(ctx, connect.NewRequest(&enginev1.RenameGroupRequest{
				Id: req.Msg.GetId(), Name: req.Msg.GetName(),
			}))
		},
	)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&orreryv1.AccountsRenameGroupResponse{Group: reply.Msg.GetGroup()}), nil
}

// RecolourGroup forwards the recolour of the named group to orreryd, and answers the group as orreryd stored it.
func (a accountsServer) RecolourGroup(
	ctx context.Context,
	req *connect.Request[orreryv1.AccountsRecolourGroupRequest],
) (*connect.Response[orreryv1.AccountsRecolourGroupResponse], error) {
	reply, err := forwardAccount(
		ctx,
		a.commands,
		a.timeout,
		a.clock,
		"recolour group",
		func(ctx context.Context, c enginev1connect.AccountsClient) (*connect.Response[enginev1.RecolourGroupResponse], error) {
			return c.RecolourGroup(ctx, connect.NewRequest(&enginev1.RecolourGroupRequest{
				Id: req.Msg.GetId(), Colour: req.Msg.GetColour(),
			}))
		},
	)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&orreryv1.AccountsRecolourGroupResponse{Group: reply.Msg.GetGroup()}), nil
}

// OrderGroups forwards the order of the groups to orreryd, and answers the groups in the order orreryd stored them.
func (a accountsServer) OrderGroups(
	ctx context.Context,
	req *connect.Request[orreryv1.AccountsOrderGroupsRequest],
) (*connect.Response[orreryv1.AccountsOrderGroupsResponse], error) {
	reply, err := forwardAccount(
		ctx,
		a.commands,
		a.timeout,
		a.clock,
		"order groups",
		func(ctx context.Context, c enginev1connect.AccountsClient) (*connect.Response[enginev1.OrderGroupsResponse], error) {
			return c.OrderGroups(ctx, connect.NewRequest(&enginev1.OrderGroupsRequest{Ids: req.Msg.GetIds()}))
		},
	)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&orreryv1.AccountsOrderGroupsResponse{Groups: reply.Msg.GetGroups()}), nil
}

// RemoveGroup forwards the removal of the named group to orreryd.
func (a accountsServer) RemoveGroup(
	ctx context.Context,
	req *connect.Request[orreryv1.AccountsRemoveGroupRequest],
) (*connect.Response[orreryv1.AccountsRemoveGroupResponse], error) {
	_, err := forwardAccount(
		ctx,
		a.commands,
		a.timeout,
		a.clock,
		"remove group",
		func(ctx context.Context, c enginev1connect.AccountsClient) (*connect.Response[enginev1.RemoveGroupResponse], error) {
			return c.RemoveGroup(ctx, connect.NewRequest(&enginev1.RemoveGroupRequest{Id: req.Msg.GetId()}))
		},
	)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&orreryv1.AccountsRemoveGroupResponse{}), nil
}

// SetGroup forwards the move of the named account into the named group to orreryd, and answers the account as orreryd
// stored it.
func (a accountsServer) SetGroup(
	ctx context.Context,
	req *connect.Request[orreryv1.AccountsSetGroupRequest],
) (*connect.Response[orreryv1.AccountsSetGroupResponse], error) {
	reply, err := forwardAccount(
		ctx,
		a.commands,
		a.timeout,
		a.clock,
		"set group",
		func(ctx context.Context, c enginev1connect.AccountsClient) (*connect.Response[enginev1.SetAccountGroupResponse], error) {
			return c.SetAccountGroup(ctx, connect.NewRequest(&enginev1.SetAccountGroupRequest{
				Account: req.Msg.GetAccount(), Group: req.Msg.GetGroup(),
			}))
		},
	)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&orreryv1.AccountsSetGroupResponse{Account: reply.Msg.GetAccount()}), nil
}

// SetDefault forwards the default account to orreryd, which stores it or, for an empty account, unsets the default.
func (a accountsServer) SetDefault(
	ctx context.Context,
	req *connect.Request[orreryv1.AccountsSetDefaultRequest],
) (*connect.Response[orreryv1.AccountsSetDefaultResponse], error) {
	_, err := forwardAccount(
		ctx,
		a.commands,
		a.timeout,
		a.clock,
		"set default account",
		func(ctx context.Context, c enginev1connect.AccountsClient) (*connect.Response[enginev1.SetDefaultResponse], error) {
			return c.SetDefault(ctx, connect.NewRequest(&enginev1.SetDefaultRequest{Account: req.Msg.GetAccount()}))
		},
	)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&orreryv1.AccountsSetDefaultResponse{}), nil
}

// limitQuestionsReadMessage is the internal message of a limit question read the store fails to answer.
const limitQuestionsReadMessage = "read limit questions"

// limitQuestionsLedgerMessage is the message of a limit question read whose readings the ledger fails to read.
const limitQuestionsLedgerMessage = "read the ledger"

// LimitQuestions answers the open limit questions of the host's conversations, each with its choices, by the rules orreryd
// raises them by.
func (a accountsServer) LimitQuestions(
	ctx context.Context,
	_ *connect.Request[orreryv1.AccountsLimitQuestionsRequest],
) (*connect.Response[orreryv1.AccountsLimitQuestionsResponse], error) {
	if a.reader == nil {
		return nil, listError(connect.CodeUnavailable, accountStoreUnavailable)
	}
	state, err := a.limitState(ctx)
	if err != nil {
		return nil, err
	}
	questions := make([]*orreryv1.LimitQuestion, 0)
	for _, question := range accountroute.Questions(state) {
		questions = append(questions, limitQuestionMessage(question))
	}
	return connect.NewResponse(&orreryv1.AccountsLimitQuestionsResponse{Questions: questions}), nil
}

// limitState reads what the limit questions are judged from: the pins, the default account and the conversations of the
// host, the accounts, the standing answers, and the readings the ledger holds. A serve with no ledger holds no readings,
// so no account is limited.
func (a accountsServer) limitState(ctx context.Context) (accountroute.LimitState, error) {
	snap, err := a.reader.PinsSnapshot(ctx, a.host)
	if err != nil {
		return accountroute.LimitState{}, accountReadError(err, limitQuestionsReadMessage)
	}
	accounts, err := a.reader.Accounts(ctx)
	if err != nil {
		return accountroute.LimitState{}, accountReadError(err, limitQuestionsReadMessage)
	}
	answers, err := a.reader.LimitAnswers(ctx)
	if err != nil {
		return accountroute.LimitState{}, accountReadError(err, limitQuestionsReadMessage)
	}
	var readings []ledger.Reading
	if a.ledger != nil {
		readings, err = a.ledger.Readings(ctx)
		if err != nil {
			return accountroute.LimitState{}, listError(connect.CodeUnavailable, limitQuestionsLedgerMessage)
		}
	}

	return accountroute.LimitState{
		Members:       store.LimitMembers(accounts),
		Pins:          snap.Pins,
		Default:       snap.Default,
		Conversations: snap.ConversationDirs,
		Readings:      readings,
		Answers:       store.LimitAnswerRoutes(answers),
		Now:           a.clock.Now().Unix(),
	}, nil
}

// limitQuestionMessage converts question to its LimitQuestion, each choice with the id and name of its account, whether
// it is billed, and whether it waits.
func limitQuestionMessage(question accountroute.Question) *orreryv1.LimitQuestion {
	choices := make([]*orreryv1.LimitChoice, 0, len(question.Choices))
	for _, choice := range question.Choices {
		choices = append(choices, &orreryv1.LimitChoice{
			Id: choice.Account, Account: choice.Name, Billed: choice.Billed, Wait: choice.Wait,
		})
	}
	return &orreryv1.LimitQuestion{
		Account: question.Account, Claim: question.Claim, Reset_: question.Until, Choices: choices,
	}
}

// AnswerLimit forwards the answer to a limit question to orreryd, which stores it or refuses it, and answers as orreryd does.
func (a accountsServer) AnswerLimit(
	ctx context.Context,
	req *connect.Request[orreryv1.AccountsAnswerLimitRequest],
) (*connect.Response[orreryv1.AccountsAnswerLimitResponse], error) {
	_, err := forwardAccount(
		ctx,
		a.commands,
		a.timeout,
		a.clock,
		"answer limit",
		func(ctx context.Context, c enginev1connect.AccountsClient) (*connect.Response[enginev1.AnswerLimitResponse], error) {
			return c.AnswerLimit(ctx, connect.NewRequest(&enginev1.AnswerLimitRequest{
				Account: req.Msg.GetAccount(), Reset_: req.Msg.GetReset_(), Choice: req.Msg.GetChoice(),
			}))
		},
	)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&orreryv1.AccountsAnswerLimitResponse{}), nil
}

// forwardAccount runs call against the accounts command client and returns orreryd's reply. A nil client answers
// unavailable. A call whose connection was never made is retried under timeout while rpcretry.NeverConnected accepts
// its error, on clock. A failed call's error is named op and translated as translateError does.
func forwardAccount[Resp any](
	ctx context.Context,
	commands enginev1connect.AccountsClient,
	timeout time.Duration,
	clock rpcretry.Clock,
	op string,
	call func(context.Context, enginev1connect.AccountsClient) (*connect.Response[Resp], error),
) (*connect.Response[Resp], error) {
	if commands == nil {
		return nil, listError(connect.CodeUnavailable, accountCommandsUnavailable)
	}
	var reply *connect.Response[Resp]
	err := retryUnder(ctx, clock, timeout, rpcretry.NeverConnected, func(ctx context.Context) error {
		var callErr error
		reply, callErr = call(ctx, commands)
		return callErr
	})
	if err != nil {
		return nil, translateError(wrapEngine(op, err))
	}
	return reply, nil
}

// retryUnder runs attempt under timeout, and while retryable accepts its error and rpcretry.Window has not passed on
// clock, runs it again. It returns the error of the last attempt. rpcretry.Do returns a context error instead when ctx
// ends the retries, and translateError answers that as an internal failure, so the attempt's own error is returned.
func retryUnder(
	ctx context.Context,
	clock rpcretry.Clock,
	timeout time.Duration,
	retryable func(error) bool,
	attempt func(context.Context) error,
) error {
	var last error
	err := rpcretry.Do(ctx, clock, retryable, func(ctx context.Context) error {
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		last = attempt(ctx)
		return last
	})
	if err != nil {
		return last
	}
	return nil
}

// accountReadError returns the error an account or route read answers with for err: unavailable when the store is, and
// internal with message otherwise. The store's own error never reaches the client.
func accountReadError(err error, message string) error {
	if errors.Is(err, store.ErrUnavailable) {
		return listError(connect.CodeUnavailable, accountStoreUnavailable)
	}
	return listError(connect.CodeInternal, message)
}

// accountMessage converts a stored account to its Account, which holds no token. A billed account's fingerprint is
// empty until fillFingerprints sets it.
func accountMessage(account store.Account) *orreryv1.Account {
	return &orreryv1.Account{
		Id:          account.ID,
		Name:        account.Name,
		Provider:    account.Provider,
		Plan:        account.Plan,
		Fingerprint: account.Fingerprint,
		Created:     account.Created,
		Kind:        account.Kind,
		Seat:        account.Seat,
		Group:       account.GroupID,
	}
}

// accountGroupMessage converts a stored group to its AccountGroup.
func accountGroupMessage(group store.AccountGroup) *orreryv1.AccountGroup {
	return &orreryv1.AccountGroup{Id: group.ID, Name: group.Name, Colour: group.Colour}
}

// newAccountsHandler returns the path and handler of the Accounts service, reading accounts from reader, the billed
// accounts' seat fingerprints from ledger, and forwarding its commands to commands, as accountsServer does. host is the
// serving host, whose conversations the limit questions are judged for. A zero timeout is defaultControlTimeout. Each
// request reads at most maxControlBody bytes.
func newAccountsHandler(
	reader *store.Reader,
	host string,
	ledger *ledger.Reader,
	commands enginev1connect.AccountsClient,
	timeout time.Duration,
	clock rpcretry.Clock,
	opts ...connect.HandlerOption,
) (string, http.Handler) {
	if timeout == 0 {
		timeout = defaultControlTimeout
	}
	options := append([]connect.HandlerOption{connect.WithReadMaxBytes(maxControlBody)}, opts...)
	return orreryv1connect.NewAccountsHandler(
		accountsServer{reader: reader, host: host, ledger: ledger, commands: commands, timeout: timeout, clock: clock},
		options...,
	)
}
