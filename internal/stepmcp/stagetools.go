package stepmcp

import (
	"context"
	_ "embed"
	"errors"
	"slices"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
)

// stageUnavailableText is the text of the tool error every stage tool answers with when there is no Stage client.
const stageUnavailableText = "orrery stage tools have no orreryd connection"

// stageGuide is the contract stage's rules, served as the text of design_guide.
//
//go:embed stage_guide.md
var stageGuide string

// designGuideArgs is the arguments of design_guide, which takes none.
type designGuideArgs struct{}

// designResearchArgs is the arguments of design_research, described for its input schema.
type designResearchArgs struct {
	Design     string `json:"design"             jsonschema:"the id of the design or contract the step researches for"`
	Repository string `json:"repository"         jsonschema:"the absolute path of the git repository the scout reads"`
	Revision   string `json:"revision,omitempty" jsonschema:"the committed revision the scout reads at, used as given; empty reads the commit checked out where the design's working conversation works, when that is a checkout of repository, and otherwise HEAD of repository's checkout on the design's host"`
	Question   string `json:"question"           jsonschema:"the question the scout answers"`
}

// designReproduceArgs is the arguments of design_reproduce, described for its input schema.
type designReproduceArgs struct {
	Design     string `json:"design"     jsonschema:"the id of the design or contract the output is stored on"`
	Repository string `json:"repository" jsonschema:"the absolute path of the git repository the command runs in"`
	Revision   string `json:"revision"   jsonschema:"the committed revision the command runs at"`
	Command    string `json:"command"    jsonschema:"the command to run"`
}

// designStageArgs is the arguments of design_stage, described for its input schema. Without part, the call returns the
// stage's one-screen summary. Part names one part of the stage, Step, Item, Question and Seq the one item a one-item
// part reads, and Open narrows a list to what is still open. Offset and Limit page a part and are pointers so that an
// absent one differs from zero: both need a part.
type designStageArgs struct {
	Design   string `json:"design"             jsonschema:"the id of the design or contract whose stage to read"`
	Part     string `json:"part,omitempty"     jsonschema:"the part of the stage to read: steps, passes, ledger, questions, approaches, log or delegations, one line per item; choice, the chosen approach; or step, report, item, question, approach, line or delegation, one item. Omit it for the one-screen summary"`
	Step     string `json:"step,omitempty"     jsonschema:"the id of the step to read, as part steps lists it: required with part step and with part report, and refused with any other part"`
	Item     string `json:"item,omitempty"     jsonschema:"the id of the ledger item to read, such as S2: required with part item, and refused with any other part"`
	Question int64  `json:"question,omitempty" jsonschema:"the id of the question to read, as design_ask gave it, such as 3: required with part question, and refused with any other part"`
	Seq      int64  `json:"seq,omitempty"      jsonschema:"the seq of the approach, log line or delegation to read, such as 2: required with part approach, line or delegation, and refused with any other part"`
	Open     bool   `json:"open,omitempty"     jsonschema:"true to list only what is still open: the running steps with part steps, the open items with part ledger, or the unanswered questions with part questions; refused with any other part"`
	Offset   *int   `json:"offset,omitempty"   jsonschema:"the first item of a list part, or the first rune of choice or of an item, to read: 0 when omitted; needs a part"`
	Limit    *int   `json:"limit,omitempty"    jsonschema:"the most items of a list part, or runes of choice or of an item, to read: 50 items or 8000 runes when omitted or 0; needs a part"`
}

// designStageDescription is the description of design_stage: its summary, its parts and how each is paged.
const designStageDescription = "Read the contract stage of a design, by part. Without part, it returns the " +
	"one-screen text summary: its steps, the running ones first and then the newest, each as one line with its id, kind " +
	"and status, a steelman pass's verdict and whether it counted, the size of its report and its " +
	"subject; each contract and draft with its counted passes; the open ledger items and the unanswered " +
	"questions, each as its id and one line; and each part with its item count and byte size. With " +
	"part, it returns that part, one of steps, passes, ledger, questions, approaches, log, delegations, " +
	"choice, step, report, item, question, approach, line and delegation. steps, passes, ledger, " +
	"questions, approaches, log and delegations give one line per item, 50 from offset by default, and " +
	"an offset <n> continues line when items remain past them; open narrows steps to the running " +
	"steps, ledger to the open items and questions to the unanswered ones. step (with step) returns " +
	"one step's record as protobuf JSON, with a steelman pass's whole return and without its report, " +
	"and report (with step) returns that step's report as text. item (with item such as S2), question " +
	"(with question such as 3), and approach, line and delegation (each with seq) return that item " +
	"whole as protobuf JSON, and choice returns the chosen approach. choice, step, report, item, " +
	"question, approach, line and delegation return limit runes from offset, 8000 by default, and name " +
	"the offset that continues when text remains past them."

