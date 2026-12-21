package stepmcp

import (
	"context"
	"errors"
	"fmt"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/proof"
)

// WithProofs installs the session-authenticated inspection client.
func WithProofs(client orreryv1connect.ProofsClient) Option {
	return func(opts *serverOptions) { opts.proofs = client }
}

// ProofQuery is shared by plan trace and proof_get. Version selects an agreement, not a wire format.
type ProofQuery struct {
	Design        string `json:"design,omitempty"`
	Contract      string `json:"contract,omitempty"`
	Change        string `json:"change,omitempty"`
	Version       int64  `json:"version,omitempty"`
	Plan          int64  `json:"plan,omitempty"`
	Requirement   string `json:"requirement,omitempty"`
	Snapshot      string `json:"snapshot,omitempty"`
	Continuation  string `json:"continuation,omitempty"`
	PageSize      uint32 `json:"pageSize,omitempty"`
	Context       string `json:"context,omitempty"`
	Focus         string `json:"focus,omitempty"`
	RecordID      string `json:"recordId,omitempty"`
	LinkID        string `json:"linkId,omitempty"`
	Links         string `json:"links,omitempty"`
	Reverse       bool   `json:"reverse,omitempty"`
	ObservationID string `json:"observationId,omitempty"`
	Run           string `json:"run,omitempty"`
	Kind          string `json:"kind,omitempty"`
	Name          string `json:"name,omitempty"`
}

func proofTool(client orreryv1connect.ProofsClient) (Tool, error) {
	schema, schemaErr := argumentSchema[ProofQuery](nil)
	if schemaErr != nil {
		return Tool{}, schemaErr
	}
	return Tool{
		Name:        "proof_get",
		Step:        true,
		InputSchema: schema,
		Description: "Read one proof index page by design, contract (optional version and plan) or change. Keep scope, snapshot and selector with continuation. Use context for a section (delivery by contract or design for combined verdicts and observation IDs, assessment for questions addressed to the working Director, index, claims, comparisons, dependencies, gates, coverage, observations, history, applicability or invalidation) and optional focus for an entry key. Use recordId for exact detail or superseded history, linkId for an edge, links for neighbors (reverse for incoming). For authorized bytes give observationId, run, kind (log, stderr or artifact) and artifact name. Image artifacts display directly. A claim is not a run.",
		Handler: func(ctx context.Context, call Call) (ToolResult, error) {
			var q ProofQuery
			if err := decodeArguments(call.Arguments, &q); err != nil {
				return ToolResult{}, err
			}
			page, err := q.page(ctx, client)
			if err != nil {
				return toolFailure(err), nil
			}
			if q.Kind == "artifact" {
				if result, ok := imageResult(page.Artifact); ok {
					return result, nil
				}
			}
			text, err := proofPageJSON(page)
			if err != nil {
				return toolFailure(err), nil
			}
			return ToolResult{Content: []Content{{Type: textContentType, Text: text}}}, nil
		},
	}, nil
}

// Read returns just the requested page as protobuf JSON, including optional empty bytes.
func (q ProofQuery) Read(ctx context.Context, client orreryv1connect.ProofsClient) (string, error) {
	page, err := q.page(ctx, client)
	if err != nil {
		return "", err
	}
	return proofPageJSON(page)
}

func (q ProofQuery) page(ctx context.Context, client orreryv1connect.ProofsClient) (*v1.ProofsGetResponse, error) {
	req, err := q.request()
	if err != nil {
		return nil, err
	}
	if client == nil {
		return nil, errors.New("proofs unavailable: there is no orreryd connection")
	}
	response, err := client.Get(ctx, connect.NewRequest(req))
	if err != nil {
		return nil, fmt.Errorf("proof_get: %w", err)
	}
	if response == nil || response.Msg == nil || !proof.ContextAnswered(req, response.Msg) {
		return nil, proof.ErrUnavailable
	}
	if req.GetArtifact() == nil && response.Msg.Artifact != nil {
		return nil, proof.ErrIntegrity
	}
	return response.Msg, nil
}

func proofPageJSON(page *v1.ProofsGetResponse) (string, error) {
	data, err := protojson.Marshal(page)
	if err != nil {
		return "", fmt.Errorf("encode proof page: %w", err)
	}
	return string(data), nil
}

func (q ProofQuery) request() (*v1.ProofsGetRequest, error) {
	if populated(q.Design, q.Contract, q.Change) != 1 {
		return nil, errors.New("supply exactly one design, contract or change")
	}
	if q.Contract == "" && (q.Version != 0 || q.Plan != 0) {
		return nil, errors.New("version and plan require contract")
	}
	req := &v1.ProofsGetRequest{
		Version:      proof.Version,
		Requirement:  q.Requirement,
		Snapshot:     q.Snapshot,
		Continuation: q.Continuation,
		PageSize:     q.PageSize,
	}
	switch {
	case q.Design != "":
		req.Root = &v1.ProofsGetRequest_Design{Design: q.Design}
	case q.Change != "":
		req.Root = &v1.ProofsGetRequest_Change{Change: q.Change}
	default:
		req.Root = &v1.ProofsGetRequest_Contract{
			Contract: &v1.ProofRecord_Agreement{Contract: q.Contract, Version: q.Version, Plan: q.Plan},
		}
	}
	if err := q.selectDetail(req); err != nil {
		return nil, err
	}
	return req, nil
}

func populated(values ...string) int {
	count := 0
	for _, value := range values {
		if value != "" {
			count++
		}
	}
	return count
}

func (q ProofQuery) validateSelectors() error {
	if populated(q.Context, q.RecordID, q.LinkID, q.Links, q.ObservationID) > 1 {
		return errors.New("choose only one proof selector")
	}
	if q.Reverse && q.Links == "" {
		return errors.New("reverse requires links")
	}
	if q.ObservationID == "" && populated(q.Run, q.Kind, q.Name) > 0 {
		return errors.New("run, kind and name require observationId")
	}
	if q.Focus != "" && q.Context == "" {
		return errors.New("focus requires context")
	}
	return nil
}

func (q ProofQuery) selectDetail(req *v1.ProofsGetRequest) error {
	if err := q.validateSelectors(); err != nil {
		return err
	}
	switch {
	case q.Context != "":
		req.Selector = &v1.ProofsGetRequest_Context{
			Context: &v1.ProofsGetRequest_ContextSelector{Section: q.Context, Focus: q.Focus},
		}
	case q.RecordID != "":
		req.Selector = &v1.ProofsGetRequest_RecordId{RecordId: q.RecordID}
	case q.LinkID != "":
		req.Selector = &v1.ProofsGetRequest_LinkId{LinkId: q.LinkID}
	case q.Links != "":
		req.Selector = &v1.ProofsGetRequest_Links{
			Links: &v1.ProofsGetRequest_Neighborhood{RecordId: q.Links, Reverse: q.Reverse},
		}
	case q.ObservationID != "":
		if q.Run == "" || q.Kind == "" || (q.Kind == "artifact" && q.Name == "") {
			return errors.New("supply run, kind and (for artifacts) name")
		}
		req.Selector = &v1.ProofsGetRequest_Artifact{
			Artifact: &v1.ProofsGetRequest_ArtifactSelector{
				ObservationId: q.ObservationID,
				Output:        &v1.ProofRecord_Output{Run: q.Run, Kind: q.Kind, Name: q.Name},
			},
		}
	}
	return nil
}
