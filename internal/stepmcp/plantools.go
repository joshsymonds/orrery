package stepmcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"connectrpc.com/connect"
	"github.com/google/jsonschema-go/jsonschema"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/joshsymonds/orrery/internal/evidence"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
)

// WithDelivery connects the Director and step tools to the same session-authenticated service.
func WithDelivery(client orreryv1connect.DeliveryClient) Option {
	return func(opts *serverOptions) { opts.delivery = client }
}

type planGetArgs struct {
	Reference *uint32 `json:"reference,omitempty"`
	Design    string  `json:"design,omitempty"`
	Contract  string  `json:"contract,omitempty"`
	Change    string  `json:"change,omitempty"`
	Version   int64   `json:"version,omitempty"`
	Plan      int64   `json:"plan,omitempty"`
	Snapshot  string  `json:"snapshot,omitempty"  jsonschema:"Snapshot from a judge decision to read its exact historical proof"`
	Part      string  `json:"part,omitempty"`
	Key       string  `json:"key,omitempty"`
	Offset    *int    `json:"offset,omitempty"`
	Limit     *int    `json:"limit,omitempty"`
}

// The service, not tool input, determines the actor. Keep caller out of both schema and decoder.
type planDecideArgs struct {
	OwnerWords string                `json:"ownerWords,omitempty" jsonschema:"Only for begin. Exact entire delivered owner message explicitly approving this agreement version and Plan. Never infer consent."`
	Contract   string                `json:"contract"`
	Version    int64                 `json:"version"`
	Plan       *int64                `json:"plan"`
	PendingSeq int64                 `json:"pendingSeq,omitempty"`
	Action     string                `json:"action"`
	Reason     string                `json:"reason,omitempty"     jsonschema:"Required except for assess. Explain the decision against the owner baseline."`
	Proposed   json.RawMessage       `json:"proposed,omitempty"   jsonschema:"Plan object: reason, changes [{id, title, repository, host, base, target, workflow, reason, owns, contributes, after: [{change, reason}], specification: contract-body JSON string}]"`
	Body       string                `json:"body,omitempty"       jsonschema:"JSON string containing the complete agreement body or, for assess, the request key and answer object"`
	Snapshot   string                `json:"snapshot,omitempty"`
	Verdicts   []*v1.DeliveryVerdict `json:"verdicts,omitempty"   jsonschema:"One per Requirement: holds, fails or undetermined with reason and proof run ids"`
}

const (
	planBegin              = "begin"
	planUnavailable        = "delivery unavailable: there is no orreryd connection"
	planIndexPart          = "index"
	planProgressPart       = "progress"
	planChangePart         = "change"
	planReferencePart      = "reference"
	planBlueprintPart      = "blueprint"
	planOwnerBlueprintPart = "ownerBlueprint"
	planBodyPart           = "body"
	planOwnerBodyPart      = "ownerBody"
	planPendingBodyPart    = "pendingBody"
	planPendingPlanPart    = "pendingPlan"
	planGraphPart          = "plan"
)

// The delivery service handles assess directly. The other actions go to
// the store. Availability to this actor at this revision stays with the daemon.
func planActions() []any {
	return []any{"plan", planBegin, "revise", "ask", "accept", "reject", "retry_start", "judge", "assess"}
}

func planVerdicts() []any {
	return []any{evidence.VerdictHolds, evidence.VerdictFails, evidence.VerdictUndetermined}
}