// designAskArgs is the arguments of design_ask, described for its input schema. Options and Choices are the two ways a
// question offers its options: bare labels, or labels with what each means. Reason and Concerns say why the
// recommendation is recommended and which contract rows the question concerns.
type designAskArgs struct {
	Design         string             `json:"design"             jsonschema:"the design or contract the question is on"`
	Contract       string             `json:"contract,omitempty" jsonschema:"the contract the question concerns, or empty"`
	Text           string             `json:"text"               jsonschema:"the question's text"`
	Options        []string           `json:"options,omitempty"  jsonschema:"the options the owner may choose between, as bare labels; give either options or choices, not both"`
	Choices        []designAskChoice  `json:"choices,omitempty"  jsonschema:"the options the owner may choose between, each with its description; give either options or choices, not both"`
	Recommendation string             `json:"recommendation"     jsonschema:"the option the planner recommends"`
	Reason         string             `json:"reason,omitempty"   jsonschema:"why the planner recommends the recommendation"`
	Concerns       []designAskConcern `json:"concerns,omitempty" jsonschema:"the contract rows the question concerns, each by its contract and row id"`
	Finding        string             `json:"finding,omitempty"  jsonschema:"the id of the ledger item the question is raised for, or empty"`
}

// designAskChoice is one of design_ask's choices, described for its input schema.
type designAskChoice struct {
	Label       string `json:"label"                 jsonschema:"the option's label, as the owner picks it"`
	Description string `json:"description,omitempty" jsonschema:"what the option means for the design"`
}

// designAskConcern is one contract row design_ask's question concerns, described for its input schema.
type designAskConcern struct {
	Contract string `json:"contract" jsonschema:"the id of the contract the row belongs to"`
	Row      string `json:"row"      jsonschema:"the row's id within the contract"`
}

// designAnswerArgs is the arguments of design_answer, described for its input schema.
type designAnswerArgs struct {
	Design     string `json:"design"               jsonschema:"the design or contract the question is on"`
	Question   int64  `json:"question"             jsonschema:"the question id design_ask gave"`
	Maker      string `json:"maker"                jsonschema:"owner_serve, owner_conversation or conversation"`
	Quote      string `json:"quote,omitempty"      jsonschema:"the owner's words, for owner_conversation"`
	Reason     string `json:"reason,omitempty"     jsonschema:"why the conversation decides, for conversation"`
	Delegation string `json:"delegation,omitempty" jsonschema:"the owner's words it decides on, for conversation"`
	Answer     string `json:"answer,omitempty"     jsonschema:"the answer's words; empty with accept"`
	Accept     bool   `json:"accept,omitempty"     jsonschema:"true to answer with the recommendation"`
	Line       int64  `json:"line,omitempty"       jsonschema:"the seq of a said line in the question's thread that the answer settles from, or 0"`
}

// designReplyArgs is the arguments of design_reply, described for its input schema.
type designReplyArgs struct {
	Design   string `json:"design"   jsonschema:"the design or contract the question is on"`
	Question int64  `json:"question" jsonschema:"the question id design_ask gave"`
	Words    string `json:"words"    jsonschema:"the conversation's reply to the owner's words in the question's thread"`
}

// designDisposeArgs is the arguments of design_dispose, described for its input schema. Reason is the item's reason
// and MakerReason the maker's, since the two are kept apart. Revised is the note of what was revised for the item.
type designDisposeArgs struct {
	Design      string `json:"design"                jsonschema:"the design or contract the item belongs to"`
	Item        string `json:"item"                  jsonschema:"the id of the ledger item, as design_stage lists it"`
	Disposition string `json:"disposition"           jsonschema:"adopted, rejected, deferred or open before closure; revised_after_closure or accepted_as_risk after it"`
	Reason      string `json:"reason,omitempty"      jsonschema:"why the item is rejected, or why an open item closes after closure"`
	Boundary    string `json:"boundary,omitempty"    jsonschema:"the boundary the item is deferred to, for deferred"`
	Revised     string `json:"revised,omitempty"     jsonschema:"what was revised in the drafts for the item"`
	Maker       string `json:"maker"                 jsonschema:"owner_serve, owner_conversation or conversation"`
	Quote       string `json:"quote,omitempty"       jsonschema:"the owner's words, for owner_conversation"`
	MakerReason string `json:"makerReason,omitempty" jsonschema:"why the conversation decides, for conversation"`
	Delegation  string `json:"delegation,omitempty"  jsonschema:"the owner's words it decides on, for conversation"`
}

