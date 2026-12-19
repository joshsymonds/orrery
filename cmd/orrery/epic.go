package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/stepmcp"
)

// epicKickForm names the form of `orrery change kick`.
const epicKickForm = "kick ID TEXT"

const upgradeForm = "upgrade-proof ID BASE REASON"

// epicTakeMainForm names the form of `orrery change take-main`.
const epicTakeMainForm = "take-main ID REASON"

// epicRetryForm names the form of `orrery change retry`.
const epicRetryForm = "retry ID [NODE]"

// epicReleaseForm names the form of `orrery change release`.
const epicReleaseForm = "release ID"

// epicCloseForm names the form of `orrery change close`.
const epicCloseForm = "close ID --as superseded|shipped|abandoned [--by CHANGE]"

// epicAmendForm names the form of `orrery change amend`.
const epicAmendForm = "amend ID R<n> --item JSON [--reason TEXT]"

// epicLineageForm names the form of `orrery change lineage`.
const epicLineageForm = "lineage [--change ID] [--escalated]"

// epicGetForm names the form of `orrery change get`.
const epicGetForm = "get ID [--part PART] [--task T<n>] [--question Q<n>] [--decision ID] " +
	"[--turn N] [--requirement ID] [--amendment A<n>] [--offset N] [--limit N]"

// epicForms names every form of `orrery change`, for the usage error of a missing or unknown verb.
const epicForms = epicGetForm + ", list, follow, " +
	epicAnswerForm + ", " +
	"pause ID, resume ID, stop ID, steer ID, " + epicKickForm + ", " + upgradeForm + ", " + epicTakeMainForm + ", " + epicRetryForm + ", " +
	epicReleaseForm + ", " + epicShippingForm + ", " + epicCloseForm + ", " + epicAmendForm + ", " + epicLineageForm

// epicAnswerForm names the form of `orrery change answer`. --check and --max name the wait a choice that waits holds.
const epicAnswerForm = "answer CHANGE --id ID [--question QN] [--choice C] [TEXT] [--check D] [--max D]"

// epicListVerb is the verb of `orrery change list`. The tmux list command spells it the same way, so it is named here.
const epicListVerb = "list"

// epicIDArgs is the arguments of a change tool that takes one id.
type epicIDArgs struct {
	ID string `json:"id"`
}

// epicGetArgs is the arguments of change_get. Each string is omitted when its flag is not given, and Offset and Limit are
// omitted when theirs is not, so `get ID` alone sends only the id.
type epicGetArgs struct {
	ID          string `json:"id"`
	Part        string `json:"part,omitempty"`
	Task        string `json:"task,omitempty"`
	Question    string `json:"question,omitempty"`
	Decision    string `json:"decision,omitempty"`
	Turn        string `json:"turn,omitempty"`
	Requirement string `json:"requirement,omitempty"`
	Amendment   string `json:"amendment,omitempty"`
	Offset      *int   `json:"offset,omitempty"`
	Limit       *int   `json:"limit,omitempty"`
}

// epicRetryArgs is the arguments of change_retry. Node is omitted when the form names none, which ends the change's park.
type epicRetryArgs struct {
	ID   string `json:"id"`
	Node string `json:"node,omitempty"`
}

// epicKickArgs is the arguments of change_kick: the change's id and the owner's text.
type epicKickArgs struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

// epicTakeMainArgs is the arguments of change_take_main: the change's id and why it takes origin's default branch.
type epicTakeMainArgs struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

// epicCloseArgs is the arguments of change_close. By is omitted when the form names none.
type epicCloseArgs struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	By   string `json:"by,omitempty"`
}

// epicAmendArgs is the arguments of change_amend: the change's id, the Requirement, the evidence item as the JSON the form
// gave, and the reason, omitted when the form names none.
type epicAmendArgs struct {
	ID          string          `json:"id"`
	Requirement string          `json:"requirement"`
	Item        json.RawMessage `json:"item"`
	Reason      string          `json:"reason,omitempty"`
}