func planTools(client orreryv1connect.DeliveryClient) ([]Tool, error) {
	get, err := argumentSchema[planGetArgs](nil)
	if err != nil {
		return nil, err
	}
	decide, err := argumentSchema[planDecideArgs](func(root *jsonschema.Schema) {
		root.Properties["action"].Enum = planActions()
		item := root.Properties["verdicts"].Items
		item.Required = []string{"requirement", "verdict", "reason"}
		item.Properties["verdict"].Enum = planVerdicts()
	})
	if err != nil {
		return nil, err
	}
	return []Tool{
		{
			Name:        "plan_get",
			Step:        true,
			InputSchema: get,
			Handler:     planGetHandler(client),
			Description: "Read delivery by exactly one design, contract or change. Omit version and plan for current. Summary gives revision keys and snapshot. Part index pages keys. Part progress with change alone shows live work, waits, model starts and before and candidate receipts by Requirement. Use key for blueprint (pins and scenario progress), ownerBlueprint (owner baseline), requirement, change or decision (1-based number). Part reference takes the Blueprint key and zero-based reference index for the pinned file. Read exact claims and evidence before deciding. Parts body, ownerBody, pendingBody, plan and pendingPlan read full records. Offset and limit count index lines or text runes.",
		},
		{
			Name:        "plan_decide",
			Step:        true,
			InputSchema: decide,
			Handler:     planDecideHandler(client),
			Description: "Decide as the authenticated session. Copy contract, version, plan (0 for first Plan) and pendingSeq from plan_get. For assess send body with request and answer from proof_get context=assessment. Give reasons in the answer as requested. On every Plan, lead new Change reasons with first safe use. Can evaluation ship in parallel? Review afterRelease code before its Change ships. Actions: plan (proposed graph), revise or ask (body and proposed), accept or reject (pendingSeq 0), judge (Director: snapshot and verdicts). Working Director may begin with ownerWords after explicit owner approval of the exact pair. For required owner observations use ask with the delivered snapshot and no edits. Only the owner answers pending proposals. Use retry_start after correcting a preparation failure. On conflict reread before deciding.",
		},
	}, nil
}

func planGetHandler(client orreryv1connect.DeliveryClient) ToolHandler {
	return func(ctx context.Context, call Call) (ToolResult, error) {
		var args planGetArgs
		if err := decodeArguments(call.Arguments, &args); err != nil {
			return ToolResult{}, err
		}
		req, err := args.request()
		if err != nil {
			return ToolResult{}, err
		}
		if client == nil {
			return ToolResult{}, errors.New(planUnavailable)
		}
		got, err := client.Get(ctx, connect.NewRequest(req))
		if err != nil {
			return toolFailure(err), nil
		}
		if args.Part == planProgressPart {
			if len(got.Msg.GetProgress()) == 0 {
				return ToolResult{}, errors.New("live Change progress unavailable on this controller")
			}
			text := pageList(args.Part, got.Msg.GetProgress(), pageArgs{offset: args.Offset, limit: args.Limit})
			return ToolResult{Content: []Content{{Type: textContentType, Text: text}}}, nil
		}
		if args.Part == planReferencePart {
			return args.referenceResult(got.Msg.GetReference())
		}
		text, err := args.read(got.Msg.GetRecord())
		if err != nil {
			return ToolResult{}, err
		}
		return ToolResult{Content: []Content{{Type: textContentType, Text: text}}}, nil
	}
}

func (a planGetArgs) referenceResult(data []byte) (ToolResult, error) {
	if data == nil {
		return ToolResult{}, errors.New("pinned file unavailable")
	}
	if result, ok := imageResult(data); ok {
		if a.Offset != nil || a.Limit != nil {
			return ToolResult{}, errors.New("read the image without text paging")
		}
		return result, nil
	}
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return ToolResult{}, errors.New("extract binary files with orrery blueprint extract")
	}
	text := pageText(a.Part, string(data), pageArgs{offset: a.Offset, limit: a.Limit})
	return ToolResult{Content: []Content{{Type: textContentType, Text: text}}}, nil
}

func (a planGetArgs) liveChangeOnly() bool {
	return a.Change != "" && a.Key == "" && a.Snapshot == "" && a.Plan == 0 && a.Version == 0
}

