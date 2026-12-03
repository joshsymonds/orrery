package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/cli"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/rpcretry"
	"github.com/joshsymonds/orrery/internal/stepmcp"
)

// The verbs of `orrery upkeep`. Without a verb it lists the authorizations.
const (
	upkeepVerbGrant  = "grant"
	upkeepVerbRevoke = "revoke"
)

// upkeepName is the name of the subcommand, as its refusals name it.
const upkeepName = "upkeep"

// upkeepCommand is a parsed `orrery upkeep` command line.
type upkeepCommand struct {
	verb       string // "" for the listing, upkeepVerbGrant or upkeepVerbRevoke
	repository string // the absolute path a grant or a revoke names
	words      string // the owner's words a grant or a revoke is made with
}

// runUpkeep runs `orrery upkeep`, `orrery upkeep grant REPOSITORY WORDS...` or
// `orrery upkeep revoke REPOSITORY WORDS...` through orreryd's Upkeep service on the session socket beside the daemon
// socket. The listing prints each authorization on a line of its own, with its upkeep epics indented under it. grant
// and revoke print the reply orreryd gives. The calls carry the caller's session or tmux pane, when the environment
// names one, so orreryd refuses a grant or a revoke made from a conversation or a step. A grant or revoke is recorded
// by orreryd, so only a call that never connected is sent again. A refusal by orreryd, or orreryd unreachable, writes
// the reason to stderr and exits 1. A wrong argument exits 2.
func runUpkeep(
	ctx context.Context,
	opts globals,
	args []string,
	stdout, stderr io.Writer,
	getenv func(string) string,
) error {
	cmd, err := parseUpkeep(args)
	if err != nil {
		return err
	}
	socket, err := protocol.SocketPath(opts.daemonSocket, getenv)
	if err != nil {
		return refuseUpkeep(stderr, cmd.verb, err)
	}
	upkeep := enginev1connect.NewUpkeepClient(
		cli.SessionHTTPClient(protocol.SessionSocketPath(socket)), cli.SessionBaseURL,
		connect.WithInterceptors(stepmcp.CallerInterceptor(getenv)))
	switch cmd.verb {
	case upkeepVerbGrant:
		err = grantUpkeep(ctx, upkeep, stdout, cmd.repository, cmd.words)
	case upkeepVerbRevoke:
		err = revokeUpkeep(ctx, upkeep, stdout, cmd.repository, cmd.words)
	default:
		err = listUpkeep(ctx, upkeep, stdout)
	}
	if err != nil {
		return refuseUpkeep(stderr, cmd.verb, err)
	}
	return nil
}

// parseUpkeep reads the arguments of `orrery upkeep`: none for the listing, or grant or revoke with a REPOSITORY and
// the WORDS the owner wrote.
func parseUpkeep(args []string) (upkeepCommand, error) {
	if len(args) == 0 {
		return upkeepCommand{}, nil
	}
	switch args[0] {
	case upkeepVerbGrant, upkeepVerbRevoke:
		return parseUpkeepChange(args[0], args[1:])
	default:
		return upkeepCommand{}, usagef("upkeep: want grant, revoke, or no verb to list")
	}
}

// parseUpkeepChange reads the arguments of a grant or a revoke: REPOSITORY, which is not blank and is made absolute,
// since orreryd resolves no path a caller gives relative to the caller's directory, then WORDS..., which are at least
// one word that is not blank. The words are joined with single spaces.
func parseUpkeepChange(verb string, args []string) (upkeepCommand, error) {
	if len(args) < 2 {
		return upkeepCommand{}, usagef("upkeep %s: want REPOSITORY WORDS...", verb)
	}
	if strings.TrimSpace(args[0]) == "" {
		return upkeepCommand{}, usagef("upkeep %s: want REPOSITORY, not blank", verb)
	}
	words := strings.Join(args[1:], " ")
	if strings.TrimSpace(words) == "" {
		return upkeepCommand{}, usagef("upkeep %s: want WORDS", verb)
	}
	abs, err := filepath.Abs(args[0])
	if err != nil {
		return upkeepCommand{}, fmt.Errorf("upkeep %s: %w", verb, err)
	}
	return upkeepCommand{verb: verb, repository: abs, words: words}, nil
}

// grantUpkeep calls GrantUpkeep for repository with words and writes the reply orreryd gives. Only a call that never
// connected is sent again.
func grantUpkeep(
	ctx context.Context,
	upkeep enginev1connect.UpkeepClient,
	stdout io.Writer,
	repository, words string,
) error {
	granted, err := evidenceCall(ctx, rpcretry.SystemClock{}, rpcretry.NeverConnected,
		func(callCtx context.Context) (*connect.Response[v1.GrantUpkeepResponse], error) {
			return upkeep.GrantUpkeep(callCtx, connect.NewRequest(&v1.GrantUpkeepRequest{
				Repository: repository, Words: words,
			}))
		})
	if err != nil {
		return err
	}
	return writeUpkeepReply(stdout, granted.Msg.GetReply())
}

