package enginehost

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/accountroute"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/llmroutes"
	"github.com/joshsymonds/orrery/internal/store"
)

// The messages the Accounts service refuses with. A refusal names the field that is wrong, or the store's state, and
// never a token or the store's own error text.
const (
	accountUnavailableMessage = "account store unavailable"
	accountStoreMessage       = "account store failed"
	accountNameMessage        = "name: empty"
	accountProviderMessage    = "provider: want anthropic"
	accountAPIRefusalMessage  = "That is an API key, not a setup-token. A setup-token starts sk-ant-oat."
	accountNotSetupMessage    = "That is not a setup-token. A setup-token starts sk-ant-oat."
	accountBilledProviderMsg  = "provider: empty"
	accountUnknownMessage     = "account: unknown id"
	accountDefaultMessage     = "account: is the default account. Unset or move the default first."
	pinUnknownMessage         = "pin: no pin on that directory"
	routesRefusedPrefix       = "routes: "
	groupColourMessage        = "colour: want blue, teal, green, lavender, maroon or rosewater"
	groupUnknownMessage       = "group: unknown id"
	groupOrderMessage         = "ids: want every group once and no other"
	groupTakenFormat          = "name: group %q has it"
)

// accountProvider is the one provider an account may be with.
const accountProvider = "anthropic"

// accountIDBytes is how many bytes of a digest a minted account id keeps. Hex encoding them gives 32 digits.
const accountIDBytes = 16

// AccountStore is the set of account, pin, default and route operations the Accounts service answers with.
// *store.Store satisfies it.
type AccountStore interface {
	AddAccount(ctx context.Context, account store.NewAccount) (store.Account, error)
	RenameAccount(ctx context.Context, id, name string) (store.Account, error)
	RemoveAccount(ctx context.Context, id string) error
	AddAccountGroup(ctx context.Context, group store.NewAccountGroup) (store.AccountGroup, error)
	RenameAccountGroup(ctx context.Context, id, name string) (store.AccountGroup, error)
	RecolourAccountGroup(ctx context.Context, id, colour string) (store.AccountGroup, error)
	OrderAccountGroups(ctx context.Context, ids []string) ([]store.AccountGroup, error)
	RemoveAccountGroup(ctx context.Context, id string) error
	SetAccountGroup(ctx context.Context, id, group string) (store.Account, error)
	PutPin(ctx context.Context, pin accountroute.Pin, from string) (accountroute.Pin, error)
	RemovePin(ctx context.Context, dir string) error
	SetDefault(ctx context.Context, account string) error
	ReplaceRoutes(ctx context.Context, reg llmroutes.Registry) error
	Routes(ctx context.Context) (llmroutes.Registry, error)
}

// Accounts is what orreryd's Accounts service answers with. Store holds the accounts and the route registry. Questions
// carries out the owner's answers to limit questions, and a nil Questions answers AnswerLimit as unavailable. Now is the
// clock an account's creation time is read from, and must be set. NewID mints an account's id; nil mints 32 lowercase
// hex digits from crypto/rand.
type Accounts struct {
	Store     AccountStore
	Now       func() time.Time
	NewID     func() string
	Questions *LimitQuestions
}

// accountService implements the Accounts RPCs over accounts. A nil accounts answers every RPC as unavailable.
type accountService struct {
	enginev1connect.UnimplementedAccountsHandler
	accounts *Accounts
}

// AddAccount stores an account from the request's name, provider and plan, created at the clock's time. A request that
// names a seat adds a billed account, which holds no token, and the store checks the seat (store.Store.AddAccount). A
// request that names no seat adds a subscription account, with its token trimmed of surrounding whitespace. The token
// must be a setup-token, one that starts sk-ant-oat: an API key (sk-ant-api) and any other token are refused. It
// answers the account as stored, which holds no token.
func (s *accountService) AddAccount(
	ctx context.Context,
	req *connect.Request[v1.AddAccountRequest],
) (*connect.Response[v1.AddAccountResponse], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if err := checkAccountName(req.Msg.GetName()); err != nil {
		return nil, err
	}
	account, err := newAccountOf(req.Msg)
	if err != nil {
		return nil, err
	}
	account.ID = s.accounts.accountID()
	account.Created = s.accounts.Now().Unix()
	stored, err := s.accounts.Store.AddAccount(ctx, account)
	if err != nil {
		return nil, accountStoreError(err)
	}
	return connect.NewResponse(&v1.AddAccountResponse{Account: accountOf(stored)}), nil
}