func (a planGetArgs) request() (*v1.DeliveryGetRequest, error) {
	if len(nonEmpty([]string{a.Design, a.Contract, a.Change})) != 1 {
		return nil, errors.New("give exactly one design, contract or change")
	}
	if a.Version < 0 || a.Plan < 0 {
		return nil, errors.New("version and plan must not be negative")
	}
	if err := checkPageArgs(a.Part, pageArgs{offset: a.Offset, limit: a.Limit}); err != nil {
		return nil, err
	}
	if (a.Part == planReferencePart) != (a.Reference != nil) {
		return nil, errors.New("part reference and a zero-based reference index go together")
	}
	switch a.Part {
	case planProgressPart:
		if !a.liveChangeOnly() {
			return nil, errors.New("part progress needs a Change id alone for current work")
		}
	case partRequirement, planChangePart, partDecision, planBlueprintPart, planOwnerBlueprintPart, planReferencePart:
		if a.Key == "" {
			return nil, fmt.Errorf("part %s needs key", a.Part)
		}
	case "", planIndexPart, planGraphPart, planBodyPart, planOwnerBodyPart, planPendingBodyPart, planPendingPlanPart:
		if a.Key != "" {
			return nil, errors.New("key needs part blueprint, ownerBlueprint, requirement, change or decision")
		}
	default:
		return nil, fmt.Errorf("unknown plan_get part %q", a.Part)
	}
	req := &v1.DeliveryGetRequest{
		Progress: a.Part == planProgressPart,
		Design:   a.Design,
		Contract: a.Contract,
		Change:   a.Change,
		Version:  a.Version,
		Plan:     a.Plan,
		Snapshot: a.Snapshot,
	}
	if a.Reference != nil {
		req.Reference = &v1.DeliveryGetRequest_Reference{Blueprint: a.Key, Index: a.Reference}
	}
	if a.Part == partRequirement {
		req.Requirement = a.Key
	}
	return req, nil
}

func (a planGetArgs) read(record *v1.DeliveryRecord) (string, error) {
	paged := pageArgs{offset: a.Offset, limit: a.Limit}
	switch a.Part {
	case "":
		return planSummary(record)
	case planIndexPart:
		return pageList(a.Part, planIndex(record), paged), nil
	case planBodyPart:
		return pageText(a.Part, record.GetBody(), paged), nil
	case planOwnerBodyPart:
		return pageText(a.Part, record.GetOwnerBody(), paged), nil
	case planPendingBodyPart:
		return pageText(a.Part, record.GetPendingBody(), paged), nil
	case planGraphPart:
		if record.GetPlan() != nil {
			return pageItem(a.Part, record.GetPlan(), paged)
		}
	case planPendingPlanPart:
		if record.GetPendingPlan() != nil {
			return pageItem(a.Part, record.GetPendingPlan(), paged)
		}
	default:
		return a.item(record, paged)
	}
	return a.Part + ": none", nil
}

func (a planGetArgs) item(record *v1.DeliveryRecord, paged pageArgs) (string, error) {
	switch a.Part {
	case planBlueprintPart, planOwnerBlueprintPart:
		return a.blueprint(record, paged)
	case partRequirement:
		for _, r := range record.GetRequirements() {
			if r.GetId() == a.Key {
				return planRequirement(record.GetBody(), r, paged)
			}
		}
	case planChangePart:
		for _, c := range record.GetPlan().GetChanges() {
			if c.GetId() == a.Key {
				return pageItem(a.Part, c, paged)
			}
		}
	case partDecision:
		n, err := strconv.Atoi(a.Key)
		if err == nil && n > 0 && n <= len(record.GetDecisions()) {
			return pageItem(a.Part, record.GetDecisions()[n-1], paged)
		}
	}
	return "", fmt.Errorf("no %s %q for %s; read part index", a.Part, a.Key, record.GetContract())
}