// designSteelmanArgs is the arguments of design_steelman, described for its input schema. Contract names the contract or
// draft of the design the pass tests, and Fresh asks for a new discovery pass whatever the design holds.
type designSteelmanArgs struct {
	Design   string `json:"design"             jsonschema:"the design or contract the pass checks"`
	Contract string `json:"contract,omitempty" jsonschema:"the contract or draft of the design the pass tests; required when the design holds more than one, empty for a design of one"`
	Delta    string `json:"delta,omitempty"    jsonschema:"what the revision changed since the last pass, for the closure pass"`
	Fresh    bool   `json:"fresh,omitempty"    jsonschema:"true to run a new discovery pass whose findings join the ledger open"`
}

// stageTools returns the stage tools, each calling stage. A nil stage answers each call with a tool error.
func stageTools(stage enginev1connect.StageClient) ([]Tool, error) {
	guide, err := argumentSchema[designGuideArgs](nil)
	if err != nil {
		return nil, err
	}
	research, err := argumentSchema[designResearchArgs](nil)
	if err != nil {
		return nil, err
	}
	reproduce, err := argumentSchema[designReproduceArgs](nil)
	if err != nil {
		return nil, err
	}
	read, err := argumentSchema[designStageArgs](nil)
	if err != nil {
		return nil, err
	}
	ask, err := argumentSchema[designAskArgs](nil)
	if err != nil {
		return nil, err
	}
	answers, err := answerTools(stage)
	if err != nil {
		return nil, err
	}
	dispose, err := argumentSchema[designDisposeArgs](nil)
	if err != nil {
		return nil, err
	}
	steelman, err := argumentSchema[designSteelmanArgs](nil)
	if err != nil {
		return nil, err
	}
	return slices.Concat([]Tool{
		{
			Name: "design_guide",
			Description: "Return the contract stage's rules as text: how to research, ask and answer questions, draft and " +
				"propose a contract, run the steelman's passes and dispose of their items, what contract_accept refuses, " +
				"the contract's sections and the Quality Bar. Read it before the stage. It takes no arguments and changes " +
				"nothing.",
			InputSchema: guide,
			Handler:     designGuideHandler(),
		},
		{
			Name: "design_research",
			Description: "Start a read-only scout step that answers question about repository at revision, for design, " +
				"and store the step on the design. The scout reads in a temporary worktree at that commit, so later " +
				"edits and branch switches in the checkout it came from do not change what it reads. Returns the step, " +
				"whose revision is the commit read; design_stage reads its report, with part report and the step's " +
				"id, once the step returns, and the report says how far that commit is behind origin's default branch.",
			InputSchema: research,
			Handler:     designResearchHandler(stage),
		},
		{
			Name: "design_reproduce",
			Description: "Run command in repository at revision through a read-only test runner step, and store the step " +
				"on design. Returns the step; design_stage reads its output, with part report and the step's id, " +
				"once the step returns.",
			InputSchema: reproduce,
			Handler:     designReproduceHandler(stage),
		},
		{
			Name:        "design_stage",
			Description: designStageDescription,
			InputSchema: read,
			Handler:     designStageHandler(stage),
		},
		{
			Name: "design_ask",
			Description: "Store a question on design, about contract or about none, with its options and the option the " +
				"planner recommends. Returns the question, unanswered; design_answer answers it.",
			InputSchema: ask,
			Handler:     designAskHandler(stage),
		},
	}, answers, []Tool{
		{
			Name: "design_dispose",
			Description: "Store a disposition of a ledger item of design, with the maker it came from: owner_serve for " +
				"the owner through serve, owner_conversation for the owner in the conversation with quote, or " +
				"conversation for the owner with makerReason and delegation. Before closure an item is adopted, " +
				"rejected with reason, deferred with boundary, or open; after closure an open item closes as " +
				"revised_after_closure or accepted_as_risk, with reason. Returns the item with its disposition.",
			InputSchema: dispose,
			Handler:     designDisposeHandler(stage),
		},
		{
			Name: "design_steelman",
			Description: "Run one steelman pass on the contract or draft named by contract, of design; a design of one " +
				"may leave contract empty. Each pass tests one contract, whole, with its siblings in brief. A call " +
				"is a discovery pass when that contract has no counted discovery or fresh is set, and its findings " +
				"join the ledger open; otherwise it is the closure pass on delta against the frozen ledger's items " +
				"that name the contract or none, and delta is required. Passes have no budget: each call runs one, " +
				"and a design may run as many as its work needs. Returns the step; design_stage lists its verdict " +
				"once it returns, and reads its whole return with part step and the step's id. A pass whose " +
				"verdict is BLOCKED, or that returns nothing, does not count. A pass is refused only while another " +
				"pass of the same contract is still running.",
			InputSchema: steelman,
			Handler:     designSteelmanHandler(stage),
		},
	}), nil
}