// newAccountOf checks the provider and token of an Add request and returns the account it adds, without its id and
// creation time. A billed request must give a provider; the store refuses a token beside its seat. A subscription
// request must give the one provider, anthropic, and a setup-token.
func newAccountOf(msg *v1.AddAccountRequest) (store.NewAccount, error) {
	if msg.GetSeat() != "" {
		if strings.TrimSpace(msg.GetProvider()) == "" {
			return store.NewAccount{}, refuseEpic(connect.CodeInvalidArgument, accountBilledProviderMsg)
		}
		return store.NewAccount{
			Name:     msg.GetName(),
			Provider: msg.GetProvider(),
			Plan:     msg.GetPlan(),
			Token:    msg.GetToken(),
			Seat:     msg.GetSeat(),
		}, nil
	}
	if msg.GetProvider() != accountProvider {
		return store.NewAccount{}, refuseEpic(connect.CodeInvalidArgument, accountProviderMessage)
	}
	token := strings.TrimSpace(msg.GetToken())
	if token == "" || strings.ContainsFunc(token, unicode.IsSpace) {
		return store.NewAccount{}, refuseEpic(connect.CodeInvalidArgument, "token: empty or holds whitespace")
	}
	if strings.HasPrefix(token, "sk-ant-api") {
		return store.NewAccount{}, refuseEpic(connect.CodeInvalidArgument, accountAPIRefusalMessage)
	}
	if !strings.HasPrefix(token, "sk-ant-oat") {
		return store.NewAccount{}, refuseEpic(connect.CodeInvalidArgument, accountNotSetupMessage)
	}
	return store.NewAccount{Name: msg.GetName(), Provider: accountProvider, Plan: msg.GetPlan(), Token: token}, nil
}

// RenameAccount gives the account named by the request's id the request's name, and answers the account as it stands.
func (s *accountService) RenameAccount(
	ctx context.Context,
	req *connect.Request[v1.RenameAccountRequest],
) (*connect.Response[v1.RenameAccountResponse], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if err := checkAccountName(req.Msg.GetName()); err != nil {
		return nil, err
	}
	account, err := s.accounts.Store.RenameAccount(ctx, req.Msg.GetId(), req.Msg.GetName())
	if err != nil {
		return nil, accountStoreError(err)
	}
	return connect.NewResponse(&v1.RenameAccountResponse{Account: accountOf(account)}), nil
}

// RemoveAccount deletes the account named by the request's id.
func (s *accountService) RemoveAccount(
	ctx context.Context,
	req *connect.Request[v1.RemoveAccountRequest],
) (*connect.Response[v1.RemoveAccountResponse], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	err := s.accounts.Store.RemoveAccount(ctx, req.Msg.GetId())
	if err != nil {
		return nil, accountStoreError(err)
	}
	return connect.NewResponse(&v1.RemoveAccountResponse{}), nil
}

// AddGroup stores a new group from the name and colour given, placed last in the order, and answers it as stored. The
// name is checked as an account's is, then stored trimmed of surrounding whitespace, and the colour must be one of the
// six a group may have. A name another group has, without regard to case, is refused, naming that group. The group's
// id is minted as an account's is.
func (s *accountService) AddGroup(
	ctx context.Context,
	req *connect.Request[v1.AddGroupRequest],
) (*connect.Response[v1.AddGroupResponse], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if err := checkAccountName(req.Msg.GetName()); err != nil {
		return nil, err
	}
	if err := checkGroupColour(req.Msg.GetColour()); err != nil {
		return nil, err
	}
	group, err := s.accounts.Store.AddAccountGroup(ctx, store.NewAccountGroup{
		ID: mintAccountID(), Name: strings.TrimSpace(req.Msg.GetName()), Colour: req.Msg.GetColour(),
	})
	if err != nil {
		return nil, groupStoreError(err)
	}
	return connect.NewResponse(&v1.AddGroupResponse{Group: groupOf(group)}), nil
}

// RenameGroup gives the group named by the request's id the request's name, and answers the group as it stands. The
// name is refused as AddGroup refuses one.
func (s *accountService) RenameGroup(
	ctx context.Context,
	req *connect.Request[v1.RenameGroupRequest],
) (*connect.Response[v1.RenameGroupResponse], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if err := checkAccountName(req.Msg.GetName()); err != nil {
		return nil, err
	}
	group, err := s.accounts.Store.RenameAccountGroup(ctx, req.Msg.GetId(), strings.TrimSpace(req.Msg.GetName()))
	if err != nil {
		return nil, groupStoreError(err)
	}
	return connect.NewResponse(&v1.RenameGroupResponse{Group: groupOf(group)}), nil
}