// epicAnswerArgs is the arguments of change_answer. Question and Choice are omitted for a note, and Check and Max when
// none is given.
type epicAnswerArgs struct {
	EpicID   string `json:"changeId"`
	ID       string `json:"id"`
	Question string `json:"question,omitempty"`
	Choice   string `json:"choice,omitempty"`
	Check    string `json:"check,omitempty"`
	Max      string `json:"max,omitempty"`
	Text     string `json:"text"`
}

// epicCommand implements `orrery change`. Each form turns its arguments into the arguments of the change tool change_<verb>
// and calls that tool through stepmcp.Table.Call on table, as the MCP server does. It prints the tool's result text on
// stdout with a newline. A refusal returns an error carrying the tool's text and prints nothing. For answer, the rest
// of the acknowledgement's warning line is also printed on stderr. A wrong form returns a usage error naming the form
// it wants.
// lineage reads the Epics client directly instead of calling a change tool.
func epicCommand(
	ctx context.Context, table *stepmcp.Table, epics enginev1connect.EpicsClient, args []string,
	stdout, stderr io.Writer,
) error {
	if len(args) == 0 {
		return epicForm(epicForms)
	}
	verb, rest := args[0], args[1:]
	switch verb {
	case "answer":
		return epicAnswer(ctx, table, rest, stdout, stderr)
	case epicListVerb:
		return epicNoArgs(ctx, table, verb, "change_list", map[string]string{}, rest, stdout)
	case "follow":
		return epicNoArgs(ctx, table, verb, "change_follow", struct{}{}, rest, stdout)
	case getVerb:
		return epicGet(ctx, table, rest, stdout)
	case "pause", "resume", "stop", "steer":
		return epicByID(ctx, table, verb, rest, stdout)
	case "kick":
		return epicKick(ctx, table, rest, stdout)
	case "upgrade-proof":
		return epicUpgradeProof(ctx, table, rest, stdout)
	case "take-main":
		return epicTakeMain(ctx, table, rest, stdout)
	case "retry":
		return epicRetry(ctx, table, rest, stdout)
	case "shipping":
		return epicShipping(ctx, table, rest, stdout)
	case "release":
		return epicRelease(ctx, table, rest, stdout)
	case "close":
		return epicClose(ctx, table, rest, stdout)
	case "amend":
		return epicAmend(ctx, table, rest, stdout)
	case "lineage":
		return epicLineage(ctx, epics, rest, stdout)
	default:
		return epicForm(epicForms)
	}
}

// epicByID implements a form of verb that takes the change's id alone, `pause ID`, `resume ID`, `stop ID` or `steer ID`:
// it calls the tool change_<verb> with the id, or returns the usage error of verb when rest is not one argument.
func epicByID(
	ctx context.Context, table *stepmcp.Table, verb string, rest []string, stdout io.Writer,
) error {
	if len(rest) != 1 {
		return epicForm(verb + " ID")
	}
	return epicInvoke(ctx, table, "change_"+verb, epicIDArgs{ID: rest[0]}, stdout)
}

// epicNoArgs implements a form of verb that takes no arguments: it calls tool with value, or returns the usage error of
// verb when rest is not empty.
func epicNoArgs(
	ctx context.Context, table *stepmcp.Table, verb, tool string, value any, rest []string,
	stdout io.Writer,
) error {
	if len(rest) != 0 {
		return epicForm(verb)
	}
	return epicInvoke(ctx, table, tool, value, stdout)
}