// answerTools returns the tools that answer a question of a design and reply in its thread, each calling stage:
// design_answer, then design_reply.
func answerTools(stage enginev1connect.StageClient) ([]Tool, error) {
	answer, err := argumentSchema[designAnswerArgs](nil)
	if err != nil {
		return nil, err
	}
	reply, err := argumentSchema[designReplyArgs](nil)
	if err != nil {
		return nil, err
	}
	return []Tool{
		{
			Name: "design_answer",
			Description: "Store an answer to a question of design, with the maker it came from: owner_serve for the owner " +
				"through serve, owner_conversation for the owner in the conversation with quote, or conversation for " +
				"the owner with reason and delegation. accept answers with the recommendation. line settles the " +
				"question from a said line of its thread, by that line's seq. Returns the question with its answer.",
			InputSchema: answer,
			Handler:     designAnswerHandler(stage),
		},
		{
			Name: "design_reply",
			Description: "Store the conversation's reply in an open question's thread on design, to the owner's words " +
				"there. It does not settle the question; design_answer does. Returns the thread line it logged.",
			InputSchema: reply,
			Handler:     designReplyHandler(stage),
		},
	}, nil
}

// stageUnavailable is the tool error a stage tool answers with when there is no Stage client.
func stageUnavailable() ToolResult {
	return toolFailure(errors.New(stageUnavailableText))
}

// designGuideHandler answers design_guide with the contract stage's rules. The rules need no Stage client, so the
// handler answers without one.
func designGuideHandler() ToolHandler {
	return func(_ context.Context, call Call) (ToolResult, error) {
		var args designGuideArgs
		if err := decodeArguments(call.Arguments, &args); err != nil {
			return ToolResult{}, err
		}
		return ToolResult{Content: []Content{{Type: textContentType, Text: stageGuide}}}, nil
	}
}

func designResearchHandler(stage enginev1connect.StageClient) ToolHandler {
	return func(ctx context.Context, call Call) (ToolResult, error) {
		var args designResearchArgs
		if err := decodeArguments(call.Arguments, &args); err != nil {
			return ToolResult{}, err
		}
		if stage == nil {
			return stageUnavailable(), nil
		}
		researched, err := stage.Research(ctx, connect.NewRequest(&v1.ResearchRequest{
			Design: args.Design, Repository: args.Repository, Revision: args.Revision, Question: args.Question,
		}))
		if err != nil {
			return toolFailure(err), nil
		}
		return protoResult(researched.Msg)
	}
}

func designReproduceHandler(stage enginev1connect.StageClient) ToolHandler {
	return func(ctx context.Context, call Call) (ToolResult, error) {
		var args designReproduceArgs
		if err := decodeArguments(call.Arguments, &args); err != nil {
			return ToolResult{}, err
		}
		if stage == nil {
			return stageUnavailable(), nil
		}
		reproduced, err := stage.Reproduce(ctx, connect.NewRequest(&v1.ReproduceRequest{
			Design: args.Design, Repository: args.Repository, Revision: args.Revision, Command: args.Command,
		}))
		if err != nil {
			return toolFailure(err), nil
		}
		return protoResult(reproduced.Msg)
	}
}

// designStageHandler answers design_stage with the summary of the design's stage, or with the one part the call
// names. It reads the stage with GetStage once, after the arguments are checked, so a refused call reads nothing.
func designStageHandler(stage enginev1connect.StageClient) ToolHandler {
	return func(ctx context.Context, call Call) (ToolResult, error) {
		var args designStageArgs
		if err := decodeArguments(call.Arguments, &args); err != nil {
			return ToolResult{}, err
		}
		if err := checkDesignStageArgs(args); err != nil {
			return ToolResult{}, err
		}
		if stage == nil {
			return stageUnavailable(), nil
		}
		got, err := stage.GetStage(ctx, connect.NewRequest(&v1.GetStageRequest{Design: args.Design}))
		if err != nil {
			return toolFailure(err), nil
		}
		text, err := designStageText(args, got.Msg.GetStage())
		if err != nil {
			return ToolResult{}, err
		}
		return ToolResult{Content: []Content{{Type: textContentType, Text: text}}}, nil
	}
}

