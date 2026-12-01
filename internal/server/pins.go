package server

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/accountroute"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	enginev1connect "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	orreryv1connect "github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/rpcretry"
	"github.com/joshsymonds/orrery/internal/store"
)

// pinsReadMessage is the internal message of a pin listing the store fails to read.
const pinsReadMessage = "read pins"

// pinsLedgerMessage is the message of a Resolve whose fallback the ledger fails to read.
const pinsLedgerMessage = "read the ledger"

// pinsHomeMessage is the internal message of a Resolve asked for the parents of a directory when the serving user's home
// directory cannot be read.
const pinsHomeMessage = "read home directory"

// pinsServer answers orrery.v1.Pins. List reads the store reader, and counts each pin's conversations on host, the
// serving host, with accountroute.Resolve; a nil reader answers it unavailable. Resolve reads the same snapshot and
// answers each directory it names with accountroute.Resolve, the function the gateway chooses an account with, and with
// the failover its account has now, judged from the ledger the gateway writes. Put and
// Remove forward to commands with no caller headers, so orreryd records the owner as the one who made each change; a
// nil commands answers them unavailable. Each forwarded call runs under timeout and is retried only while
// rpcretry.NeverConnected accepts its error. Put answers the pin as orreryd stored it, with its conversations counted
// from the store after the write.
type pinsServer struct {
	orreryv1connect.UnimplementedPinsHandler
	reader   *store.Reader
	host     string
	commands enginev1connect.AccountsClient
	timeout  time.Duration
	clock    rpcretry.Clock

	// ledgerReader reads the limit readings and the failover rows Resolve judges a fallback by. Nil means no ledger, so
	// no account is limited and no fallback is reported.
	ledgerReader *ledger.Reader
}

// List answers every pin, ordered by directory, with the conversations each holds, and the conversations the default
// account holds.
func (p pinsServer) List(
	ctx context.Context,
	_ *connect.Request[orreryv1.PinsListRequest],
) (*connect.Response[orreryv1.PinsListResponse], error) {
	if p.reader == nil {
		return nil, listError(connect.CodeUnavailable, accountStoreUnavailable)
	}
	snap, err := p.reader.PinsSnapshot(ctx, p.host)
	if err != nil {
		return nil, accountReadError(err, pinsReadMessage)
	}
	counts := countConversations(snap)
	pins := make([]*orreryv1.Pin, 0, len(snap.Pins))
	for _, pin := range snap.Pins {
		pins = append(pins, pinOfCounted(pin, counts.byPin[pin.Dir]))
	}
	return connect.NewResponse(&orreryv1.PinsListResponse{
		Pins:                 pins,
		DefaultConversations: counts.defaults,
	}), nil
}

// Put forwards the pin to orreryd, and answers the pin as orreryd stored it, with the conversations the store holds
// for it now.
func (p pinsServer) Put(
	ctx context.Context,
	req *connect.Request[orreryv1.PinsPutRequest],
) (*connect.Response[orreryv1.PinsPutResponse], error) {
	reply, err := forwardAccount(
		ctx,
		p.commands,
		p.timeout,
		p.clock,
		"put pin",
		func(ctx context.Context, c enginev1connect.AccountsClient) (*connect.Response[enginev1.PutPinResponse], error) {
			return c.PutPin(ctx, connect.NewRequest(&enginev1.PutPinRequest{
				Dir:     req.Msg.GetDir(),
				Account: req.Msg.GetAccount(),
				From:    req.Msg.GetFrom(),
			}))
		},
	)
	if err != nil {
		return nil, err
	}
	stored := reply.Msg.GetPin()
	conversations, err := p.conversationsOf(ctx, stored.GetDir())
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&orreryv1.PinsPutResponse{
		Pin: pinOfCounted(accountroute.Pin{
			Dir: stored.GetDir(), Account: stored.GetAccount(), Created: stored.GetCreated(),
		}, conversations),
	}), nil
}

