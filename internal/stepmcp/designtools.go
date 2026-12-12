package stepmcp

import (
	"context"
	"errors"
	"fmt"
	"time"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
)

// designUnavailableText is the text of the tool error every design tool answers with when there is no Designs client.
const designUnavailableText = "orrery design tools have no orreryd connection"

// designCreateArgs is the arguments of design_create, described for its input schema.
type designCreateArgs struct {
	ID       string   `json:"id"                 jsonschema:"the id the new design takes: no contract or design may hold it"`
	Title    string   `json:"title"              jsonschema:"the design's title, on one line"`
	Host     string   `json:"host,omitempty"     jsonschema:"the host the design runs on, a hosts.toml host or the controller; omitted, hosts.toml's default, else the controller; an unknown or unreachable host is refused"`
	Idea     string   `json:"idea"               jsonschema:"what the owner asked for, in your own words, as you judge it now; write it yourself, not a copy of the first prompt"`
	Messages []string `json:"messages,omitempty" jsonschema:"the RFC 3339 times of the owner's messages the idea came from; omitted when none"`
}

// designIdeaArgs is the arguments of design_idea, described for its input schema.
type designIdeaArgs struct {
	Design   string   `json:"design"             jsonschema:"the id of the design whose idea is revised"`
	Idea     string   `json:"idea"               jsonschema:"what the owner asked for, in your own words, as you judge it now; it replaces the design's idea"`
	Messages []string `json:"messages,omitempty" jsonschema:"the RFC 3339 times of the owner's messages the idea came from, which replace the design's; omitted when none"`
}

// designGetArgs is the arguments of design_get, described for its input schema.
type designGetArgs struct {
	ID string `json:"id" jsonschema:"the id of the design to read, or the id of a contract to read the design of one it is in"`
}

// designListArgs is the arguments of design_list, which takes none.
type designListArgs struct{}

// designOrderArgs is the arguments of design_order, described for its input schema.
type designOrderArgs struct {
	Design   string `json:"design"           jsonschema:"the id of the design both contracts belong to"`
	Contract string `json:"contract"         jsonschema:"the id of the contract or draft that starts after the other"`
	After    string `json:"after"            jsonschema:"the id of the contract or draft that the contract starts after"`
	Reason   string `json:"reason,omitempty" jsonschema:"why the contract starts after the other, optional; given on an edge already stored, it replaces that edge's reason; ignored with remove"`
	Remove   bool   `json:"remove,omitempty" jsonschema:"true to remove the stored edge that the contract starts after the other, in place of recording it; an edge that is not stored is an error"`
}

// designTools returns the design tools, each calling designs. A nil designs answers each call with a tool error.
func designTools(designs enginev1connect.DesignsClient) ([]Tool, error) {
	create, err := argumentSchema[designCreateArgs](nil)
	if err != nil {
		return nil, err
	}
	idea, err := argumentSchema[designIdeaArgs](nil)
	if err != nil {
		return nil, err
	}
	get, err := argumentSchema[designGetArgs](nil)
	if err != nil {
		return nil, err
	}
	list, err := argumentSchema[designListArgs](nil)
	if err != nil {
		return nil, err
	}
	order, err := argumentSchema[designOrderArgs](nil)
	if err != nil {
		return nil, err
	}
	return []Tool{
		{
			Name: "design_create",
			Description: "Create a design under id with title and idea. idea is what the owner asked for, in your own " +
				"words as you judge it; messages are the RFC 3339 times of the owner's messages it came from. host " +
				"names the host the design runs on: omitted, hosts.toml's default, else the controller; an unknown or " +
				"unreachable host is refused. A design holds the contracts one conversation works, in the order they " +
				"start, and starts with none: contract_propose adds one with its design argument. Returns the design " +
				"with its contracts and state.",
			InputSchema: create,
			Handler:     designCreateHandler(designs),
		},
		{
			Name: "design_idea",
			Description: "Replace a design's idea with idea, what the owner asked for in your own words as you judge " +
				"it now, and its messages, the RFC 3339 times of the owner's messages it came from. Use it when the " +
				"owner's ask changes. Writes the design's log. Returns the design with its idea.",
			InputSchema: idea,
			Handler:     designIdeaHandler(designs),
		},
		{
			Name: "design_get",
			Description: "Return a design by id, with its contracts and drafts, what each starts after and its state. " +
				"The id of a contract returns the design of one that holds it, a contract proposed with no design.",
			InputSchema: get,
			Handler:     designGetHandler(designs),
		},
		{
			Name: "design_list",
			Description: "List every design, with its contracts and drafts, sorted by id. A contract proposed with no " +
				"design is listed as a design of one.",
			InputSchema: list,
			Handler:     designListHandler(designs),
		},
		{
			Name: "design_order",
			Description: "For historical multi-contract Designs only. Put new dependencies in the Plan via plan_decide. " +
				"Record that a contract of a design starts after another contract of the same design, given " +
				"as contract and after, with reason, why it starts after it, when given. Either may be a draft of the " +
				"design, so a design's order can be recorded before its contracts are proposed, and a draft proposed " +
				"under its id keeps its edges. Ordering an edge that is already stored replaces its reason when " +
				"reason is given. With remove true, the stored edge that contract starts after after is removed " +
				"instead and reason is ignored; removing an edge that is not stored is an error naming both " +
				"contracts. An edge is read when the contract's change is created, and again at each check while that " +
				"change is held: a held change waits on an edge added while it holds, and once an edge is removed it " +
				"starts when the contracts it still starts after have shipped, at once when none is left. No edge " +
				"holds a change that has started. Returns the design as it now stands.",
			InputSchema: order,
			Handler:     designOrderHandler(designs),
		},
	}, nil
}