// A DeliveryRequirement tracks runs. The agreement holds the named proof even before any Change runs.
func planRequirement(body string, requirement *v1.DeliveryRequirement, paged pageArgs) (string, error) {
	var contract enginev1.EpicContract
	if err := protojson.Unmarshal([]byte(body), &contract); err != nil {
		return "", fmt.Errorf("read agreement: %w", err)
	}
	for _, item := range contract.GetRequirements() {
		if item.GetId() != requirement.GetId() {
			continue
		}
		claim, err := indentedJSON(item)
		if err != nil {
			return "", err
		}
		// Make applicable:false explicit alongside the reason a run is historical.
		proof, err := protojson.MarshalOptions{EmitDefaultValues: true}.Marshal(requirement)
		if err != nil {
			return "", fmt.Errorf("encode delivery proof: %w", err)
		}
		text := `{"agreement":` + claim + `,"delivery":` + string(proof) + `}`
		return pageText(partRequirement, text, paged), nil
	}
	return "", fmt.Errorf("agreement lacks requirement %q", requirement.GetId())
}

// Return only navigation and concurrency keys. Body text and proof are explicit, paged reads.
func planSummary(record *v1.DeliveryRecord) (string, error) {
	if record == nil {
		return "", errors.New("delivery returned no record; reread with plan_get")
	}
	return fmt.Sprintf(
		"design=%s contract=%s version=%d plan=%d pendingSeq=%d state=%s\n"+
			"ownerVersion=%d acceptedPlan=%d snapshot=%s judgment=%s\n"+
			"%d Requirements, %d Changes, %d decisions.%s plan_get part index for keys; "+
			"body, ownerBody and pendingBody for comparison.",
		record.GetDesign(),
		record.GetContract(),
		record.GetVersion(),
		record.GetPlan().GetRevision(),
		record.GetPendingSeq(),
		record.GetState(),
		record.GetOwnerVersion(),
		record.GetAcceptedPlan(),
		record.GetSnapshot(),
		capRunes(firstLine(record.GetJudgment()), itemTextCap),
		len(record.GetRequirements()),
		len(record.GetPlan().GetChanges()),
		len(record.GetDecisions()),
		blueprintSummary(record.GetBody()),
	), nil
}

func planIndex(record *v1.DeliveryRecord) []string {
	lines := make(
		[]string,
		0,
		len(record.GetRequirements())+len(record.GetPlan().GetChanges())+len(record.GetDecisions()),
	)
	lines = appendBlueprintIndex(lines, planBlueprintPart, record.GetBody())
	lines = appendBlueprintIndex(lines, planOwnerBlueprintPart, record.GetOwnerBody())
	for _, req := range record.GetRequirements() {
		fields := []string{partRequirement, req.GetId(), req.GetOwner(), req.GetVerdict().GetVerdict()}
		lines = append(lines, itemLine(fields, req.GetClaim()))
	}
	for _, change := range record.GetPlan().GetChanges() {
		lines = append(lines, planChangeLine(change))
	}
	for i, decision := range record.GetDecisions() {
		fields := []string{partDecision, strconv.Itoa(i + 1), decision.GetActor(), decision.GetAction(),
			fmt.Sprintf("v%d/p%d", decision.GetVersion(), decision.GetPlan())}
		lines = append(lines, itemLine(fields, decision.GetReason()))
	}
	return lines
}

// Keep each Change on one index line. Proof can run later even when its implementation
// ships in this Change. The reason explains that choice without including the specification.
func planChangeLine(change *v1.DeliveryChange) string {
	fields := []string{planChangePart, change.GetId(), change.GetPhase(), change.GetReleasedRevision(),
		planProofTiming(change.GetSpecification())}
	line := itemLine(fields, change.GetTitle())
	if reason := firstLine(change.GetReason()); reason != "" {
		line += " | " + capRunes(reason, itemTextCap)
	}
	return line
}

