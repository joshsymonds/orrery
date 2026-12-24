package server

import (
	"cmp"
	"context"
	"errors"
	"slices"

	"connectrpc.com/connect"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/store"
)

// usageModelWindow is the fixed message for a model totals read whose window ends before it starts.
const usageModelWindow = "model window ends before it starts"

// usageKindPane is the session kind ModelTotals answers for a pane session. A step or engine session is named by its
// sessions.kind, but a pane session's kind is empty in the store, and an empty kind in the answer means no orrery
// session.
const usageKindPane = "pane"

// modelUse is what a model total is grouped by: the model, the kind of orrery session and, for a step, its role.
type modelUse struct {
	model, kind, role string
}

// ModelTotals answers, for each model, session kind and step role, what the finalized requests that started in a span
// did: their number, their tokens by kind and their costs. The ledger totals the requests for each model and Claude
// session, and the store says what orrery session, if any, carries each Claude session, so the two are read apart and
// merged here. A nil ledger or sessions reader answers unavailable, and a window that ends before it starts answers
// invalid argument.
func (u usageServer) ModelTotals(
	ctx context.Context,
	req *connect.Request[orreryv1.UsageModelTotalsRequest],
) (*connect.Response[orreryv1.UsageModelTotalsResponse], error) {
	if u.ledger == nil || u.sessions == nil {
		return nil, listError(connect.CodeUnavailable, usageUnavailable)
	}
	from, to := req.Msg.GetFrom(), req.Msg.GetTo()
	if to < from {
		return nil, listError(connect.CodeInvalidArgument, usageModelWindow)
	}
	totals, err := u.ledger.ModelSessionTotals(ctx, from, to)
	if err != nil {
		return nil, listError(connect.CodeInternal, "read model totals")
	}
	claudeSessions := make([]string, 0, len(totals))
	for _, total := range totals {
		claudeSessions = append(claudeSessions, total.ClaudeSession)
	}
	uses, err := u.sessions.SessionUses(ctx, claudeSessions)
	if errors.Is(err, store.ErrUnavailable) {
		return nil, listError(connect.CodeUnavailable, "store unavailable")
	}
	if err != nil {
		return nil, listError(connect.CodeInternal, "read session uses")
	}
	return connect.NewResponse(&orreryv1.UsageModelTotalsResponse{Totals: mergeModelTotals(totals, uses)}), nil
}

// mergeModelTotals sums totals by model and by the use uses gives each total's Claude session, and returns the sums as
// messages in model, session kind then role order.
func mergeModelTotals(
	totals []ledger.ModelSessionTotal,
	uses map[string]store.SessionUse,
) []*orreryv1.UsageModelTotal {
	merged := map[modelUse]*ledger.ModelTotal{}
	for _, total := range totals {
		key := modelUseOf(total.Model, total.ClaudeSession, uses)
		if total.Execution != "" {
			key = modelUse{model: total.Model, kind: store.KindEngine}
			if total.Role != "" {
				key.kind, key.role = store.KindStep, total.Role
			}
		}
		sum, ok := merged[key]
		if !ok {
			sum = &ledger.ModelTotal{}
			merged[key] = sum
		}
		sum.Add(total.ModelTotal)
	}
	keys := make([]modelUse, 0, len(merged))
	for key := range merged {
		keys = append(keys, key)
	}
	slices.SortFunc(keys, func(a, b modelUse) int {
		return cmp.Or(cmp.Compare(a.model, b.model), cmp.Compare(a.kind, b.kind), cmp.Compare(a.role, b.role))
	})
	answered := make([]*orreryv1.UsageModelTotal, 0, len(keys))
	for _, key := range keys {
		answered = append(answered, modelTotalMessage(key, merged[key]))
	}
	return answered
}

// modelUseOf returns the use of model's requests from claudeSession: no session kind when no orrery session carries the
// Claude session or it is empty, else the session's kind, with the agent as the role for a step.
func modelUseOf(model, claudeSession string, uses map[string]store.SessionUse) modelUse {
	use, ok := uses[claudeSession]
	if !ok {
		return modelUse{model: model}
	}
	switch use.Kind {
	case store.KindStep:
		return modelUse{model: model, kind: use.Kind, role: use.Agent}
	case "":
		return modelUse{model: model, kind: usageKindPane}
	default:
		return modelUse{model: model, kind: use.Kind}
	}
}

// modelTotalMessage returns the message of the total of key's requests.
func modelTotalMessage(key modelUse, total *ledger.ModelTotal) *orreryv1.UsageModelTotal {
	return &orreryv1.UsageModelTotal{
		Model:                 key.model,
		ReasoningTokens:       total.ReasoningTokens,
		ReasoningReports:      total.ReasoningReports,
		CompleteUsage:         total.CompleteUsage,
		PartialUsage:          total.PartialUsage,
		MissingUsage:          total.MissingUsage,
		SessionKind:           key.kind,
		Role:                  key.role,
		Requests:              total.Requests,
		InputTokens:           total.InputTokens,
		OutputTokens:          total.OutputTokens,
		CacheReadTokens:       total.CacheReadTokens,
		CacheWriteTokens:      total.CacheWriteTokens,
		BilledCostNanoUsd:     total.BilledCostNanoUSD,
		ListCostNanoUsd:       total.ListCostNanoUSD,
		ListInputNanoUsd:      total.ListInputNanoUSD,
		ListOutputNanoUsd:     total.ListOutputNanoUSD,
		ListCacheReadNanoUsd:  total.ListCacheReadNanoUSD,
		ListCacheWriteNanoUsd: total.ListCacheWriteNanoUSD,
		UnpricedRequests:      total.UnpricedRequests,
		UnbilledRequests:      total.UnbilledRequests,
	}
}
