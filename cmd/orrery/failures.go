package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/cli"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/rpcretry"
	"github.com/joshsymonds/orrery/internal/stepmcp"
	"github.com/joshsymonds/orrery/internal/store"
)

// The verbs of `orrery failures`. Without a verb it lists the ledger's items.
const (
	failuresVerbShow = "show"
	failuresVerbSet  = "set"
)

// failuresName is the name of the subcommand, as its refusals name it.
const failuresName = "failures"

// failuresCommand is a parsed `orrery failures` command line.
type failuresCommand struct {
	verb string                  // "" for the listing, failuresVerbShow or failuresVerbSet
	list *v1.ListFailuresRequest // the request the listing sends
	item int64                   // the ledger item a show names
	set  *v1.SetFailureRequest   // the request a set sends
}

// runFailures runs `orrery failures [--repository PATH] [--open] [--search WORD]`, `orrery failures show ITEM` or
// `orrery failures set [FLAGS] ITEM STATE WORDS...` through orreryd's Failures service on the session socket beside the
// daemon socket. The listing prints each item on one line, with its description on the line under it, and when
// --repository does not limit it, under its repository's path; --open lists only open items, and --search only the
// items whose package, test, file, sign, kind or description holds WORD, compared without case. show prints the
// item's identity, description, state, words and maker, then each of its occurrences. set prints the item's new state,
// its fixing epic and its maker. A read is sent again when orreryd answers Unavailable or a restart cuts the call. A
// set is recorded by orreryd, so only a call that never connected is sent again. A refusal by orreryd, or orreryd
// unreachable, writes the reason to stderr and exits 1. A wrong argument exits 2.
func runFailures(
	ctx context.Context,
	opts globals,
	args []string,
	stdout, stderr io.Writer,
	getenv func(string) string,
) error {
	cmd, err := parseFailures(args)
	if err != nil {
		return err
	}
	socket, err := protocol.SocketPath(opts.daemonSocket, getenv)
	if err != nil {
		return refuseFailures(stderr, cmd.verb, err)
	}
	ledger := enginev1connect.NewFailuresClient(
		cli.SessionHTTPClient(protocol.SessionSocketPath(socket)), cli.SessionBaseURL,
		connect.WithInterceptors(stepmcp.CallerInterceptor(getenv)))
	switch cmd.verb {
	case failuresVerbShow:
		err = showFailure(ctx, ledger, stdout, cmd.item)
	case failuresVerbSet:
		err = setFailure(ctx, ledger, stdout, cmd.set)
	default:
		err = listFailures(ctx, ledger, stdout, cmd.list)
	}
	if err != nil {
		return refuseFailures(stderr, cmd.verb, err)
	}
	return nil
}

// parseFailures reads the arguments of `orrery failures`: show ITEM, set [FLAGS] ITEM STATE WORDS..., or, for the
// listing, none or its flags --repository PATH, --open and --search WORD. An ITEM is a number. Any other arguments are a
// usage error.
func parseFailures(args []string) (failuresCommand, error) {
	switch {
	case len(args) > 0 && args[0] == failuresVerbShow:
		return parseFailuresShow(args[1:])
	case len(args) > 0 && args[0] == failuresVerbSet:
		return parseFailuresSet(args[1:])
	default:
		return parseFailuresList(args)
	}
}