func designAskHandler(stage enginev1connect.StageClient) ToolHandler {
	return func(ctx context.Context, call Call) (ToolResult, error) {
		var args designAskArgs
		if err := decodeArguments(call.Arguments, &args); err != nil {
			return ToolResult{}, err
		}
		if stage == nil {
			return stageUnavailable(), nil
		}
		asked, err := stage.Ask(ctx, connect.NewRequest(&v1.AskRequest{
			Design: args.Design, Contract: args.Contract, Text: args.Text, Options: args.Options,
			Choices: stageOptionsArgs(args.Choices), Recommendation: args.Recommendation, Reason: args.Reason,
			Concerns: stageRowRefsArgs(args.Concerns), Finding: args.Finding,
		}))
		if err != nil {
			return toolFailure(err), nil
		}
		return protoResult(asked.Msg)
	}
}

// stageOptionsArgs returns the StageOption of each choice design_ask was given, in the order given.
func stageOptionsArgs(choices []designAskChoice) []*v1.StageOption {
	options := make([]*v1.StageOption, 0, len(choices))
	for _, choice := range choices {
		options = append(options, &v1.StageOption{Label: choice.Label, Description: choice.Description})
	}
	return options
}

// stageRowRefsArgs returns the StageRowRef of each concern design_ask was given, in the order given.
func stageRowRefsArgs(concerns []designAskConcern) []*v1.StageRowRef {
	refs := make([]*v1.StageRowRef, 0, len(concerns))
	for _, concern := range concerns {
		refs = append(refs, &v1.StageRowRef{Contract: concern.Contract, Row: concern.Row})
	}
	return refs
}

func designAnswerHandler(stage enginev1connect.StageClient) ToolHandler {
	return func(ctx context.Context, call Call) (ToolResult, error) {
		var args designAnswerArgs
		if err := decodeArguments(call.Arguments, &args); err != nil {
			return ToolResult{}, err
		}
		if stage == nil {
			return stageUnavailable(), nil
		}
		answered, err := stage.Answer(ctx, connect.NewRequest(&v1.StageAnswerRequest{
			Design: args.Design, Question: args.Question, Answer: args.Answer, Accept: args.Accept,
			Maker: &v1.StageMaker{
				Kind: args.Maker, Quote: args.Quote, Reason: args.Reason, Delegation: args.Delegation,
			},
			Line: args.Line,
		}))
		if err != nil {
			return toolFailure(err), nil
		}
		return protoResult(answered.Msg)
	}
}

func designReplyHandler(stage enginev1connect.StageClient) ToolHandler {
	return func(ctx context.Context, call Call) (ToolResult, error) {
		var args designReplyArgs
		if err := decodeArguments(call.Arguments, &args); err != nil {
			return ToolResult{}, err
		}
		if stage == nil {
			return stageUnavailable(), nil
		}
		replied, err := stage.Reply(ctx, connect.NewRequest(&v1.StageReplyRequest{
			Design: args.Design, Question: args.Question, Words: args.Words,
		}))
		if err != nil {
			return toolFailure(err), nil
		}
		return protoResult(replied.Msg)
	}
}

func designDisposeHandler(stage enginev1connect.StageClient) ToolHandler {
	return func(ctx context.Context, call Call) (ToolResult, error) {
		var args designDisposeArgs
		if err := decodeArguments(call.Arguments, &args); err != nil {
			return ToolResult{}, err
		}
		if stage == nil {
			return stageUnavailable(), nil
		}
		disposed, err := stage.Dispose(ctx, connect.NewRequest(&v1.DisposeRequest{
			Design: args.Design, Item: args.Item, Disposition: args.Disposition, Reason: args.Reason,
			Boundary: args.Boundary, Revised: args.Revised, Maker: &v1.StageMaker{
				Kind: args.Maker, Quote: args.Quote, Reason: args.MakerReason, Delegation: args.Delegation,
			},
		}))
		if err != nil {
			return toolFailure(err), nil
		}
		return protoResult(disposed.Msg)
	}
}

func designSteelmanHandler(stage enginev1connect.StageClient) ToolHandler {
	return func(ctx context.Context, call Call) (ToolResult, error) {
		var args designSteelmanArgs
		if err := decodeArguments(call.Arguments, &args); err != nil {
			return ToolResult{}, err
		}
		if stage == nil {
			return stageUnavailable(), nil
		}
		steelman, err := stage.Steelman(ctx, connect.NewRequest(&v1.SteelmanRequest{
			Design: args.Design, Contract: args.Contract, Delta: args.Delta, Fresh: args.Fresh,
		}))
		if err != nil {
			return toolFailure(err), nil
		}
		return protoResult(steelman.Msg)
	}
}