func planProofTiming(raw string) string {
	if raw == "" {
		return ""
	}
	var spec enginev1.EpicContract
	if err := protojson.Unmarshal([]byte(raw), &spec); err != nil {
		// Keep historical records navigable even if their execution format is unfamiliar.
		return "[proof timing unknown]"
	}
	var later []string
	for _, req := range spec.GetRequirements() {
		if req.GetItem().GetAfterRelease() {
			later = append(later, req.GetId())
		}
	}
	if len(later) == 0 {
		return ""
	}
	return "[after-release proof " + capRunes(strings.Join(later, ","), itemTextCap) + "]"
}

func (args planDecideArgs) validate() error {
	if args.Plan == nil || *args.Plan < 0 || args.Version < 1 || args.PendingSeq < 0 {
		return errors.New("copy version, plan and pendingSeq from plan_get; use plan 0 for the first Plan")
	}
	if strings.TrimSpace(args.Contract) == "" || args.Action == "" ||
		(args.Action != "assess" && strings.TrimSpace(args.Reason) == "") {
		return errors.New("contract, action and reason are required")
	}
	if !slices.Contains(planActions(), any(args.Action)) {
		return fmt.Errorf("action must be one of %v", planActions())
	}
	return args.validateDecision()
}

func (args planDecideArgs) validateDecision() error {
	if args.OwnerWords != "" && args.Action != planBegin {
		return errors.New("ownerWords is only for begin")
	}
	if (args.Action == planBegin && strings.TrimSpace(args.OwnerWords) == "") ||
		(args.PendingSeq != 0 && (args.Action == "accept" || args.Action == "reject")) {
		return errors.New("only the owner can begin or answer a pending proposal; show them the exact decision")
	}
	for i, row := range args.Verdicts {
		if err := checkPlanVerdict(row); err != nil {
			return fmt.Errorf("verdicts[%d]: %w", i, err)
		}
	}
	return nil
}

func checkPlanVerdict(row *v1.DeliveryVerdict) error {
	if strings.TrimSpace(row.GetRequirement()) == "" {
		return errors.New("requirement is required")
	}
	if strings.TrimSpace(row.GetReason()) == "" {
		return errors.New("reason is required")
	}
	if !slices.Contains(planVerdicts(), any(row.GetVerdict())) {
		return fmt.Errorf("verdict must be one of %v", planVerdicts())
	}
	if row.GetVerdict() != evidence.VerdictUndetermined && len(row.GetRuns()) == 0 {
		return errors.New("cite proof in runs or report undetermined")
	}
	return nil
}

func planDecideHandler(client orreryv1connect.DeliveryClient) ToolHandler {
	return func(ctx context.Context, call Call) (ToolResult, error) {
		var args planDecideArgs
		if err := decodeArguments(call.Arguments, &args); err != nil {
			return ToolResult{}, err
		}
		if err := args.validate(); err != nil {
			return ToolResult{}, err
		}
		req := &v1.DeliveryDecideRequest{
			Contract:   args.Contract,
			Version:    args.Version,
			Plan:       *args.Plan,
			PendingSeq: args.PendingSeq,
			Action:     args.Action,
			Reason:     args.Reason,
			Quote:      args.OwnerWords,
			Body:       args.Body,
			Snapshot:   args.Snapshot,
			Verdicts:   args.Verdicts,
		}
		if len(args.Proposed) > 0 {
			req.Proposed = &v1.DeliveryPlan{}
			if err := decodeProto(args.Proposed, req.Proposed); err != nil {
				return ToolResult{}, err
			}
		}
		if client == nil {
			return ToolResult{}, errors.New(planUnavailable)
		}
		got, err := client.Decide(ctx, connect.NewRequest(req))
		if err != nil {
			return toolFailure(err), nil
		}
		text, err := planSummary(got.Msg.GetRecord())
		if err != nil {
			return ToolResult{}, err
		}
		return ToolResult{Content: []Content{{Type: textContentType, Text: text}}}, nil
	}
}
