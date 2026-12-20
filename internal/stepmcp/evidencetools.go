package stepmcp

import (
	"context"
	"crypto/sha256"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/joshsymonds/orrery/internal/fleet"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/rpcretry"
)

// evidenceRunArgs is the arguments of evidence_run, described for its input schema. The handler decodes the arguments
// with protojson, which refuses an unknown key, so the struct is never decoded into.
type evidenceRunArgs struct {
	Epic     string `json:"epic"`
	Item     string `json:"item"`
	Revision string `json:"revision"`
	Phase    string `json:"phase"`
}

// evidenceListArgs is the arguments of evidence_list, described for its input schema as evidenceRunArgs is.
type evidenceListArgs struct {
	Epic string `json:"epic"`
}

// evidenceGetArgs is the arguments of evidence_get, described for its input schema. The handler decodes the arguments
// with decodeArguments, which refuses an unknown key. Lines, before and match shape the text of a UTF-8 answer, and
// evidenceGetText renders it; Lines and Before are never negative, which the handler refuses.
type evidenceGetArgs struct {
	Run    string `json:"run"              jsonschema:"the id of the evidence run"`
	Name   string `json:"name,omitempty"   jsonschema:"the artifact's repository-relative path; omitted for the run's log"`
	Stderr bool   `json:"stderr,omitempty" jsonschema:"read the run's stderr log instead of its stdout log; only without name"`
	Lines  int    `json:"lines,omitempty"  jsonschema:"how many lines to return, 40 by default"`
	Before int    `json:"before,omitempty" jsonschema:"return only lines numbered below this one, to page backward"`
	Match  string `json:"match,omitempty"  jsonschema:"return only lines that contain this text"`
}

// evidenceCaptureArgs preserves zero separately from omission for each sizing hint.
type evidenceCaptureArgs struct {
	Commit string   `json:"commit"           jsonschema:"the commit the command runs at"`
	Argv   []string `json:"argv"             jsonschema:"the command to run, as its argv; at least one element"`
	Runner string   `json:"runner,omitempty" jsonschema:"the project runner the command runs under, or local"`
	Briefs []string `json:"briefs"           jsonschema:"the ids of the evidence runs the capture is for; at least one"`
	Files  []string `json:"files,omitempty"  jsonschema:"repository-relative paths of the files to keep"`
	Cores  *float64 `json:"cores,omitempty"  jsonschema:"estimated CPU cores, fractional allowed"`
	Memory *int64   `json:"memory,omitempty" jsonschema:"estimated peak RAM in bytes"`
	Gpus   *int64   `json:"gpus,omitempty"   jsonschema:"estimated whole GPU device count"`
	Vram   *int64   `json:"vram,omitempty"   jsonschema:"estimated peak VRAM in bytes"`
}

// evidenceAttachArgs is the arguments of evidence_attach, described for its input schema as evidenceCaptureArgs is.
type evidenceAttachArgs struct {
	Capture string   `json:"capture" jsonschema:"the id of the capture to attach"`
	Briefs  []string `json:"briefs"  jsonschema:"the ids of the evidence runs to attach the capture to; at least one"`
}

// evidenceCapturesArgs is the arguments of evidence_captures, described for its input schema as evidenceListArgs is.
type evidenceCapturesArgs struct {
	Commit string `json:"commit" jsonschema:"the commit whose captures are listed"`
}

// evidenceLeaveArgs is the arguments of evidence_leave, described for its input schema as evidenceAttachArgs is.
type evidenceLeaveArgs struct {
	Briefs []string `json:"briefs" jsonschema:"the ids of the evidence runs to leave unattached; at least one"`
	Reason string   `json:"reason" jsonschema:"why the runs are left unattached"`
}

// CaptureNext is the next of evidence_capture's result: what the caller does with the started capture, after the id.
// orreryd attaches it to its briefs when it ends, and its end arrives as an event, so the caller neither waits nor
// polls.
const CaptureNext = "The capture runs in the background, and orrery attaches it to each of its briefs still open when " +
	"it ends, so do not wait for it or attach it. Its end arrives in this conversation as an orrery-event; do not " +
	"poll for it."