// Remove forwards the removal of the pin on the directory to orreryd.
func (p pinsServer) Remove(
	ctx context.Context,
	req *connect.Request[orreryv1.PinsRemoveRequest],
) (*connect.Response[orreryv1.PinsRemoveResponse], error) {
	_, err := forwardAccount(
		ctx,
		p.commands,
		p.timeout,
		p.clock,
		"remove pin",
		func(ctx context.Context, c enginev1connect.AccountsClient) (*connect.Response[enginev1.RemovePinResponse], error) {
			return c.RemovePin(ctx, connect.NewRequest(&enginev1.RemovePinRequest{Dir: req.Msg.GetDir()}))
		},
	)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&orreryv1.PinsRemoveResponse{}), nil
}

// Resolve answers the directory given, then with parents each parent of it up to the serving user's home directory,
// nearest first, then with known every directory the serving host knows, as the request asks. Each directory is answered
// once, at its first place. Each entry holds the account the directory uses, the pin holding it, whether the directory
// has a pin of its own, the conversations a pin on it would move, and the failover its account has now. The directory
// must be an absolute, clean path.
func (p pinsServer) Resolve(
	ctx context.Context,
	req *connect.Request[orreryv1.PinsResolveRequest],
) (*connect.Response[orreryv1.PinsResolveResponse], error) {
	dir := req.Msg.GetDir()
	if err := accountroute.Clean(dir); err != nil {
		return nil, listError(connect.CodeInvalidArgument, err.Error())
	}
	if p.reader == nil {
		return nil, listError(connect.CodeUnavailable, accountStoreUnavailable)
	}
	snap, err := p.reader.PinsSnapshot(ctx, p.host)
	if err != nil {
		return nil, accountReadError(err, pinsReadMessage)
	}
	stored, err := p.reader.Accounts(ctx)
	if err != nil {
		return nil, accountReadError(err, pinsReadMessage)
	}
	accounts := make(map[string]store.AccountRouting, len(stored))
	for _, acct := range stored {
		accounts[acct.ID] = store.AccountRouting{Kind: acct.Kind, Seat: acct.Seat, Group: acct.GroupID}
	}
	readings, err := p.limitReadings(ctx)
	if err != nil {
		return nil, listError(connect.CodeUnavailable, pinsLedgerMessage)
	}
	dirs := []string{dir}
	if req.Msg.GetParents() {
		home, homeErr := os.UserHomeDir()
		if homeErr != nil {
			return nil, listError(connect.CodeInternal, pinsHomeMessage)
		}
		dirs = append(dirs, parentsUpTo(dir, filepath.Clean(home))...)
	}
	if req.Msg.GetKnown() {
		dirs = append(dirs, knownDirs(snap)...)
	}
	resolver := newPinsResolver(snap, accounts, readings, p.clock.Now().Unix(), p.ledgerReader)
	seen := make(map[string]bool, len(dirs))
	entries := make([]*orreryv1.PinsResolveEntry, 0, len(dirs))
	for _, named := range dirs {
		if seen[named] {
			continue
		}
		seen[named] = true
		entry, entryErr := resolver.entry(ctx, named)
		if entryErr != nil {
			return nil, listError(connect.CodeUnavailable, pinsLedgerMessage)
		}
		entries = append(entries, entry)
	}
	return connect.NewResponse(&orreryv1.PinsResolveResponse{Entries: entries}), nil
}

// limitReadings returns the usage limit readings the ledger holds, which a failover judges accounts by. A serve with no
// ledger holds none.
func (p pinsServer) limitReadings(ctx context.Context) ([]ledger.Reading, error) {
	if p.ledgerReader == nil {
		return nil, nil
	}
	readings, err := p.ledgerReader.Readings(ctx)
	if err != nil {
		return nil, fmt.Errorf("read limit readings: %w", err)
	}
	return readings, nil
}

