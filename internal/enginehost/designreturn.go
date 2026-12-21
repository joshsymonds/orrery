package enginehost

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/joshsymonds/orrery/internal/store"
)

// designReturn runs after provider restoration and schema validation, before
// recording the round. Unlike ReturnCheck, it preserves the independent judge.
// The role, offer, start revision and prompt all survive readoption.
func (r *stepRun) designReturn(value json.RawMessage) (json.RawMessage, error) {
	switch r.role {
	case "scout", "steelman", guidanceRoleTestRunner:
	default:
		return value, nil
	}
	offer, err := schemaRoot(r.schema)
	if err != nil {
		return value, err
	}
	var fields map[string]any
	if err := json.Unmarshal(value, &fields); err != nil {
		return value, fmt.Errorf("read design return: %w", err)
	}
	switch offer["title"] {
	case "Design research":
		if err := designText(fields, "answer"); err != nil {
			return value, err
		}
		// The source is the controller's single line before the question.
		// Always include the resolved commit even for a symbolic assignment.
		_, source, _ := strings.Cut(r.prompt, "\n## Checkout\n\n")
		line, _, _ := strings.Cut(source, "\n")
		fields["checkout"] = strings.TrimSpace(r.start + " " + line)
	case "Design reproduction":
		return value, checkReproduction(fields)
	case "Steelman discovery":
		fields["pass"] = store.StepDiscovery
		err = checkSteelman(fields, offer)
	case "Steelman closure":
		fields["pass"] = store.StepClosure
		err = checkSteelman(fields, offer)
	default:
		// Earlier offers required the model's checkout, pass or exit sentinel.
		return value, nil
	}
	if err != nil {
		return value, err
	}
	record, err := json.Marshal(fields)
	if err != nil {
		return value, fmt.Errorf("record design return: %w", err)
	}
	return record, nil
}

func designText(fields map[string]any, keys ...string) error {
	for _, key := range keys {
		text, _ := fields[key].(string)
		if strings.TrimSpace(text) == "" {
			return fmt.Errorf("%s needs nonblank text", key)
		}
	}
	return nil
}

func checkReproduction(fields map[string]any) error {
	if err := designText(fields, "summary"); err != nil {
		return err
	}
	for _, key := range []string{"exit_code", "output"} {
		_, present := fields[key]
		if present != (fields["status"] == "done") {
			return fmt.Errorf("%s is required for a completed command and must be omitted when blocked", key)
		}
	}
	return nil
}

func checkSteelman(fields, offer map[string]any) error {
	if err := designText(fields, "evidence_and_coverage"); err != nil {
		return err
	}
	if fields["status"] == "blocked" {
		for _, key := range []string{
			"verdict", "strongest_case", "strongest_alternative", "findings", "ledger", "concerns", "asks_for",
		} {
			if _, ok := fields[key]; ok {
				return fmt.Errorf("omit %s when blocked", key)
			}
		}
		fields["verdict"] = "BLOCKED"
		return designText(fields, "blocked_on")
	}
	if _, ok := fields["blocked_on"]; ok {
		return errors.New("omit blocked_on when done")
	}
	if err := designText(fields, "verdict"); err != nil {
		return err
	}
	if fields["pass"] == store.StepClosure {
		return checkClosureWords(fields, offer)
	}
	if err := designText(fields, "strongest_case", "strongest_alternative"); err != nil {
		return err
	}
	items, _ := fields["findings"].([]any)
	if (len(items) > 0) != (fields["verdict"] != "READY") {
		return errors.New("give findings only and always for REVISE or NEEDS_DECISION")
	}
	return numberDesignItems(items, "S", "impact")
}

// The schema checks membership. Require exactly one explained word for every
// offered ID, including when multiple passes have found similar concerns.
func checkClosureWords(fields, offer map[string]any) error {
	ledger, _ := schemaProperty(offer, "ledger")
	items, _ := ledger["items"].(map[string]any)
	id, _ := schemaProperty(items, "id")
	offered, _ := id["enum"].([]any)
	words, _ := fields["ledger"].([]any)
	seen := map[string]bool{}
	open := false
	for _, raw := range words {
		word, _ := raw.(map[string]any)
		key, _ := word["id"].(string)
		if seen[key] {
			return fmt.Errorf("duplicate ledger word for %s", key)
		}
		seen[key] = true
		if err := designText(word, "note"); err != nil {
			return fmt.Errorf("ledger %s: %w", key, err)
		}
		open = open || word["word"] == "not_satisfied"
	}
	for _, raw := range offered {
		key, _ := raw.(string)
		if !seen[key] {
			return fmt.Errorf("missing ledger word for %s", key)
		}
	}
	concerns, _ := fields["concerns"].([]any)
	switch fields["verdict"] {
	case "READY":
		if open || len(concerns) > 0 || fields["asks_for"] != nil {
			return errors.New("READY requires satisfied ledger items, no concerns and no asks_for")
		}
	case "STILL_OPEN":
		if !open {
			return errors.New("STILL_OPEN needs a not_satisfied ledger word")
		}
	case "CHANGE_INDUCED_CONCERN":
		if len(concerns) == 0 {
			return errors.New("CHANGE_INDUCED_CONCERN needs a concern")
		}
	}
	if _, ok := fields["asks_for"]; ok {
		if err := designText(fields, "asks_for"); err != nil {
			return err
		}
	}
	return numberDesignItems(concerns, "C", "text")
}

func numberDesignItems(items []any, prefix, impact string) error {
	for i, raw := range items {
		item, _ := raw.(map[string]any)
		if err := designText(item, "contract", impact, "evidence", "change"); err != nil {
			return fmt.Errorf("item %d: %w", i+1, err)
		}
		refs, _ := item["affects"].([]any)
		for j, ref := range refs {
			row, _ := ref.(map[string]any)
			if err := designText(row, "contract", "row"); err != nil {
				return fmt.Errorf("item %d affects[%d]: %w", i+1, j, err)
			}
		}
		item["id"] = fmt.Sprintf("%s%d", prefix, i+1)
	}
	return nil
}