// revokeUpkeep calls RevokeUpkeep for repository with words and writes the reply orreryd gives, which names any live
// upkeep epic. Only a call that never connected is sent again.
func revokeUpkeep(
	ctx context.Context,
	upkeep enginev1connect.UpkeepClient,
	stdout io.Writer,
	repository, words string,
) error {
	revoked, err := evidenceCall(ctx, rpcretry.SystemClock{}, rpcretry.NeverConnected,
		func(callCtx context.Context) (*connect.Response[v1.RevokeUpkeepResponse], error) {
			return upkeep.RevokeUpkeep(callCtx, connect.NewRequest(&v1.RevokeUpkeepRequest{
				Repository: repository, Words: words,
			}))
		})
	if err != nil {
		return err
	}
	return writeUpkeepReply(stdout, revoked.Msg.GetReply())
}

// listUpkeep calls ListUpkeep and writes the authorizations. A read is sent again when orreryd answers Unavailable or a
// restart cuts the call.
func listUpkeep(ctx context.Context, upkeep enginev1connect.UpkeepClient, stdout io.Writer) error {
	listed, err := evidenceCall(ctx, rpcretry.SystemClock{}, rpcretry.Unavailable,
		func(callCtx context.Context) (*connect.Response[v1.ListUpkeepResponse], error) {
			return upkeep.ListUpkeep(callCtx, connect.NewRequest(&v1.ListUpkeepRequest{}))
		})
	if err != nil {
		return err
	}
	return writeUpkeepList(stdout, listed.Msg.GetAuthorizations())
}

// writeUpkeepReply writes reply, the text the owner reads, on a line of its own.
func writeUpkeepReply(stdout io.Writer, reply string) error {
	_, err := fmt.Fprintln(stdout, reply)
	return errors.Join(err)
}

// writeUpkeepList writes each authorization as upkeepAuthorizationLine gives it, each followed by a line for each of
// its upkeep epics, indented, in the order orreryd gives.
func writeUpkeepList(stdout io.Writer, authorizations []*v1.UpkeepAuthorization) error {
	var text strings.Builder
	for _, authorization := range authorizations {
		fmt.Fprintln(&text, upkeepAuthorizationLine(authorization))
		for _, epic := range authorization.GetEpics() {
			fmt.Fprintf(&text, "  %s\n", upkeepEpicLine(epic))
		}
	}
	_, err := io.WriteString(stdout, text.String())
	return errors.Join(err)
}

// upkeepAuthorizationLine returns the line the listing prints for authorization: its id, whether it is live or revoked,
// its repository, when it was granted and with what words, and, once it is revoked, when and with what words it was.
func upkeepAuthorizationLine(authorization *v1.UpkeepAuthorization) string {
	state := "live"
	if authorization.GetRevoked() != 0 {
		state = "revoked"
	}
	line := fmt.Sprintf("authorization %d %s repository=%s granted=%s words=%q",
		authorization.GetId(), state, orDash(authorization.GetRepository()),
		upkeepTime(authorization.GetGranted()), authorization.GetWords())
	if authorization.GetRevoked() != 0 {
		line += fmt.Sprintf(" revoked=%s revoke_words=%q",
			upkeepTime(authorization.GetRevoked()), authorization.GetRevokeWords())
	}
	return line
}

// upkeepEpicLine returns the line the listing prints for one upkeep epic: its id, its phase, the ids of the ledger
// items it works on, when it was created, and when and in which phase it settled.
func upkeepEpicLine(epic *v1.UpkeepEpic) string {
	items := make([]string, 0, len(epic.GetItems()))
	for _, item := range epic.GetItems() {
		items = append(items, strconv.FormatInt(item, 10))
	}
	return fmt.Sprintf("epic %s phase=%s items=%s created=%s settled=%s settled_phase=%s",
		orDash(epic.GetEpic()), orDash(epic.GetPhase()), orDash(strings.Join(items, ",")),
		upkeepTime(epic.GetCreated()), upkeepTime(epic.GetSettled()), orDash(epic.GetSettledPhase()))
}

// upkeepTime returns unix seconds as the listing prints them, or a dash for the zero the wire carries for no time yet.
func upkeepTime(unix int64) string {
	if unix == 0 {
		return "-"
	}
	return failureTime(unix)
}

// refuseUpkeep writes why the verb of `orrery upkeep` did not happen and returns the error that exits 1. verb is "" for
// the listing.
func refuseUpkeep(stderr io.Writer, verb string, err error) error {
	what := upkeepName
	if verb != "" {
		what += " " + verb
	}
	fmt.Fprintf(stderr, "orrery %s: %v\n", what, err)
	return statusError{code: exitFailure}
}
