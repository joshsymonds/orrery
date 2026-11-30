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
	accountUnknownMessage     = "account: unknown id"
	accountDefaultMessage     = "account: is the default account. Unset or move the default first."
	pinUnknownMessage         = "pin: no pin on that directory"
	routesRefusedPrefix       = "routes: "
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
	PutPin(ctx context.Context, pin accountroute.Pin, from string) (accountroute.Pin, error)
	RemovePin(ctx context.Context, dir string) error
	SetDefault(ctx context.Context, account string) error
	ReplaceRoutes(ctx context.Context, reg llmroutes.Registry) error
	Routes(ctx context.Context) (llmroutes.Registry, error)
}

// Accounts is what orreryd's Accounts service answers with. Store holds the accounts and the route registry. Now is the
// clock an account's creation time is read from, and must be set. NewID mints an account's id; nil mints 32 lowercase
// hex digits from crypto/rand.
type Accounts struct {
	Store AccountStore
	Now   func() time.Time
	NewID func() string
}

// accountService implements the Accounts RPCs over accounts. A nil accounts answers every RPC as unavailable. The group
// and limit RPCs, and SetContextAccount, which is retired, are not served, so the embedded Unimplemented handler
// answers each of them CodeUnimplemented, naming the rpc.
type accountService struct {
	enginev1connect.UnimplementedAccountsHandler
	accounts *Accounts
}

// AddAccount stores an account from the request's name, provider and plan, with its token trimmed of surrounding
// whitespace, created at the clock's time. The token must be a setup-token, one that starts sk-ant-oat: an API key
// (sk-ant-api) and any other token are refused. It answers the account as stored, which holds no token.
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
	if req.Msg.GetProvider() != accountProvider {
		return nil, refuseEpic(connect.CodeInvalidArgument, accountProviderMessage)
	}
	token := strings.TrimSpace(req.Msg.GetToken())
	if token == "" || strings.ContainsFunc(token, unicode.IsSpace) {
		return nil, refuseEpic(connect.CodeInvalidArgument, "token: empty or holds whitespace")
	}
	if strings.HasPrefix(token, "sk-ant-api") {
		return nil, refuseEpic(connect.CodeInvalidArgument, accountAPIRefusalMessage)
	}
	if !strings.HasPrefix(token, "sk-ant-oat") {
		return nil, refuseEpic(connect.CodeInvalidArgument, accountNotSetupMessage)
	}
	account, err := s.accounts.Store.AddAccount(ctx, store.NewAccount{
		ID:       s.accounts.accountID(),
		Name:     req.Msg.GetName(),
		Provider: accountProvider,
		Plan:     req.Msg.GetPlan(),
		Token:    token,
		Created:  s.accounts.Now().Unix(),
	})
	if err != nil {
		return nil, accountStoreError(err)
	}
	return connect.NewResponse(&v1.AddAccountResponse{Account: accountOf(account)}), nil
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
// hold, FailedPrecondition for an account the default or a pin names, and otherwise Internal with a fixed message, so
// the store's text is never sent.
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

// accountOf returns the protobuf form of account, which holds no token.
func accountOf(account store.Account) *orreryv1.Account {
	return &orreryv1.Account{
		Id:          account.ID,
		Name:        account.Name,
		Provider:    account.Provider,
		Plan:        account.Plan,
		Fingerprint: account.Fingerprint,
		Created:     account.Created,
	}
}

// pinOf returns the protobuf form of pin. It holds no conversations: the serving host counts those.
func pinOf(pin accountroute.Pin) *orreryv1.Pin {
	return &orreryv1.Pin{Dir: pin.Dir, Account: pin.Account, Created: pin.Created}
}
