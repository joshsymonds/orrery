//go:build proofreplay

package stepmcp

import (
	"context"
	"errors"
)

// ReplayDesignGuide calls the registered design_guide tool.
func ReplayDesignGuide(ctx context.Context) (string, error) {
	list, err := stageTools(nil)
	if err != nil {
		return "", err
	}
	for _, tool := range list {
		if tool.Name == "design_guide" {
			result, callErr := tool.Handler(ctx, Call{Arguments: []byte("{}")})
			if callErr != nil {
				return "", callErr
			}
			if len(result.Content) == 1 {
				return result.Content[0].Text, nil
			}
		}
	}
	return "", errors.New("missing design_guide response")
}
