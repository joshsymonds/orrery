package stepmcp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/joshsymonds/orrery/internal/providercli"
	"github.com/joshsymonds/orrery/internal/store"
)

func modelList(ctx context.Context, call Call) (ToolResult, error) {
	if err := decodeArguments(call.Arguments, &struct{}{}); err != nil {
		return ToolResult{}, err
	}
	path, err := store.Path(os.Getenv)
	if err != nil {
		return ToolResult{}, fmt.Errorf("locate provider homes: %w", err)
	}
	state := filepath.Dir(path)
	if dir := os.Getenv("ORRERY_PROVIDER_STATE"); dir != "" {
		state = dir
	}
	if snapshot := os.Getenv("ORRERY_MODEL_CATALOG"); snapshot != "" && json.Valid([]byte(snapshot)) {
		return textResult(json.RawMessage(snapshot))
	}
	return textResult(providercli.Catalog(ctx, state))
}
