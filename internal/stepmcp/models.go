package stepmcp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/gen/vada/engine/v1/enginev1connect"
	"github.com/joshsymonds/vada/internal/providercli"
	"github.com/joshsymonds/vada/internal/store"
)

func unavailableModels(reason string) map[string]string {
	return map[string]string{"unavailable": reason}
}

func modelList(steps enginev1connect.StepsClient) ToolHandler {
	return func(ctx context.Context, call Call) (ToolResult, error) {
		if err := decodeArguments(call.Arguments, &struct{}{}); err != nil {
			return ToolResult{}, err
		}
		catalog := nodeModels(ctx)
		resp, err := steps.ListStepModels(ctx, connect.NewRequest(&v1.ListStepModelsRequest{}))
		if err != nil {
			unavailable := unavailableModels(err.Error())
			catalog["agents"], catalog["codex"] = unavailable, unavailable
			return textResult(catalog)
		}
		msg := resp.Msg
		if msg.AgentsUnavailable != "" {
			catalog["agents"] = unavailableModels(msg.AgentsUnavailable)
		} else {
			catalog["agents"] = append([]*v1.StepAgent{}, msg.Agents...)
		}
		models := make([]providercli.Model, 0, len(msg.CodexModels))
		for _, id := range msg.CodexModels {
			models = append(models, providercli.Model{ID: id})
		}
		catalog["codex"] = models
		return textResult(catalog)
	}
}

// A read-only provider's snapshot covers only the node-local subscriptions.
func nodeModels(ctx context.Context) map[string]any {
	var catalog map[string]any
	snapshot := os.Getenv("VADA_MODEL_CATALOG")
	if snapshot != "" && json.Unmarshal([]byte(snapshot), &catalog) == nil && catalog != nil {
		return catalog
	}
	state := os.Getenv("VADA_PROVIDER_STATE")
	if state == "" {
		path, err := store.Path(os.Getenv)
		if err != nil {
			unavailable := unavailableModels(err.Error())
			return map[string]any{"antigravity": unavailable, "muse": unavailable}
		}
		state = filepath.Dir(path)
	}
	return providercli.Catalog(ctx, state)
}
