package enginehost

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/joshsymonds/orrery/internal/store"
)

// Preserve presence even for empty fields, and keep the parts of the return
// the engine does not interpret when adding checkout, pass and item IDs.
type designFields map[string]json.RawMessage

type designLedgerWord struct {
	ID   string `json:"id"`
	Word string `json:"word"`
	Note string `json:"note"`
}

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
	var fields designFields
	if err = json.Unmarshal(value, &fields); err != nil {
		return value, fmt.Errorf("read design return: %w", err)
	}
	switch offer["title"] {
	case "Design research":
		if answerErr := fields.requireText("answer"); answerErr != nil {
			return value, answerErr
		}
		// The source is the controller's single line before the question.
		// Always include the resolved commit even for a symbolic assignment.
		_, source, _ := strings.Cut(r.prompt, "\n## Checkout\n\n")
		line, _, _ := strings.Cut(source, "\n")
		err = fields.set("checkout", strings.TrimSpace(r.start+" "+line))
	case "Design reproduction":
		return value, fields.checkReproduction()
	case "Steelman discovery":
		err = fields.checkSteelman(store.StepDiscovery, offer)
	case "Steelman closure":
		err = fields.checkSteelman(store.StepClosure, offer)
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

func (fields designFields) set(key string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("record %s: %w", key, err)
	}
	fields[key] = raw
	return nil
}

func (fields designFields) requireText(keys ...string) error {
	for _, key := range keys {
		if strings.TrimSpace(stringField(fields, key)) == "" {
			return fmt.Errorf("%s needs nonblank text", key)
		}
	}
	return nil
}

func designRows[T any](fields designFields, key string) ([]T, error) {
	raw, present := fields[key]
	if !present {
		return nil, nil
	}
	var rows []T
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, fmt.Errorf("read %s: %w", key, err)
	}
	return rows, nil
}

func (fields designFields) checkReproduction() error {
	if err := fields.requireText("summary"); err != nil {
		return err
	}
	done := stringField(fields, "status") == "done"
	for _, key := range []string{"exit_code", "output"} {
		_, present := fields[key]
		if present != done {
			return fmt.Errorf("%s is required for a completed command and must be omitted when blocked", key)
		}
	}
	return nil
}

func (fields designFields) checkSteelman(pass string, offer map[string]any) error {
	if err := fields.set("pass", pass); err != nil {
		return err
	}
	if err := fields.requireText("evidence_and_coverage"); err != nil {
		return err
	}
	if stringField(fields, "status") == "blocked" {
		for _, key := range []string{
			"verdict", "strongest_case", "strongest_alternative", "findings", "ledger", "concerns", "asks_for",
		} {
			if _, ok := fields[key]; ok {
				return fmt.Errorf("omit %s when blocked", key)
			}
		}
		if err := fields.requireText("blocked_on"); err != nil {
			return err
		}
		return fields.set("verdict", "BLOCKED")
	}
	if _, ok := fields["blocked_on"]; ok {
		return errors.New("omit blocked_on when done")
	}
	if err := fields.requireText("verdict"); err != nil {
		return err
	}
	verdict := stringField(fields, "verdict")
	if pass == store.StepClosure {
		return fields.checkClosure(offer, verdict)
	}
	return fields.checkDiscovery(verdict)
}

func (fields designFields) checkDiscovery(verdict string) error {
	if err := fields.requireText("strongest_case", "strongest_alternative"); err != nil {
		return err
	}
	items, err := designRows[designFields](fields, "findings")
	if err != nil {
		return err
	}
	if (len(items) > 0) != (verdict != "READY") {
		return errors.New("give findings only and always for REVISE or NEEDS_DECISION")
	}
	return fields.numberItems(items, "findings", "S", "impact")
}

func (fields designFields) checkClosure(offer map[string]any, verdict string) error {
	open, err := fields.checkClosureWords(offer)
	if err != nil {
		return err
	}
	concerns, err := designRows[designFields](fields, "concerns")
	if err != nil {
		return err
	}
	_, asks := fields["asks_for"]
	switch verdict {
	case "READY":
		if open || len(concerns) > 0 || asks {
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
	if asks {
		if askErr := fields.requireText("asks_for"); askErr != nil {
			return askErr
		}
	}
	return fields.numberItems(concerns, "concerns", "C", "text")
}

// The schema checks membership. Require exactly one explained word for every
// offered ID, including when multiple passes have found similar concerns.
func (fields designFields) checkClosureWords(offer map[string]any) (bool, error) {
	words, err := designRows[designLedgerWord](fields, "ledger")
	if err != nil {
		return false, err
	}
	seen := make(map[string]bool, len(words))
	open := false
	for _, word := range words {
		if seen[word.ID] {
			return false, fmt.Errorf("duplicate ledger word for %s", word.ID)
		}
		seen[word.ID] = true
		if strings.TrimSpace(word.Note) == "" {
			return false, fmt.Errorf("ledger %s: note needs nonblank text", word.ID)
		}
		open = open || word.Word == "not_satisfied"
	}
	for _, raw := range offeredLedgerIDs(offer) {
		key, ok := raw.(string)
		if !ok {
			return false, errors.New("expected a ledger id string")
		}
		if !seen[key] {
			return false, fmt.Errorf("missing ledger word for %s", key)
		}
	}
	return open, nil
}

// Only a populated closure offer binds ledger IDs. The template has no
// enum and an offer with no IDs omits the ledger property entirely.
func offeredLedgerIDs(offer map[string]any) []any {
	ledger, present := schemaProperty(offer, "ledger")
	if !present {
		return nil
	}
	items, ok := ledger["items"].(map[string]any)
	if !ok {
		return nil
	}
	id, ok := schemaProperty(items, "id")
	if !ok {
		return nil
	}
	offered, ok := id[enumKey].([]any)
	if !ok {
		return nil
	}
	return offered
}

func (fields designFields) numberItems(items []designFields, key, prefix, impact string) error {
	for i, item := range items {
		if err := item.requireText("contract", impact, "evidence", "change"); err != nil {
			return fmt.Errorf("item %d: %w", i+1, err)
		}
		refs, err := designRows[designFields](item, "affects")
		if err != nil {
			return fmt.Errorf("item %d: %w", i+1, err)
		}
		for j, ref := range refs {
			if err = ref.requireText("contract", "row"); err != nil {
				return fmt.Errorf("item %d affects[%d]: %w", i+1, j, err)
			}
		}
		if idErr := item.set("id", fmt.Sprintf("%s%d", prefix, i+1)); idErr != nil {
			return idErr
		}
	}
	if len(items) == 0 {
		return nil
	}
	return fields.set(key, items)
}