// parentsUpTo returns each parent of dir up to home, nearest first, with home last. A dir that home does not hold, and
// home itself, have no parents.
func parentsUpTo(dir, home string) []string {
	if dir == home || !accountroute.Holds(home, dir) {
		return nil
	}
	var parents []string
	for parent := filepath.Dir(dir); ; parent = filepath.Dir(parent) {
		parents = append(parents, parent)
		if parent == home {
			return parents
		}
	}
}

// knownDirs returns every directory the snapshot's host knows, in order: its pane and headless directories, its step
// workspaces, and the directories of the pins. Each is cleaned, so that a directory written two ways is answered once.
func knownDirs(snap store.PinsSnapshot) []string {
	dirs := make([]string, 0, len(snap.ConversationDirs)+len(snap.StepDirs)+len(snap.Pins))
	for _, dir := range snap.ConversationDirs {
		dirs = append(dirs, filepath.Clean(dir))
	}
	for _, dir := range snap.StepDirs {
		dirs = append(dirs, filepath.Clean(dir))
	}
	for _, pin := range snap.Pins {
		dirs = append(dirs, pin.Dir)
	}
	return dirs
}

// pinsResolver answers directories from one snapshot: the pins and default accountroute.Resolve chooses an account
// with, the conversations of the serving host, which a pin on a directory would move, and what a failover judges by: the
// accounts, the limit readings and the instant now, with the ledger the failover rows of each account are read from.
type pinsResolver struct {
	pins           []accountroute.Pin
	defaultAccount string
	conversations  []string
	accounts       map[string]accountroute.Account
	readings       []ledger.Reading
	now            int64
	ledgerReader   *ledger.Reader
}

// newPinsResolver returns the resolver of snap, with each conversation directory cleaned as countConversations cleans it,
// and the failover judged from accounts, readings and now, reading failover rows from ledgerReader when it is not nil.
func newPinsResolver(
	snap store.PinsSnapshot,
	accounts map[string]store.AccountRouting,
	readings []ledger.Reading,
	now int64,
	ledgerReader *ledger.Reader,
) pinsResolver {
	conversations := make([]string, 0, len(snap.ConversationDirs))
	for _, dir := range snap.ConversationDirs {
		conversations = append(conversations, filepath.Clean(dir))
	}
	return pinsResolver{
		pins:           snap.Pins,
		defaultAccount: snap.Default,
		conversations:  conversations,
		accounts:       store.FailoverAccounts(accounts),
		readings:       readings,
		now:            now,
		ledgerReader:   ledgerReader,
	}
}

// entry answers dir: the account its requests use and the pin holding it, whether it has a pin of its own, the
// conversations a pin on it would move, and the failover its account has now.
func (r pinsResolver) entry(ctx context.Context, dir string) (*orreryv1.PinsResolveEntry, error) {
	held := accountroute.Resolve(r.pins, r.defaultAccount, dir)
	pinned := slices.ContainsFunc(r.pins, func(pin accountroute.Pin) bool { return pin.Dir == dir })
	entry := &orreryv1.PinsResolveEntry{
		Dir:     dir,
		Account: held.Account,
		Pin:     held.Pin,
		Pinned:  pinned,
		Moves:   r.moves(dir, pinned),
	}
	fallback, found, err := r.fallbackOf(ctx, held.Account)
	if err != nil {
		return nil, err
	}
	if found {
		entry.FallbackAccount = fallback.Account
		entry.FallbackClaim = fallback.Claim
		entry.FallbackUntil = fallback.Until
	}
	return entry, nil
}