// designUnavailable is the tool error a design tool answers with when there is no Designs client.
func designUnavailable() ToolResult {
	return toolFailure(errors.New(designUnavailableText))
}

func designCreateHandler(designs enginev1connect.DesignsClient) ToolHandler {
	return func(ctx context.Context, call Call) (ToolResult, error) {
		var args designCreateArgs
		if err := decodeArguments(call.Arguments, &args); err != nil {
			return ToolResult{}, err
		}
		if designs == nil {
			return designUnavailable(), nil
		}
		messages, err := messageSeconds(args.Messages)
		if err != nil {
			return toolFailure(err), nil
		}
		created, err := designs.CreateDesign(ctx, connect.NewRequest(&v1.CreateDesignRequest{
			Id: args.ID, Title: args.Title, Host: args.Host, Idea: args.Idea, Messages: messages,
		}))
		if err != nil {
			return toolFailure(err), nil
		}
		return protoResult(created.Msg)
	}
}

func designIdeaHandler(designs enginev1connect.DesignsClient) ToolHandler {
	return func(ctx context.Context, call Call) (ToolResult, error) {
		var args designIdeaArgs
		if err := decodeArguments(call.Arguments, &args); err != nil {
			return ToolResult{}, err
		}
		if designs == nil {
			return designUnavailable(), nil
		}
		messages, err := messageSeconds(args.Messages)
		if err != nil {
			return toolFailure(err), nil
		}
		set, err := designs.SetDesignIdea(ctx, connect.NewRequest(&v1.SetDesignIdeaRequest{
			Design: args.Design, Idea: args.Idea, Messages: messages,
		}))
		if err != nil {
			return toolFailure(err), nil
		}
		return protoResult(set.Msg)
	}
}

// messageSeconds returns the unix seconds of the RFC 3339 times messages holds, in order. A time that does not parse is
// an error that names its place in messages.
func messageSeconds(messages []string) ([]int64, error) {
	var seconds []int64
	for i, message := range messages {
		at, err := time.Parse(time.RFC3339, message)
		if err != nil {
			return nil, fmt.Errorf("messages[%d]: %w", i, err)
		}
		seconds = append(seconds, at.Unix())
	}
	return seconds, nil
}

func designGetHandler(designs enginev1connect.DesignsClient) ToolHandler {
	return func(ctx context.Context, call Call) (ToolResult, error) {
		var args designGetArgs
		if err := decodeArguments(call.Arguments, &args); err != nil {
			return ToolResult{}, err
		}
		if designs == nil {
			return designUnavailable(), nil
		}
		got, err := designs.GetDesign(ctx, connect.NewRequest(&v1.GetDesignRequest{Id: args.ID}))
		if err != nil {
			return toolFailure(err), nil
		}
		return protoResult(got.Msg)
	}
}

func designListHandler(designs enginev1connect.DesignsClient) ToolHandler {
	return func(ctx context.Context, call Call) (ToolResult, error) {
		var args designListArgs
		if err := decodeArguments(call.Arguments, &args); err != nil {
			return ToolResult{}, err
		}
		if designs == nil {
			return designUnavailable(), nil
		}
		listed, err := designs.ListDesigns(ctx, connect.NewRequest(&v1.ListDesignsRequest{}))
		if err != nil {
			return toolFailure(err), nil
		}
		return protoResult(listed.Msg)
	}
}

func designOrderHandler(designs enginev1connect.DesignsClient) ToolHandler {
	return func(ctx context.Context, call Call) (ToolResult, error) {
		var args designOrderArgs
		if err := decodeArguments(call.Arguments, &args); err != nil {
			return ToolResult{}, err
		}
		if designs == nil {
			return designUnavailable(), nil
		}
		ordered, err := designs.OrderDesign(ctx, connect.NewRequest(&v1.OrderDesignRequest{
			Design: args.Design, Contract: args.Contract, After: []string{args.After}, Reason: args.Reason,
			Remove: args.Remove,
		}))
		if err != nil {
			return toolFailure(err), nil
		}
		return protoResult(ordered.Msg)
	}
}