// parseFailuresList reads the arguments of the listing: its flags, --repository PATH, --open and --search WORD, each
// optional. The path is made absolute, since orreryd resolves no path a caller gives relative to the caller's directory.
func parseFailuresList(args []string) (failuresCommand, error) {
	flags := flag.NewFlagSet("orrery failures", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	repository := flags.String("repository", "", "the repository whose items are listed")
	open := flags.Bool("open", false, "list only the open items")
	search := flags.String("search", "", "list only the items whose fields or description hold this text")
	if err := flags.Parse(args); err != nil {
		return failuresCommand{}, usagef("failures: %w", err)
	}
	if flags.NArg() != 0 {
		return failuresCommand{}, usagef("failures: want [--repository PATH] [--open] [--search WORD]")
	}
	list := &v1.ListFailuresRequest{Open: *open, Search: *search}
	if *repository != "" {
		abs, err := filepath.Abs(*repository)
		if err != nil {
			return failuresCommand{}, fmt.Errorf("failures: %w", err)
		}
		list.Repository = abs
	}
	return failuresCommand{list: list}, nil
}

// parseFailuresShow reads the arguments of `orrery failures show`: exactly one ITEM.
func parseFailuresShow(args []string) (failuresCommand, error) {
	if len(args) != 1 {
		return failuresCommand{}, usagef("failures show: want ITEM")
	}
	item, err := failureItem(args[0], "failures show")
	if err != nil {
		return failuresCommand{}, err
	}
	return failuresCommand{verb: failuresVerbShow, item: item}, nil
}

// parseFailuresSet reads the arguments of `orrery failures set`: the flags, then an ITEM, a STATE and WORDS, which are
// at least one word that is not blank. The flags name the maker: --quote makes it owner_conversation, --reason makes it
// conversation, with --design and --delegation naming the delegation it rests on, and neither makes it owner_serve. The
// flags come first, since the flag package stops at the first positional argument. The words are joined with single
// spaces.
func parseFailuresSet(args []string) (failuresCommand, error) {
	flags := flag.NewFlagSet("orrery failures set", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	epic := flags.String("epic", "", "the epic fixing the item")
	quote := flags.String("quote", "", "the owner's words, for the owner in the conversation")
	reason := flags.String("reason", "", "why the conversation decides")
	design := flags.String("design", "", "the design whose delegation the conversation rests on")
	delegation := flags.Int64("delegation", 0, "the seq of that delegation in the design's delegations")
	if err := flags.Parse(args); err != nil {
		return failuresCommand{}, usagef("failures set: %w", err)
	}
	given := make(map[string]bool)
	flags.Visit(func(f *flag.Flag) { given[f.Name] = true })
	switch {
	case given["quote"] && given["reason"]:
		return failuresCommand{}, usagef("failures set: --quote and --reason name two makers; give one")
	case !given["reason"] && (given["design"] || given["delegation"]):
		return failuresCommand{}, usagef("failures set: --design and --delegation name the delegation a conversation " +
			"rests on; give --reason with them")
	}
	rest := flags.Args()
	if len(rest) < 3 {
		return failuresCommand{}, usagef("failures set: want ITEM STATE WORDS...")
	}
	item, err := failureItem(rest[0], "failures set")
	if err != nil {
		return failuresCommand{}, err
	}
	if strings.TrimSpace(rest[1]) == "" {
		return failuresCommand{}, usagef("failures set: want STATE")
	}
	words := strings.Join(rest[2:], " ")
	if strings.TrimSpace(words) == "" {
		return failuresCommand{}, usagef("failures set: want WORDS")
	}
	req := &v1.SetFailureRequest{
		Item: item, State: rest[1], Words: words, Epic: *epic,
		Maker: &v1.FailureMaker{Kind: store.StageMakerOwnerServe},
	}
	switch {
	case given["quote"]:
		req.Maker = &v1.FailureMaker{Kind: store.StageMakerOwnerConversation, Quote: *quote}
	case given["reason"]:
		req.Maker = &v1.FailureMaker{
			Kind: store.StageMakerConversation, Reason: *reason, Design: *design, Delegation: *delegation,
		}
	}
	return failuresCommand{verb: failuresVerbSet, set: req}, nil
}

// failureItem reads the ledger item arg names, a number, for the usage of the form the subcommand names.
func failureItem(arg, form string) (int64, error) {
	item, err := strconv.ParseInt(arg, 10, 64)
	if err != nil {
		return 0, usagef("%s: ITEM is a number, not %q", form, arg)
	}
	return item, nil
}

// showFailure calls GetFailure for item and writes the item and each of its occurrences.
func showFailure(ctx context.Context, ledger enginev1connect.FailuresClient, stdout io.Writer, item int64) error {
	got, err := evidenceCall(ctx, rpcretry.SystemClock{}, rpcretry.Unavailable,
		func(callCtx context.Context) (*connect.Response[v1.GetFailureResponse], error) {
			return ledger.GetFailure(callCtx, connect.NewRequest(&v1.GetFailureRequest{Item: item}))
		})
	if err != nil {
		return err
	}
	return writeFailure(stdout, got.Msg.GetItem(), got.Msg.GetOccurrences())
}

// writeFailure writes item as `orrery failures show` prints it: its identity, description, state and words, then each
// occurrence in the order orreryd gives, with the key lines the occurrence has indented under it.
func writeFailure(stdout io.Writer, item *v1.FailureItem, occurrences []*v1.FailureOccurrence) error {
	identity := item.GetIdentity()
	var text strings.Builder
	fmt.Fprintf(&text, "item %d\n", item.GetId())
	fmt.Fprintf(&text, "state %s\n", orDash(item.GetState()))
	fmt.Fprintf(&text, "words %s\n", orDash(item.GetWords()))
	writeFailureMaker(&text, item)
	fmt.Fprintf(&text, "package %s\n", orDash(identity.GetPackage()))
	fmt.Fprintf(&text, "test %s\n", orDash(identity.GetTest()))
	fmt.Fprintf(&text, "file %s\n", orDash(identity.GetFile()))
	fmt.Fprintf(&text, "sign %s\n", orDash(identity.GetSign()))
	fmt.Fprintf(&text, "kind %s\n", orDash(identity.GetKind()))
	fmt.Fprintf(&text, "description %s\n", orDash(identity.GetDescription()))
	fmt.Fprintf(&text, "occurrences %d\n", len(occurrences))
	for _, occurrence := range occurrences {
		fmt.Fprintf(&text, "occurrence %d epic=%s source=%s commit=%s ruling=%s time=%s\n",
			occurrence.GetId(), orDash(occurrence.GetEpic()), orDash(occurrence.GetSource()),
			orDash(occurrence.GetCommit()), orDash(occurrence.GetRuling()), failureTime(occurrence.GetCreated()))
		if keyLines := strings.TrimRight(occurrence.GetKeyLines(), "\n"); keyLines != "" {
			for _, line := range strings.Split(keyLines, "\n") {
				fmt.Fprintf(&text, "  %s\n", line)
			}
		}
	}
	_, err := io.WriteString(stdout, text.String())
	return errors.Join(err)
}

// writeFailureMaker writes the epic fixing item and the maker that moved it, as show prints them after the words. Each
// line is written only when item has what it names, so an item no one has moved reads as it did before: the fixing
// epic, the maker's kind, then the quote, reason, design, delegation and delegation words the maker gives.
func writeFailureMaker(text *strings.Builder, item *v1.FailureItem) {
	if epic := item.GetFixingEpic(); epic != "" {
		fmt.Fprintf(text, "fixing epic %s\n", epic)
	}
	maker := item.GetMaker()
	if maker.GetKind() == "" {
		return
	}
	fmt.Fprintf(text, "maker %s\n", maker.GetKind())
	if quote := maker.GetQuote(); quote != "" {
		fmt.Fprintf(text, "quote %s\n", quote)
	}
	if reason := maker.GetReason(); reason != "" {
		fmt.Fprintf(text, "reason %s\n", reason)
	}
	if design := maker.GetDesign(); design != "" {
		fmt.Fprintf(text, "design %s\n", design)
	}
	if delegation := maker.GetDelegation(); delegation != 0 {
		fmt.Fprintf(text, "delegation %d\n", delegation)
	}
	if words := maker.GetDelegationWords(); words != "" {
		fmt.Fprintf(text, "delegation words %s\n", words)
	}
}

// listFailures calls ListFailures with req, for every repository when it names none, and writes the items. A read is
// sent again when orreryd answers Unavailable or a restart cuts the call.
func listFailures(
	ctx context.Context,
	ledger enginev1connect.FailuresClient,
	stdout io.Writer,
	req *v1.ListFailuresRequest,
) error {
	listed, err := evidenceCall(ctx, rpcretry.SystemClock{}, rpcretry.Unavailable,
		func(callCtx context.Context) (*connect.Response[v1.ListFailuresResponse], error) {
			return ledger.ListFailures(callCtx, connect.NewRequest(req))
		})
	if err != nil {
		return err
	}
	return writeFailureList(stdout, listed.Msg.GetItems(), req.GetRepository() == "")
}

// writeFailureList writes each item on one line, with its description, when it has one, on the line under it,
// indented (failureDescriptionLine). When headers is set, the items are grouped under their repository's path, which is
// written on a line of its own: the repositories come in the order their first items come, and each repository's items
// keep the order orreryd gives.
func writeFailureList(stdout io.Writer, items []*v1.FailureItem, headers bool) error {
	repositories := make([]string, 0, len(items))
	byRepository := make(map[string][]*v1.FailureItem, len(items))
	for _, item := range items {
		repository := item.GetRepository()
		if _, seen := byRepository[repository]; !seen {
			repositories = append(repositories, repository)
		}
		byRepository[repository] = append(byRepository[repository], item)
	}
	var text strings.Builder
	for _, repository := range repositories {
		if headers {
			fmt.Fprintln(&text, repository)
		}
		for _, item := range byRepository[repository] {
			fmt.Fprintln(&text, failureLine(item))
			if line := failureDescriptionLine(item); line != "" {
				fmt.Fprintln(&text, line)
			}
		}
	}
	_, err := io.WriteString(stdout, text.String())
	return errors.Join(err)
}

// failureLine returns the line the listing prints for item: its id, its identity's package, test, file or sign and
// kind, its state, its occurrence count, and its newest occurrence's epic, ruling and time.
func failureLine(item *v1.FailureItem) string {
	newest := item.GetNewest()
	return strings.Join(slices.Concat(
		[]string{strconv.FormatInt(item.GetId(), 10)},
		identityFields(item.GetIdentity()),
		[]string{
			orDash(item.GetState()),
			strconv.FormatInt(item.GetOccurrenceCount(), 10),
			orDash(newest.GetEpic()),
			orDash(newest.GetRuling()),
			failureTime(newest.GetCreated()),
		},
	), " ")
}

// failureDescriptionLine returns the line the listing prints under item: its description, with each run of white
// space made one space, after two spaces and "description ", or "" when it has none.
func failureDescriptionLine(item *v1.FailureItem) string {
	description := strings.Join(strings.Fields(item.GetIdentity().GetDescription()), " ")
	if description == "" {
		return ""
	}
	return "  description " + description
}

// identityFields returns the package, test, file or sign, and kind of identity, each as the listing prints it. The file
// stands in the field when the failure names one, and the sign otherwise.
func identityFields(identity *v1.FailureIdentity) []string {
	place := identity.GetFile()
	if place == "" {
		place = identity.GetSign()
	}
	return []string{
		orDash(identity.GetPackage()),
		orDash(identity.GetTest()),
		orDash(place),
		orDash(identity.GetKind()),
	}
}

// setFailure calls SetFailure with req and writes the item's new state, fixing epic and maker.
func setFailure(
	ctx context.Context,
	ledger enginev1connect.FailuresClient,
	stdout io.Writer,
	req *v1.SetFailureRequest,
) error {
	set, err := evidenceCall(ctx, rpcretry.SystemClock{}, rpcretry.NeverConnected,
		func(callCtx context.Context) (*connect.Response[v1.SetFailureResponse], error) {
			return ledger.SetFailure(callCtx, connect.NewRequest(req))
		})
	if err != nil {
		return err
	}
	return writeFailureSet(stdout, set.Msg.GetItem())
}

// writeFailureSet writes the state, fixing epic and maker of the item a set moved, one labeled line each.
func writeFailureSet(stdout io.Writer, item *v1.FailureItem) error {
	var text strings.Builder
	fmt.Fprintf(&text, "state %s\n", orDash(item.GetState()))
	fmt.Fprintf(&text, "fixing epic %s\n", orDash(item.GetFixingEpic()))
	fmt.Fprintf(&text, "maker %s\n", orDash(item.GetMaker().GetKind()))
	_, err := io.WriteString(stdout, text.String())
	return errors.Join(err)
}

// refuseFailures writes why the verb of `orrery failures` did not happen and returns the error that exits 1. verb is ""
// for the listing.
func refuseFailures(stderr io.Writer, verb string, err error) error {
	what := failuresName
	if verb != "" {
		what += " " + verb
	}
	fmt.Fprintf(stderr, "orrery %s: %v\n", what, err)
	return statusError{code: exitFailure}
}

// orDash returns text, or a dash when text is empty, so that each field the listing and show print is one word.
func orDash(text string) string {
	if text == "" {
		return "-"
	}
	return text
}

// failureTime returns unix seconds as the UTC time, in RFC 3339, that the listing and show print.
func failureTime(unix int64) string {
	return time.Unix(unix, 0).UTC().Format(time.RFC3339)
}
