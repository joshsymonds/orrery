package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"google.golang.org/protobuf/encoding/protojson"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/stepmcp"
)

// contractForms names every form of `orrery contract`, for the usage error of a missing or unknown verb.
const contractForms = "list, get ID [--newest], propose ID FILE WORDS, revise ID FILE WORDS, " +
	"accept ID [WORDS [ACCEPTING...]], set-aside ID WORDS, reopen ID [WORDS]"

// contractGetForm is the form of `get`, which takes the id and, with --newest, prints the newest version as text.
const contractGetForm = "get ID [--newest]"

// contractNewestFlag is the flag of `get` that asks for the newest version, or the draft, as text.
const contractNewestFlag = "--newest"

// contractIDArgs is the arguments of a contract tool that takes one id.
type contractIDArgs struct {
	ID string `json:"id"`
}

// contractNewestArgs is the arguments of contract_get with --newest: the id and newest set.
type contractNewestArgs struct {
	ID     string `json:"id"`
	Newest bool   `json:"newest"`
}

// contractFileArgs is the arguments of contract_propose and contract_revise: the id, the contract file and the words.
type contractFileArgs struct {
	ID    string `json:"id"`
	Path  string `json:"path"`
	Words string `json:"words"`
}

// contractWordsArgs is the arguments of a contract tool that takes an id and words. Words is omitted when the form
// names none.
type contractWordsArgs struct {
	ID    string `json:"id"`
	Words string `json:"words,omitempty"`
}

// contractAcceptArgs is the arguments of contract_accept: the id, the words, and the ids the owner accepts open. Words
// and Accepting are omitted when the form names none.
type contractAcceptArgs struct {
	ID        string   `json:"id"`
	Words     string   `json:"words,omitempty"`
	Accepting []string `json:"accepting,omitempty"`
}

// contractCommand implements `orrery contract`. Each form turns its arguments into the arguments of the contract tool
// of the same verb and calls it through stepmcp.CallContractTool, as the MCP server does. It prints the tool's result
// text on stdout with a newline. A refusal returns an error carrying the tool's text and prints nothing. A wrong form
// returns a usage error naming the form it wants, and calls nothing.
func contractCommand(
	ctx context.Context, contracts enginev1connect.ContractsClient, args []string, stdout io.Writer,
) error {
	if len(args) == 0 {
		return contractForm(contractForms)
	}
	verb, rest := args[0], args[1:]
	switch verb {
	case epicListVerb:
		if len(rest) != 0 {
			return contractForm("list")
		}
		return contractInvoke(ctx, contracts, "contract_list", struct{}{}, stdout)
	case "get":
		return contractGet(ctx, contracts, rest, stdout)
	case "propose", "revise":
		if len(rest) != 3 {
			return contractForm(verb + " ID FILE WORDS")
		}
		return contractInvoke(ctx, contracts, "contract_"+verb, contractFileArgs{
			ID: rest[0], Path: rest[1], Words: rest[2],
		}, stdout)
	case "accept":
		return contractAccept(ctx, contracts, rest, stdout)
	case "reopen":
		if len(rest) != 1 && len(rest) != 2 {
			return contractForm(verb + " ID [WORDS]")
		}
		return contractInvoke(ctx, contracts, "contract_"+verb, contractWordsArgs{
			ID: rest[0], Words: optionalArgument(rest, 1),
		}, stdout)
	case "set-aside":
		if len(rest) != 2 {
			return contractForm("set-aside ID WORDS")
		}
		return contractInvoke(ctx, contracts, "contract_set_aside", contractWordsArgs{
			ID: rest[0], Words: rest[1],
		}, stdout)
	default:
		return contractForm(contractForms)
	}
}

// contractAccept implements `orrery contract accept ID [WORDS [ACCEPTING...]]`: the first argument is the id, the second
// the words, and every argument after the words is an id the owner accepts open.
func contractAccept(
	ctx context.Context, contracts enginev1connect.ContractsClient, rest []string, stdout io.Writer,
) error {
	if len(rest) == 0 {
		return contractForm("accept ID [WORDS [ACCEPTING...]]")
	}
	var accepting []string
	if len(rest) > 2 {
		accepting = rest[2:]
	}
	return contractInvoke(ctx, contracts, "contract_accept", contractAcceptArgs{
		ID: rest[0], Words: optionalArgument(rest, 1), Accepting: accepting,
	}, stdout)
}

// contractGet implements `get ID [--newest]`. Without the flag it prints the contract as contract_get returns it. With
// --newest it prints the reply's text plain, which is the contract at its newest version, or the draft, as the steelman
// packet renders it. Any other form is a usage error, and calls nothing.
func contractGet(
	ctx context.Context, contracts enginev1connect.ContractsClient, rest []string, stdout io.Writer,
) error {
	switch {
	case len(rest) == 1:
		return contractInvoke(ctx, contracts, "contract_get", contractIDArgs{ID: rest[0]}, stdout)
	case len(rest) == 2 && rest[1] == contractNewestFlag:
		return contractGetNewest(ctx, contracts, rest[0], stdout)
	default:
		return contractForm(contractGetForm)
	}
}

// contractGetNewest calls contract_get for id with newest set and prints the reply's text on stdout, without the JSON
// the tool returns around it.
func contractGetNewest(
	ctx context.Context, contracts enginev1connect.ContractsClient, id string, stdout io.Writer,
) error {
	arguments, err := json.Marshal(contractNewestArgs{ID: id, Newest: true})
	if err != nil {
		return fmt.Errorf("contract: encode arguments: %w", err)
	}
	result, err := contractCall(ctx, contracts, "contract_get", arguments)
	if err != nil {
		return err
	}
	var reply v1.GetContractResponse
	if err = protojson.Unmarshal([]byte(result), &reply); err != nil {
		return fmt.Errorf("contract: decode reply: %w", err)
	}
	fmt.Fprint(stdout, reply.GetText())
	return nil
}

// optionalArgument returns args[i], or the empty string when args has no element i.
func optionalArgument(args []string, i int) string {
	if i < len(args) {
		return args[i]
	}
	return ""
}

// contractForm returns the usage error for `orrery contract` given the wrong arguments; form names the form it takes.
func contractForm(form string) error {
	return usageError{msg: "contract: want " + form}
}

// contractInvoke marshals value with encoding/json, calls the contract tool tool with it, and prints the result.
func contractInvoke(
	ctx context.Context, contracts enginev1connect.ContractsClient, tool string, value any, stdout io.Writer,
) error {
	arguments, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("contract: encode arguments: %w", err)
	}
	text, err := contractCall(ctx, contracts, tool, arguments)
	if err != nil {
		return err
	}
	fmt.Fprintln(stdout, text)
	return nil
}

// contractCall runs the contract tool tool with arguments through stepmcp.CallContractTool and returns its result text.
// A refusal returns an error carrying that text.
func contractCall(
	ctx context.Context, contracts enginev1connect.ContractsClient, tool string, arguments json.RawMessage,
) (string, error) {
	result, err := stepmcp.CallContractTool(ctx, contracts, tool, arguments)
	if err != nil {
		return "", fmt.Errorf("contract: %w", err)
	}
	text := epicText(result)
	if result.IsError {
		return "", errors.New(text)
	}
	return text, nil
}