// fallbackOf returns the account the requests of account run on now when its own account is limited: the newest failover
// row the ledger holds for account whose reset is still ahead gives it, with the claim and reset that failed it over, and
// otherwise the choice accountroute makes now does. It reports false for the caller's own login, and when neither applies.
// An error is a ledger read that failed.
func (r pinsResolver) fallbackOf(ctx context.Context, account string) (accountroute.Failover, bool, error) {
	if account == "" {
		return accountroute.Failover{}, false, nil
	}
	if r.ledgerReader != nil {
		rows, err := r.ledgerReader.FailoverRows(ctx, account)
		if err != nil {
			return accountroute.Failover{}, false, fmt.Errorf("read failover rows of %s: %w", account, err)
		}
		for _, row := range rows {
			claim, until, ok := accountroute.ParseFailoverReason(row.Reason)
			if ok && until > r.now {
				return accountroute.Failover{Account: row.Account, Claim: claim, Until: until}, true, nil
			}
		}
	}
	choice, ok := accountroute.Choose(r.accounts, r.readings, account, r.now)
	return choice, ok, nil
}

// moves counts the conversations a pin on dir would take from the pin or default holding them now: those that, with a pin
// on dir added, accountroute.Resolve gives to that pin. A directory with a pin of its own moves none, because that pin
// already holds its conversations.
func (r pinsResolver) moves(dir string, pinned bool) int64 {
	if pinned {
		return 0
	}
	withPin := slices.Concat(r.pins, []accountroute.Pin{{Dir: dir}})
	var moves int64
	for _, conversation := range r.conversations {
		if accountroute.Resolve(withPin, r.defaultAccount, conversation).Pin == dir {
			moves++
		}
	}
	return moves
}

// conversationsOf returns the conversations on the serving host that the store holds for the pin on dir, which is zero
// when no pin holds them now.
func (p pinsServer) conversationsOf(ctx context.Context, dir string) (int64, error) {
	if p.reader == nil {
		return 0, listError(connect.CodeUnavailable, accountStoreUnavailable)
	}
	snap, err := p.reader.PinsSnapshot(ctx, p.host)
	if err != nil {
		return 0, accountReadError(err, pinsReadMessage)
	}
	return countConversations(snap).byPin[dir], nil
}

// pinCounts is how many conversations each pin holds, keyed by the pin's directory, and how many the default account
// holds.
type pinCounts struct {
	byPin    map[string]int64
	defaults int64
}

// countConversations gives each conversation of the snapshot to the account accountroute.Resolve chooses for its
// directory, first cleaned with filepath.Clean, and counts it under the pin that holds it, or under the default when no
// pin holds it.
func countConversations(snap store.PinsSnapshot) pinCounts {
	counts := pinCounts{byPin: make(map[string]int64, len(snap.Pins))}
	for _, dir := range snap.ConversationDirs {
		held := accountroute.Resolve(snap.Pins, snap.Default, filepath.Clean(dir)).Pin
		if held == "" {
			counts.defaults++
			continue
		}
		counts.byPin[held]++
	}
	return counts
}

// pinOfCounted returns the protobuf form of pin, with its conversations.
func pinOfCounted(pin accountroute.Pin, conversations int64) *orreryv1.Pin {
	return &orreryv1.Pin{
		Dir:           pin.Dir,
		Account:       pin.Account,
		Created:       pin.Created,
		Conversations: conversations,
	}
}

// newPinsHandler returns the path and handler of the Pins service, reading pins from reader for the serving host
// named host and forwarding its commands to commands, as pinsServer does. Resolve judges each fallback from ledgerReader,
// which may be nil. A zero timeout is defaultControlTimeout. Each request reads at most maxControlBody bytes.
func newPinsHandler(
	reader *store.Reader,
	host string,
	commands enginev1connect.AccountsClient,
	timeout time.Duration,
	clock rpcretry.Clock,
	ledgerReader *ledger.Reader,
	opts ...connect.HandlerOption,
) (string, http.Handler) {
	if timeout == 0 {
		timeout = defaultControlTimeout
	}
	options := append([]connect.HandlerOption{connect.WithReadMaxBytes(maxControlBody)}, opts...)
	return orreryv1connect.NewPinsHandler(
		pinsServer{
			reader: reader, host: host, commands: commands, timeout: timeout, clock: clock, ledgerReader: ledgerReader,
		},
		options...,
	)
}