// evidenceTools returns the evidence tools, each calling evidence and timing its retries on clock.
func evidenceTools(evidence enginev1connect.EvidenceClient, clock rpcretry.Clock) ([]Tool, error) {
	runInput, err := argumentSchema[evidenceRunArgs](nil)
	if err != nil {
		return nil, err
	}
	listInput, err := argumentSchema[evidenceListArgs](nil)
	if err != nil {
		return nil, err
	}
	getInput, err := argumentSchema[evidenceGetArgs](nil)
	if err != nil {
		return nil, err
	}
	captureInput, err := argumentSchema[evidenceCaptureArgs](nil)
	if err != nil {
		return nil, err
	}
	attachInput, err := argumentSchema[evidenceAttachArgs](nil)
	if err != nil {
		return nil, err
	}
	capturesInput, err := argumentSchema[evidenceCapturesArgs](nil)
	if err != nil {
		return nil, err
	}
	leaveInput, err := argumentSchema[evidenceLeaveArgs](nil)
	if err != nil {
		return nil, err
	}
	return []Tool{
		{
			Name: "evidence_run",
			Description: "Run an item's evidence at a revision for one phase, red or green. Returns the evidence run. " +
				"A refusal names the field that failed.",
			InputSchema: runInput,
			Handler:     evidenceRunHandler(evidence, clock),
		},
		{
			Name:        "evidence_list",
			Step:        true,
			Description: "List a change's evidence runs.",
			InputSchema: listInput,
			Handler:     evidenceListHandler(evidence, clock),
		},
		{
			Name: "evidence_get",
			Step: true,
			Description: "Return one artifact of an evidence run by its path, or the run's stdout log when name is omitted, " +
				"or its stderr log with stderr. UTF-8 bytes come back as numbered text lines: the last lines lines, " +
				"40 by default; before pages backward to lines numbered below it; match keeps only lines that contain it. " +
				"Image artifacts display directly. Other binary data comes back as base64.",
			InputSchema: getInput,
			Handler:     evidenceGetHandler(evidence, clock),
		},
		{
			Name: "evidence_capture",
			Step: true,
			Description: "Run a command at a commit under a project runner, as a capture of the evidence runs in briefs. " +
				"Returns the capture id and says its end arrives as an event.",
			InputSchema: captureInput,
			Handler:     evidenceCaptureHandler(evidence, clock),
		},
		{
			Name:        "evidence_attach",
			Step:        true,
			Description: "Attach a capture to the evidence runs in briefs. Returns the runs it moved.",
			InputSchema: attachInput,
			Handler:     evidenceAttachHandler(evidence, clock),
		},
		{
			Name: "evidence_captures",
			Step: true,
			Description: "List the captures at a commit for this session, one line per capture as orrery renders it. " +
				"No lines come back when the commit has none.",
			InputSchema: capturesInput,
			Handler:     evidenceCapturesHandler(evidence, clock),
		},
		{
			Name: "evidence_leave",
			Step: true,
			Description: "Leave evidence runs unattached for the reason given, instead of attaching a capture to them. " +
				"Returns the runs left, one line each: id, item, phase and state.",
			InputSchema: leaveInput,
			Handler:     evidenceLeaveHandler(evidence, clock),
		},
	}, nil
}

// evidenceCall calls call and retries it while retryable accepts its error and rpcretry.Window has not passed on clock.
// It returns the response of the call that succeeded, or the error of the last one.
func evidenceCall[Reply any](
	ctx context.Context,
	clock rpcretry.Clock,
	retryable func(error) bool,
	call func(context.Context) (*connect.Response[Reply], error),
) (*connect.Response[Reply], error) {
	var res *connect.Response[Reply]
	err := rpcretry.Do(ctx, clock, retryable, func(callCtx context.Context) error {
		var callErr error
		res, callErr = call(callCtx)
		return callErr
	})
	return res, errors.Join(err)
}

// evidenceRunHandler answers evidence_run. A run is not idempotent: orreryd may have stored and started it before a
// call that answered, so only a call that never connected is sent again.
func evidenceRunHandler(evidence enginev1connect.EvidenceClient, clock rpcretry.Clock) ToolHandler {
	return func(ctx context.Context, call Call) (ToolResult, error) {
		var req v1.RunEvidenceRequest
		if err := decodeProto(call.Arguments, &req); err != nil {
			return ToolResult{}, err
		}
		ran, err := evidenceCall(ctx, clock, rpcretry.NeverConnected,
			func(callCtx context.Context) (*connect.Response[v1.RunEvidenceResponse], error) {
				return evidence.RunEvidence(callCtx, connect.NewRequest(&req))
			})
		if err != nil {
			return toolFailure(err), nil
		}
		return protoResult(ran.Msg.GetRun())
	}
}