// RecolourGroup gives the group named by the request's id the request's colour, and answers the group as it stands. The
// colour is refused as AddGroup refuses one.
func (s *accountService) RecolourGroup(
	ctx context.Context,
	req *connect.Request[v1.RecolourGroupRequest],
) (*connect.Response[v1.RecolourGroupResponse], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if err := checkGroupColour(req.Msg.GetColour()); err != nil {
		return nil, err
	}
	group, err := s.accounts.Store.RecolourAccountGroup(ctx, req.Msg.GetId(), req.Msg.GetColour())
	if err != nil {
		return nil, groupStoreError(err)
	}
	return connect.NewResponse(&v1.RecolourGroupResponse{Group: groupOf(group)}), nil
}

// OrderGroups puts the groups in the order of the request's ids, and answers them in that order. The ids must name
// every group exactly once; any other list is refused.
func (s *accountService) OrderGroups(
	ctx context.Context,
	req *connect.Request[v1.OrderGroupsRequest],
) (*connect.Response[v1.OrderGroupsResponse], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	groups, err := s.accounts.Store.OrderAccountGroups(ctx, req.Msg.GetIds())
	if err != nil {
		return nil, groupStoreError(err)
	}
	return connect.NewResponse(&v1.OrderGroupsResponse{Groups: groupsOf(groups)}), nil
}

// RemoveGroup deletes the group named by the request's id. Its accounts are left in no group and their pins stay.
func (s *accountService) RemoveGroup(
	ctx context.Context,
	req *connect.Request[v1.RemoveGroupRequest],
) (*connect.Response[v1.RemoveGroupResponse], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if err := s.accounts.Store.RemoveAccountGroup(ctx, req.Msg.GetId()); err != nil {
		return nil, groupStoreError(err)
	}
	return connect.NewResponse(&v1.RemoveGroupResponse{}), nil
}

// SetAccountGroup puts the account named in the request in the group named, or in no group when the group is empty, and
// answers the account as it stands. A group or an account that is unknown is refused.
func (s *accountService) SetAccountGroup(
	ctx context.Context,
	req *connect.Request[v1.SetAccountGroupRequest],
) (*connect.Response[v1.SetAccountGroupResponse], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	account, err := s.accounts.Store.SetAccountGroup(ctx, req.Msg.GetAccount(), req.Msg.GetGroup())
	if err != nil {
		return nil, groupStoreError(err)
	}
	return connect.NewResponse(&v1.SetAccountGroupResponse{Account: accountOf(account)}), nil
}

// SetDefault makes the request's account the default account, or unsets the default when the account is empty, which
// makes the caller's own login the default. An id that names no account is refused.
func (s *accountService) SetDefault(
	ctx context.Context,
	req *connect.Request[v1.SetDefaultRequest],
) (*connect.Response[v1.SetDefaultResponse], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if err := s.accounts.Store.SetDefault(ctx, req.Msg.GetAccount()); err != nil {
		return nil, accountStoreError(err)
	}
	return connect.NewResponse(&v1.SetDefaultResponse{}), nil
}

// limitQuestionsUnavailableMessage is the refusal of an AnswerLimit when orreryd has no limit questions to answer.
const limitQuestionsUnavailableMessage = "limit questions unavailable"

// AnswerLimit carries out the owner's answer to a limit question: the request's choice is the account the limited
// account's requests run on while the limit holds, or empty to wait. An answer to a question that is not open, or to a
// choice it does not offer, is refused, and names why; nothing is stored then.
func (s *accountService) AnswerLimit(
	ctx context.Context,
	req *connect.Request[v1.AnswerLimitRequest],
) (*connect.Response[v1.AnswerLimitResponse], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if s.accounts.Questions == nil {
		return nil, refuseEpic(connect.CodeUnavailable, limitQuestionsUnavailableMessage)
	}
	err := s.accounts.Questions.Answer(ctx, req.Msg.GetAccount(), req.Msg.GetReset_(), req.Msg.GetChoice())
	switch {
	case err == nil:
	case errors.Is(err, accountroute.ErrQuestionWithdrawn):
		return nil, refuseEpic(connect.CodeFailedPrecondition, err.Error())
	case errors.Is(err, accountroute.ErrChoiceNotOffered):
		return nil, refuseEpic(connect.CodeInvalidArgument, err.Error())
	default:
		return nil, accountStoreError(err)
	}
	return connect.NewResponse(&v1.AnswerLimitResponse{}), nil
}