// epicGet prints a change summary or one keyed part. The flags given are sent as the arguments of
// change_get, which reads the part, item or page they name. A form without an ID, with an ID that starts with '-', with a
// positional argument left after the flags, or with an --offset or --limit that is not an integer is a usage error, and
// calls nothing. Any other refusal is change_get's to give.
func epicGet(ctx context.Context, table *stepmcp.Table, rest []string, stdout io.Writer) error {
	if len(rest) == 0 || strings.HasPrefix(rest[0], "-") {
		return epicForm(epicGetForm)
	}
	flags := flag.NewFlagSet("change get", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	part := flags.String("part", "", "the part to read, such as tasks, or one item such as task")
	task := flags.String("task", "", "the task to read, such as T3, with --part task")
	question := flags.String("question", "", "the question to read, such as Q2, with --part question")
	decision := flags.String("decision", "", "the decision to read, such as DL3, with --part decision")
	turn := flags.String("turn", "", "the turn to read, such as 3, with --part turn")
	requirement := flags.String("requirement", "", "canonical requirement id, with --part requirement")
	amendment := flags.String("amendment", "", "amendment id, with --part amendment")
	offset := flags.Int("offset", 0, "the first item, or rune of a text part, to read")
	limit := flags.Int("limit", 0, "the most items, or runes of a text part, to read")
	if err := flags.Parse(rest[1:]); err != nil || flags.NArg() != 0 {
		return epicFlagForm(epicGetForm, err)
	}
	given := make(map[string]bool)
	flags.Visit(func(f *flag.Flag) { given[f.Name] = true })
	args := epicGetArgs{
		ID:          rest[0],
		Part:        *part,
		Task:        *task,
		Question:    *question,
		Decision:    *decision,
		Turn:        *turn,
		Requirement: *requirement,
		Amendment:   *amendment,
	}
	if given["offset"] {
		args.Offset = offset
	}
	if given["limit"] {
		args.Limit = limit
	}
	return epicInvoke(ctx, table, "change_get", args, stdout)
}

// epicKick implements `kick ID TEXT`. TEXT is the owner's words, which the planner reads at the change's next plan run.
func epicKick(ctx context.Context, table *stepmcp.Table, rest []string, stdout io.Writer) error {
	if len(rest) != 2 {
		return epicForm(epicKickForm)
	}
	return epicInvoke(ctx, table, "change_kick", epicKickArgs{ID: rest[0], Text: rest[1]}, stdout)
}

// epicTakeMain implements `take-main ID REASON`. REASON says why the change takes origin's default branch now, and is
// recorded on the change's decision.
func epicTakeMain(ctx context.Context, table *stepmcp.Table, rest []string, stdout io.Writer) error {
	if len(rest) != 2 {
		return epicForm(epicTakeMainForm)
	}
	return epicInvoke(ctx, table, "change_take_main", epicTakeMainArgs{ID: rest[0], Reason: rest[1]}, stdout)
}

// epicRetry implements `retry ID [NODE]`. With NODE, that node reruns: its parked runs, or its latest integrate run when
// that run ended failed. Without NODE the change's park ends. An empty NODE is a usage error, since sending it would
// silently end the park.
func epicRetry(ctx context.Context, table *stepmcp.Table, rest []string, stdout io.Writer) error {
	switch {
	case len(rest) == 1:
		return epicInvoke(ctx, table, "change_retry", epicRetryArgs{ID: rest[0]}, stdout)
	case len(rest) == 2 && rest[1] != "":
		return epicInvoke(ctx, table, "change_retry", epicRetryArgs{ID: rest[0], Node: rest[1]}, stdout)
	default:
		return epicForm(epicRetryForm)
	}
}

// epicRelease implements `release ID`. The ID alone is sent as the arguments of change_release, which resumes a stopped
// release or releases a change that ended with gaps; a flag or a further argument is a usage error.
func epicRelease(ctx context.Context, table *stepmcp.Table, rest []string, stdout io.Writer) error {
	if len(rest) != 1 || strings.HasPrefix(rest[0], "-") {
		return epicForm(epicReleaseForm)
	}
	return epicInvoke(ctx, table, "change_release", epicIDArgs{ID: rest[0]}, stdout)
}

// epicClose implements `close ID --as KIND [--by CHANGE]`. KIND is superseded, shipped or abandoned, and superseded needs
// --by to name the change that replaces ID. A form that breaks either rule is a usage error, and calls nothing. Any other
// refusal of the close is the service's to give.
func epicClose(ctx context.Context, table *stepmcp.Table, rest []string, stdout io.Writer) error {
	if len(rest) == 0 || strings.HasPrefix(rest[0], "-") {
		return epicForm(epicCloseForm)
	}
	flags := flag.NewFlagSet("change close", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	kind := flags.String("as", "", "the close kind: superseded, shipped or abandoned")
	by := flags.String("by", "", "the change that replaces this one, which superseded requires")
	if err := flags.Parse(rest[1:]); err != nil || flags.NArg() != 0 {
		return epicFlagForm(epicCloseForm, err)
	}
	if !epicCloseKind(*kind) || (*kind == "superseded" && *by == "") {
		return epicForm(epicCloseForm)
	}
	return epicInvoke(ctx, table, "change_close", epicCloseArgs{ID: rest[0], Kind: *kind, By: *by}, stdout)
}

// epicAmend implements `amend ID R<n> --item JSON [--reason TEXT]`. JSON is the whole evidence item the Requirement
// should hold, in the field names the change_amend tool takes. A form without both ids, without --item, or whose --item is
// not a JSON object is a usage error, and calls nothing. Any other refusal of the amendment is the service's to give.
func epicAmend(ctx context.Context, table *stepmcp.Table, rest []string, stdout io.Writer) error {
	if len(rest) < 2 || strings.HasPrefix(rest[0], "-") || strings.HasPrefix(rest[1], "-") {
		return epicForm(epicAmendForm)
	}
	flags := flag.NewFlagSet("change amend", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	item := flags.String("item", "", "the evidence item the Requirement should hold, as JSON")
	reason := flags.String("reason", "", "why the item is amended")
	if err := flags.Parse(rest[2:]); err != nil || flags.NArg() != 0 {
		return epicFlagForm(epicAmendForm, err)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal([]byte(*item), &object); err != nil || object == nil {
		return epicForm(epicAmendForm)
	}
	return epicInvoke(ctx, table, "change_amend", epicAmendArgs{
		ID: rest[0], Requirement: rest[1], Item: json.RawMessage(*item), Reason: *reason,
	}, stdout)
}

// epicCloseKind reports whether kind is one `orrery change close --as` takes: superseded, shipped or abandoned.
func epicCloseKind(kind string) bool {
	switch kind {
	case "superseded", "shipped", "abandoned":
		return true
	}
	return false
}

// epicForm returns the usage error for `orrery change` given the wrong arguments; form names the form it takes.
func epicForm(form string) error {
	return usageError{msg: "change: want " + form}
}

// epicFlagForm returns the usage error for `orrery change` whose flags parsed to err, or left arguments over when err is
// nil; form names the form it takes. A help flag is a request for the usage, so its error is the parse's own.
func epicFlagForm(form string, err error) error {
	if errors.Is(err, flag.ErrHelp) {
		return err
	}
	return epicForm(form)
}

// epicAnswer implements `answer CHANGE --id ID [--question QN] [--choice C] [TEXT] [--check D] [--max D]`. TEXT may be left
// out only when --choice is given; the service refuses the answers that need text it does not get. --check and --max
// are the Go durations of the wait a choice that waits holds the change to, and the service refuses them for any other.
func epicAnswer(
	ctx context.Context, table *stepmcp.Table, rest []string, stdout, stderr io.Writer,
) error {
	if len(rest) == 0 || strings.HasPrefix(rest[0], "-") {
		return epicForm(epicAnswerForm)
	}
	flags := flag.NewFlagSet("change answer", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	id := flags.String("id", "", "the decision's id")
	question := flags.String("question", "", "the Q<n> the decision answers; omit it for a note")
	choice := flags.String("choice", "", "the choice the decision gives the question: a declared choice's id, or other")
	check := flags.String(
		"check", "", "how long the choice waits, as a Go duration; applies only to a choice that waits",
	)
	longest := flags.String(
		"max", "", "the longest the choice waits, as a Go duration; applies only to a choice that waits",
	)
	if err := flags.Parse(rest[1:]); err != nil {
		return epicFlagForm(epicAnswerForm, err)
	}
	given := make(map[string]bool)
	flags.Visit(func(f *flag.Flag) { given[f.Name] = true })
	if !given["id"] || flags.NArg() > 1 || (flags.NArg() == 0 && !given["choice"]) {
		return epicForm(epicAnswerForm)
	}
	arguments, err := json.Marshal(epicAnswerArgs{
		EpicID:   rest[0],
		ID:       *id,
		Question: *question,
		Choice:   *choice,
		Check:    *check,
		Max:      *longest,
		Text:     flags.Arg(0),
	})
	if err != nil {
		return fmt.Errorf("change: encode arguments: %w", err)
	}
	text, err := epicCall(ctx, table, "change_answer", arguments)
	if err != nil {
		return err
	}
	fmt.Fprintln(stdout, text)
	for line := range strings.SplitSeq(text, "\n") {
		if warning, ok := strings.CutPrefix(line, "warning: "); ok {
			fmt.Fprintln(stderr, warning)
		}
	}
	return nil
}

// epicInvoke marshals value with encoding/json, calls the change tool tool with it, and prints the result.
func epicInvoke(
	ctx context.Context, table *stepmcp.Table, tool string, value any, stdout io.Writer,
) error {
	arguments, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("change: encode arguments: %w", err)
	}
	return epicPrint(ctx, table, tool, arguments, stdout)
}

// epicPrint calls the change tool tool with arguments and prints its result text on stdout with a newline.
func epicPrint(
	ctx context.Context, table *stepmcp.Table, tool string, arguments json.RawMessage, stdout io.Writer,
) error {
	text, err := epicCall(ctx, table, tool, arguments)
	if err != nil {
		return err
	}
	fmt.Fprintln(stdout, text)
	return nil
}

// epicCall runs the change tool tool with arguments through stepmcp.Table.Call on table and returns its result text. A
// refusal returns an error carrying that text.
func epicCall(
	ctx context.Context, table *stepmcp.Table, tool string, arguments json.RawMessage,
) (string, error) {
	result, err := table.Call(ctx, tool, arguments)
	if err != nil {
		return "", fmt.Errorf("change: %w", err)
	}
	text := epicText(result)
	if result.IsError {
		return "", errors.New(text)
	}
	return text, nil
}

// epicText returns the text of each content block of result, joined by newlines.
func epicText(result stepmcp.ToolResult) string {
	texts := make([]string, 0, len(result.Content))
	for _, block := range result.Content {
		texts = append(texts, block.Text)
	}
	return strings.Join(texts, "\n")
}

func epicUpgradeProof(ctx context.Context, table *stepmcp.Table, rest []string, stdout io.Writer) error {
	if len(rest) != 3 {
		return epicForm(upgradeForm)
	}
	return epicInvoke(
		ctx,
		table,
		"change_upgrade_proof",
		map[string]string{"id": rest[0], "base": rest[1], "reason": rest[2]},
		stdout,
	)
}

const epicShippingForm = "shipping ID [--instruction TEXT [--until RFC3339] | --clear]"

func epicShipping(ctx context.Context, table *stepmcp.Table, rest []string, stdout io.Writer) error {
	if len(rest) == 0 || strings.HasPrefix(rest[0], "-") {
		return epicForm(epicShippingForm)
	}
	args := struct {
		ID          string `json:"id"`
		Instruction string `json:"instruction,omitempty"`
		Until       string `json:"until,omitempty"`
		Clear       bool   `json:"clear,omitempty"`
	}{ID: rest[0]}
	flags := flag.NewFlagSet("change shipping", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.StringVar(&args.Instruction, "instruction", "", "direction for the Shipper")
	flags.StringVar(&args.Until, "until", "", "expiry in RFC 3339")
	flags.BoolVar(&args.Clear, "clear", false, "clear the current instruction")
	if err := flags.Parse(rest[1:]); err != nil || flags.NArg() != 0 {
		return epicFlagForm(epicShippingForm, err)
	}
	if (args.Clear && (args.Instruction != "" || args.Until != "")) || (!args.Clear && len(rest) > 1 && strings.TrimSpace(args.Instruction) == "") {
		return epicForm(epicShippingForm)
	}
	return epicInvoke(ctx, table, "change_shipping", args, stdout)
}
