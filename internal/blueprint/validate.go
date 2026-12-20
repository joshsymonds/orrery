package blueprint

import (
	"fmt"
	"io/fs"
	"regexp"
	"strings"
	"unicode"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

var (
	requirementID = regexp.MustCompile(`^R[1-9][0-9]*$`)
	commitID      = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)
)

// Validate checks the demonstrations and their mapping to the agreement without accessing a repository.
// A Requirement can stand alone or be demonstrated by several scenarios. Open areas make no claims.
func Validate(contract *v1.EpicContract) error {
	if len(contract.GetBlueprints()) == 0 {
		return nil
	}
	requirements := make(map[string]bool)
	for i, r := range contract.GetRequirements() {
		id := r.GetId()
		if !requirementID.MatchString(id) || requirements[id] {
			return fmt.Errorf("requirements[%d].id: want a unique R<n>, got %q", i, id)
		}
		requirements[id] = true
	}
	seen := make(map[string]bool)
	for i, b := range contract.GetBlueprints() {
		if err := uniqueID(b.GetId(), seen); err != nil {
			return fmt.Errorf("blueprints[%d].id: %w", i, err)
		}
		if err := validateBlueprint(b, requirements); err != nil {
			return fmt.Errorf("blueprints[%d].%w", i, err)
		}
	}
	return nil
}

func uniqueID(id string, seen map[string]bool) error {
	if id == "" || strings.TrimSpace(id) != id || strings.ContainsFunc(id, unicode.IsControl) {
		return fmt.Errorf("want a nonblank id without padding or control characters, got %q", id)
	}
	if seen[id] {
		return fmt.Errorf("duplicate %q", id)
	}
	seen[id] = true
	return nil
}

func validateBlueprint(b *v1.DesignBlueprint, requirements map[string]bool) error {
	switch {
	case b.GetRevision() == 0:
		return fmt.Errorf("revision: want a positive revision")
	case strings.TrimSpace(b.GetTitle()) == "":
		return fmt.Errorf("title: missing")
	case len(b.GetReferences()) == 0:
		return fmt.Errorf("references: name at least one committed file")
	case len(b.GetScenarios()) == 0:
		return fmt.Errorf("scenarios: describe what to try or what remains open")
	}
	for i, source := range b.GetReferences() {
		if !safePath(source.GetPath()) {
			return fmt.Errorf("references[%d].path: want a clean repository-relative path, got %q", i, source.GetPath())
		}
		if !commitID.MatchString(source.GetCommit()) {
			return fmt.Errorf("references[%d].commit: want a full lowercase Git commit hash", i)
		}
	}
	seen := make(map[string]bool)
	for i, scenario := range b.GetScenarios() {
		if err := uniqueID(scenario.GetId(), seen); err != nil {
			return fmt.Errorf("scenarios[%d].id: %w", i, err)
		}
		if err := validateScenario(scenario, requirements); err != nil {
			return fmt.Errorf("scenarios[%d].%w", i, err)
		}
	}
	return nil
}

func safePath(name string) bool {
	if !fs.ValidPath(name) || name == "." || strings.TrimSpace(name) == "" ||
		strings.ContainsAny(name, `\:`) || strings.ContainsFunc(name, unicode.IsControl) {
		return false
	}
	for part := range strings.SplitSeq(name, "/") {
		if strings.EqualFold(part, ".git") {
			return false
		}
	}
	return true
}

func validateScenario(s *v1.BlueprintScenario, requirements map[string]bool) error {
	if s.GetOpen() != "" {
		if strings.TrimSpace(s.GetOpen()) == "" || s.GetStimulus() != "" || s.GetExpected() != "" ||
			s.GetSimulated() != "" || s.GetOwnerJudgment() || len(s.GetRequirements()) != 0 {
			return fmt.Errorf("open: describe the uncertainty alone, without a demonstration or Requirements")
		}
		return nil
	}
	switch {
	case strings.TrimSpace(s.GetStimulus()) == "":
		return fmt.Errorf("stimulus: describe what to try")
	case strings.TrimSpace(s.GetExpected()) == "":
		return fmt.Errorf("expected: describe what must happen")
	case len(s.GetRequirements()) == 0:
		return fmt.Errorf("requirements: map the result to at least one Requirement")
	}
	seen := make(map[string]bool)
	for i, id := range s.GetRequirements() {
		if !requirements[id] {
			return fmt.Errorf("requirements[%d]: unknown Requirement %q", i, id)
		}
		if seen[id] {
			return fmt.Errorf("requirements[%d]: duplicate %q", i, id)
		}
		seen[id] = true
	}
	return nil
}