// PutPin pins the request's directory to the request's account. With a from, the pin on that directory moves to the
// request's directory, and the request's directory must hold no pin of its own. The directory and from must be
// absolute, clean paths. The pin answers without its conversations, which the serving host counts.
func (s *accountService) PutPin(
	ctx context.Context,
	req *connect.Request[v1.PutPinRequest],
) (*connect.Response[v1.PutPinResponse], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if err := checkPinDir(req.Msg.GetDir()); err != nil {
		return nil, err
	}
	if from := req.Msg.GetFrom(); from != "" {
		if err := checkPinDir(from); err != nil {
			return nil, err
		}
	}
	pin, err := s.accounts.Store.PutPin(ctx, accountroute.Pin{
		Dir:     req.Msg.GetDir(),
		Account: req.Msg.GetAccount(),
		Created: s.accounts.Now().Unix(),
	}, req.Msg.GetFrom())
	if err != nil {
		return nil, pinStoreError(err)
	}
	return connect.NewResponse(&v1.PutPinResponse{Pin: pinOf(pin)}), nil
}

// RemovePin deletes the pin of the request's directory, which must be an absolute, clean path.
func (s *accountService) RemovePin(
	ctx context.Context,
	req *connect.Request[v1.RemovePinRequest],
) (*connect.Response[v1.RemovePinResponse], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if err := checkPinDir(req.Msg.GetDir()); err != nil {
		return nil, err
	}
	if err := s.accounts.Store.RemovePin(ctx, req.Msg.GetDir()); err != nil {
		return nil, pinStoreError(err)
	}
	return connect.NewResponse(&v1.RemovePinResponse{}), nil
}

// ReplaceRoutes stores the request's route registry in place of the one stored, and answers the registry as stored. A
// registry the gateway refuses is an InvalidArgument that carries the validation error.
func (s *accountService) ReplaceRoutes(
	ctx context.Context,
	req *connect.Request[v1.ReplaceRoutesRequest],
) (*connect.Response[v1.ReplaceRoutesResponse], error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	err := s.accounts.Store.ReplaceRoutes(ctx, llmroutes.FromProto(req.Msg.GetRegistry()))
	if errors.Is(err, store.ErrRoutesRefused) {
		// The store wraps the validation error after ErrRoutesRefused and a colon, so the rest of its text is that error.
		detail := strings.TrimPrefix(err.Error(), store.ErrRoutesRefused.Error()+": ")
		return nil, refuseEpic(connect.CodeInvalidArgument, routesRefusedPrefix+detail)
	}
	if err != nil {
		return nil, accountStoreError(err)
	}
	reg, err := s.storedRoutes(ctx)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.ReplaceRoutesResponse{Registry: reg}), nil
}

// ready returns the refusal every Accounts RPC gets when there is no account store.
func (s *accountService) ready() error {
	if s.accounts == nil {
		return refuseEpic(connect.CodeUnavailable, accountUnavailableMessage)
	}
	return nil
}

// storedRoutes returns the route registry the store holds, in its protobuf form.
func (s *accountService) storedRoutes(ctx context.Context) (*orreryv1.RouteRegistry, error) {
	reg, err := s.accounts.Store.Routes(ctx)
	if err != nil {
		return nil, accountStoreError(err)
	}
	return llmroutes.ToProto(reg), nil
}

// accountID returns the id a new account is stored under: what NewID mints, or a fresh id when NewID is nil.
func (a *Accounts) accountID() string {
	if a.NewID != nil {
		return a.NewID()
	}
	return mintAccountID()
}

// mintAccountID returns 32 lowercase hex digits. rand.Text reads crypto/rand and never fails, so its text is hashed and
// the digest's first accountIDBytes are kept, which holds the 128 random bits rand.Text carries.
func mintAccountID() string {
	sum := sha256.Sum256([]byte(rand.Text()))
	return hex.EncodeToString(sum[:accountIDBytes])
}

