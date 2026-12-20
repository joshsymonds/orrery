package stepmcp

import (
	"encoding/json"
	"fmt"

	"google.golang.org/protobuf/encoding/protojson"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// Read the agreement, never a Change's partial specification. An owner body
// can be absent before Begin.
func blueprintAgreement(body string) (*enginev1.EpicContract, error) {
	var agreement enginev1.EpicContract
	if body != "" {
		if err := protojson.Unmarshal([]byte(body), &agreement); err != nil {
			return nil, fmt.Errorf("read Blueprint agreement: %w", err)
		}
	}
	return &agreement, nil
}

func blueprintSummary(body string) string {
	agreement, err := blueprintAgreement(body)
	if err != nil {
		// A write acknowledgement must still show the committed version.
		return " Blueprint summary unavailable."
	}
	if len(agreement.GetBlueprints()) == 0 {
		return ""
	}
	defined, open := 0, 0
	for _, bp := range agreement.GetBlueprints() {
		for _, scenario := range bp.GetScenarios() {
			if scenario.GetOpen() != "" {
				open++
			} else {
				defined++
			}
		}
	}
	return fmt.Sprintf(" %d Blueprints (%d defined, %d open scenarios).", len(agreement.GetBlueprints()), defined, open)
}

func appendBlueprintIndex(lines []string, part, body string) []string {
	agreement, err := blueprintAgreement(body)
	if err != nil {
		return append(lines, part+" index unavailable")
	}
	for _, bp := range agreement.GetBlueprints() {
		fields := []string{part, bp.GetId(), fmt.Sprintf("r%d", bp.GetRevision())}
		lines = append(lines, itemLine(fields, bp.GetTitle()))
	}
	return lines
}

type blueprintDetail struct {
	Version    int64              `json:"version"`
	Repository string             `json:"repository,omitempty"`
	Blueprint  json.RawMessage    `json:"blueprint"`
	Progress   []scenarioProgress `json:"progress,omitempty"`
}

type scenarioProgress struct {
	ID            string                `json:"id"`
	Definition    string                `json:"definition"`
	OwnerObserved *bool                 `json:"ownerObserved,omitempty"`
	Verification  []requirementProgress `json:"verification,omitempty"`
}

type requirementProgress struct {
	Requirement string `json:"requirement"`
	Applicable  int    `json:"applicable"`
	Historical  int    `json:"historical"`
	Verdict     string `json:"verdict,omitempty"`
}

func (a planGetArgs) blueprint(record *v1.DeliveryRecord, paged pageArgs) (string, error) {
	body, version := record.GetBody(), record.GetVersion()
	if a.Part == planOwnerBlueprintPart {
		body, version = record.GetOwnerBody(), record.GetOwnerVersion()
	}
	agreement, err := blueprintAgreement(body)
	if err != nil {
		return "", err
	}
	for _, bp := range agreement.GetBlueprints() {
		if bp.GetId() != a.Key {
			continue
		}
		raw, encodeErr := protojson.Marshal(bp)
		if encodeErr != nil {
			return "", fmt.Errorf("encode Blueprint: %w", encodeErr)
		}
		detail := blueprintDetail{Version: version, Repository: agreement.GetRepository(), Blueprint: raw}
		// Proof belongs to the selected agreement, not a different owner baseline.
		if a.Part == planBlueprintPart {
			detail.Progress = blueprintProgress(bp, record)
		}
		text, marshalErr := json.Marshal(detail)
		if marshalErr != nil {
			return "", fmt.Errorf("encode Blueprint detail: %w", marshalErr)
		}
		return pageText(a.Part, string(text), paged), nil
	}
	return "", fmt.Errorf("no %s %q for %s version %d; read part index", a.Part, a.Key, record.GetContract(), version)
}

// Expose each recorded verdict independently. Applicable evidence can also
// establish a failure, and a settled definition says nothing about delivery.
func blueprintProgress(bp *enginev1.DesignBlueprint, record *v1.DeliveryRecord) []scenarioProgress {
	requirements := record.GetRequirements()
	observed := store.OwnerObservedDelivery(record)
	byID := make(map[string]requirementProgress, len(requirements))
	for _, req := range requirements {
		row := requirementProgress{Requirement: req.GetId(), Verdict: req.GetVerdict().GetVerdict()}
		for _, proof := range req.GetEvidence() {
			if proof.GetApplicable() {
				row.Applicable++
			} else {
				row.Historical++
			}
		}
		byID[row.Requirement] = row
	}
	progress := make([]scenarioProgress, 0, len(bp.GetScenarios()))
	for _, scenario := range bp.GetScenarios() {
		if scenario.GetOpen() != "" {
			progress = append(progress, scenarioProgress{ID: scenario.GetId(), Definition: "open"})
			continue
		}
		item := scenarioProgress{ID: scenario.GetId(), Definition: "defined"}
		if scenario.GetOwnerJudgment() {
			item.OwnerObserved = &observed
		}
		for _, id := range scenario.GetRequirements() {
			if row, ok := byID[id]; ok {
				item.Verification = append(item.Verification, row)
			}
		}
		progress = append(progress, item)
	}
	return progress
}