// evidenceListHandler answers evidence_list. A read is sent again when orreryd answers Unavailable or a restart cuts the
// call.
func evidenceListHandler(evidence enginev1connect.EvidenceClient, clock rpcretry.Clock) ToolHandler {
	return func(ctx context.Context, call Call) (ToolResult, error) {
		var req v1.ListEvidenceRequest
		if err := decodeProto(call.Arguments, &req); err != nil {
			return ToolResult{}, err
		}
		listed, err := evidenceCall(ctx, clock, rpcretry.Unavailable,
			func(callCtx context.Context) (*connect.Response[v1.ListEvidenceResponse], error) {
				return evidence.ListEvidence(callCtx, connect.NewRequest(&req))
			})
		if err != nil {
			return toolFailure(err), nil
		}
		return protoResult(listed.Msg)
	}
}

// evidenceGetHandler answers evidence_get. Its negative lines or before is refused before the artifact is read, and the
// answer is the text evidenceGetText renders.
func evidenceGetHandler(evidence enginev1connect.EvidenceClient, clock rpcretry.Clock) ToolHandler {
	return func(ctx context.Context, call Call) (ToolResult, error) {
		var args evidenceGetArgs
		if err := decodeArguments(call.Arguments, &args); err != nil {
			return ToolResult{}, err
		}
		if args.Lines < 0 {
			return ToolResult{}, errors.New("lines: must not be negative")
		}
		if args.Before < 0 {
			return ToolResult{}, errors.New("before: must not be negative")
		}
		request := &v1.GetEvidenceArtifactRequest{Run: args.Run, Name: args.Name, Stderr: args.Stderr}
		got, err := evidenceCall(ctx, clock, rpcretry.Unavailable,
			func(callCtx context.Context) (*connect.Response[v1.GetEvidenceArtifactResponse], error) {
				return evidence.GetEvidenceArtifact(callCtx, connect.NewRequest(request))
			})
		if err != nil {
			return toolFailure(err), nil
		}
		if args.Name != "" {
			if result, ok := imageResult(got.Msg.GetData()); ok {
				if got.Msg.GetHash() != fmt.Sprintf("%x", sha256.Sum256(got.Msg.GetData())) {
					return toolFailure(errors.New("image digest differs from the retained artifact")), nil
				}
				return result, nil
			}
		}
		return ToolResult{Content: []Content{{Type: textContentType, Text: evidenceGetText(args, got.Msg)}}}, nil
	}
}

// evidenceCaptureHandler answers evidence_capture. It refuses a missing commit, argv or briefs before the capture is
// asked for, and answers with the capture id and CaptureNext.
func evidenceCaptureHandler(evidence enginev1connect.EvidenceClient, clock rpcretry.Clock) ToolHandler {
	return func(ctx context.Context, call Call) (ToolResult, error) {
		// Keep the original protojson decoder's exact names and duplicate rejection:
		// a second key must not replace the command or erase a submitted estimate.
		var args evidenceCaptureArgs
		if err := json.Unmarshal(call.Arguments, &args, json.RejectUnknownMembers(true)); err != nil {
			return ToolResult{}, fmt.Errorf("decode arguments: %w", err)
		}
		req := v1.CaptureEvidenceRequest{
			Commit: args.Commit,
			Argv:   args.Argv,
			Runner: args.Runner,
			Briefs: args.Briefs,
			Files:  args.Files,
		}
		if args.Cores != nil || args.Memory != nil || args.Gpus != nil || args.Vram != nil {
			req.Estimate = fleet.Dimensions{
				CPUCores:  args.Cores,
				RAMBytes:  args.Memory,
				GPUCount:  args.Gpus,
				VRAMBytes: args.Vram,
			}.Wire()
			if !fleet.ValidSubmission(req.Estimate) {
				return ToolResult{}, errors.New("estimates must be finite and nonnegative")
			}
		}
		if err := requireString("commit", req.GetCommit()); err != nil {
			return ToolResult{}, err
		}
		if err := requireList("argv", req.GetArgv()); err != nil {
			return ToolResult{}, err
		}
		if err := requireList("briefs", req.GetBriefs()); err != nil {
			return ToolResult{}, err
		}
		captured, err := evidenceCall(ctx, clock, rpcretry.NeverConnected,
			func(callCtx context.Context) (*connect.Response[v1.CaptureEvidenceResponse], error) {
				return evidence.CaptureEvidence(callCtx, connect.NewRequest(&req))
			})
		if err != nil {
			return toolFailure(err), nil
		}
		return captureResult(captured.Msg)
	}
}