// checkAccountName refuses a name that is empty or only whitespace.
func checkAccountName(name string) error {
	if strings.TrimSpace(name) == "" {
		return refuseEpic(connect.CodeInvalidArgument, accountNameMessage)
	}
	return nil
}

// accountStoreError maps an error from the account store to its refusal: NotFound for an account the store does not
// hold, InvalidArgument with the store's refusal for a billed account the store refuses, FailedPrecondition for an
// account the default or a pin names, and otherwise Internal with a fixed message, so the store's text is never sent.
func accountStoreError(err error) error {
	var named *store.PinNamesError
	switch {
	case errors.Is(err, store.ErrNoAccount):
		return refuseEpic(connect.CodeNotFound, accountUnknownMessage)
	case errors.Is(err, store.ErrAccountDefault):
		return refuseEpic(connect.CodeFailedPrecondition, accountDefaultMessage)
	case errors.As(err, &named):
		return refuseEpic(connect.CodeFailedPrecondition,
			fmt.Sprintf("account: is named by the pin on %s. Move or remove that pin first.", named.Dir))
	case errors.Is(err, store.ErrAccountRefused):
		// The store wraps the refusal after ErrAccountRefused and a colon, so the rest of its text names the seat.
		detail := strings.TrimPrefix(err.Error(), store.ErrAccountRefused.Error()+": ")
		return refuseEpic(connect.CodeInvalidArgument, detail)
	default:
		return refuseEpic(connect.CodeInternal, accountStoreMessage)
	}
}

// pinStoreError maps an error from the pin store to its refusal: NotFound for an unknown account or a directory with no
// pin, FailedPrecondition naming the account of the pin a directory holds of its own, and otherwise accountStoreError.
func pinStoreError(err error) error {
	var held *store.PinHeldError
	switch {
	case errors.As(err, &held):
		return refuseEpic(connect.CodeFailedPrecondition, fmt.Sprintf(
			"dir: %s already has a pin to account %s (%s). Remove or move that pin first.",
			held.Dir, held.AccountName, held.Account))
	case errors.Is(err, store.ErrNoPin):
		return refuseEpic(connect.CodeNotFound, pinUnknownMessage)
	default:
		return accountStoreError(err)
	}
}

// checkPinDir refuses a directory a pin may not name: one accountroute.Clean refuses, which is a relative or unclean
// path.
func checkPinDir(dir string) error {
	if err := accountroute.Clean(dir); err != nil {
		return refuseEpic(connect.CodeInvalidArgument, err.Error())
	}
	return nil
}

// checkGroupColour refuses a colour that is not one of the six a group may have.
func checkGroupColour(colour string) error {
	if !store.ValidGroupColour(colour) {
		return refuseEpic(connect.CodeInvalidArgument, groupColourMessage)
	}
	return nil
}

// groupStoreError maps an error from a group write to its refusal: a name another group has is refused naming that
// group, an unknown group and an order that does not name every group are refused as the request's own fault, and
// anything else is refused as accountStoreError refuses it.
func groupStoreError(err error) error {
	var taken store.GroupNameTakenError
	switch {
	case errors.As(err, &taken):
		return refuseEpic(connect.CodeInvalidArgument, fmt.Sprintf(groupTakenFormat, taken.Holder.Name))
	case errors.Is(err, store.ErrNoGroup):
		return refuseEpic(connect.CodeNotFound, groupUnknownMessage)
	case errors.Is(err, store.ErrGroupOrder):
		return refuseEpic(connect.CodeInvalidArgument, groupOrderMessage)
	default:
		return accountStoreError(err)
	}
}

// accountOf returns the protobuf form of account, which holds no token.
func accountOf(account store.Account) *orreryv1.Account {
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

// groupOf returns the protobuf form of group.
func groupOf(group store.AccountGroup) *orreryv1.AccountGroup {
	return &orreryv1.AccountGroup{Id: group.ID, Name: group.Name, Colour: group.Colour}
}

// groupsOf returns the protobuf form of groups, in their order.
func groupsOf(groups []store.AccountGroup) []*orreryv1.AccountGroup {
	out := make([]*orreryv1.AccountGroup, 0, len(groups))
	for _, group := range groups {
		out = append(out, groupOf(group))
	}
	return out
}

// pinOf returns the protobuf form of pin. It holds no conversations: the serving host counts those.
func pinOf(pin accountroute.Pin) *orreryv1.Pin {
	return &orreryv1.Pin{Dir: pin.Dir, Account: pin.Account, Created: pin.Created}
}