// captureResult preserves the legacy acknowledgement when no feedback was supplied.
func captureResult(msg *v1.CaptureEvidenceResponse) (ToolResult, error) {
	result := map[string]any{"capture": msg.GetCapture(), "next": CaptureNext}
	if id := msg.GetRequestId(); id != "" {
		result["requestId"] = id
	}
	if prior := msg.GetPrior(); len(prior) != 0 {
		rows := make([]jsontext.Value, len(prior))
		for i, feedback := range prior {
			data, err := protojson.Marshal(feedback)
			if err != nil {
				return ToolResult{}, fmt.Errorf("encode prior feedback: %w", err)
			}
			rows[i] = data
		}
		result["prior"] = rows
	}
	return textResult(result)
}

// evidenceAttachHandler answers evidence_attach. It refuses a missing capture or briefs before the attach is asked for,
// and answers with the runs the attach moved.
func evidenceAttachHandler(evidence enginev1connect.EvidenceClient, clock rpcretry.Clock) ToolHandler {
	return func(ctx context.Context, call Call) (ToolResult, error) {
		var req v1.AttachEvidenceRequest
		if err := decodeProto(call.Arguments, &req); err != nil {
			return ToolResult{}, err
		}
		if err := requireString("capture", req.GetCapture()); err != nil {
			return ToolResult{}, err
		}
		if err := requireList("briefs", req.GetBriefs()); err != nil {
			return ToolResult{}, err
		}
		attached, err := evidenceCall(ctx, clock, rpcretry.NeverConnected,
			func(callCtx context.Context) (*connect.Response[v1.AttachEvidenceResponse], error) {
				return evidence.AttachEvidence(callCtx, connect.NewRequest(&req))
			})
		if err != nil {
			return toolFailure(err), nil
		}
		return protoResult(attached.Msg)
	}
}

// evidenceCapturesHandler answers evidence_captures. It refuses a missing commit before the listing is asked for, and
// answers with each capture's line as orreryd renders it, one per line.
func evidenceCapturesHandler(evidence enginev1connect.EvidenceClient, clock rpcretry.Clock) ToolHandler {
	return func(ctx context.Context, call Call) (ToolResult, error) {
		var req v1.ListCapturesRequest
		if err := decodeProto(call.Arguments, &req); err != nil {
			return ToolResult{}, err
		}
		if err := requireString("commit", req.GetCommit()); err != nil {
			return ToolResult{}, err
		}
		listed, err := evidenceCall(ctx, clock, rpcretry.NeverConnected,
			func(callCtx context.Context) (*connect.Response[v1.ListCapturesResponse], error) {
				return evidence.ListCaptures(callCtx, connect.NewRequest(&req))
			})
		if err != nil {
			return toolFailure(err), nil
		}
		return linesResult(listed.Msg.GetCaptures()), nil
	}
}

// evidenceLeaveHandler answers evidence_leave. It refuses missing briefs before the leave is asked for, and answers
// with one line per run it left: its id, item, phase and state. The reason may be empty, since orreryd decides whether
// it is acceptable.
func evidenceLeaveHandler(evidence enginev1connect.EvidenceClient, clock rpcretry.Clock) ToolHandler {
	return func(ctx context.Context, call Call) (ToolResult, error) {
		var req v1.LeaveEvidenceRequest
		if err := decodeProto(call.Arguments, &req); err != nil {
			return ToolResult{}, err
		}
		if err := requireList("briefs", req.GetBriefs()); err != nil {
			return ToolResult{}, err
		}
		left, err := evidenceCall(ctx, clock, rpcretry.NeverConnected,
			func(callCtx context.Context) (*connect.Response[v1.LeaveEvidenceResponse], error) {
				return evidence.LeaveEvidence(callCtx, connect.NewRequest(&req))
			})
		if err != nil {
			return toolFailure(err), nil
		}
		lines := make([]string, 0, len(left.Msg.GetRuns()))
		for _, run := range left.Msg.GetRuns() {
			fields := []string{run.GetId(), run.GetItem(), run.GetPhase(), run.GetState()}
			lines = append(lines, strings.Join(fields, " "))
		}
		return linesResult(lines), nil
	}
}

// linesResult returns lines as one text content block, one line each, in the order given.
func linesResult(lines []string) ToolResult {
	return ToolResult{Content: []Content{{Type: textContentType, Text: strings.Join(lines, "\n")}}}
}

// requireList reports an error naming field when values is empty.
func requireList(field string, values []string) error {
	if len(values) == 0 {
		return errors.New(field + " is required")
	}
	return nil
}
