package score

import (
	"errors"
	"slices"
	"strings"

	"github.com/joshsymonds/vada/internal/eval/bench"
)

func axis(name string) (string, error) {
	name = strings.ReplaceAll(strings.ToLower(strings.TrimSpace(name)), "-", "_")
	switch name {
	case "specified_controls", "protective_controls", "specified_protective_controls":
		return "controls", nil
	case "test_parsimony":
		return "parsimony", nil
	}
	if !slices.Contains(bench.Axes, name) {
		return "", errors.New("unknown axis")
	}
	return name, nil
}

type key struct {
	known    map[string]string // canonical evidence ID -> actual axis
	closure  map[string]bool
	aliases  map[string]string
	reserved map[string]bool // includes unconfirmed records
}

func makeKey(evidence []bench.Finding, grades Grades) (key, error) {
	index := key{
		known: make(map[string]string), closure: make(map[string]bool),
		aliases: grades.Aliases, reserved: make(map[string]bool),
	}
	for _, finding := range evidence {
		if err := index.addEvidence(finding); err != nil {
			return key{}, err
		}
	}
	for alias, target := range index.aliases {
		if strings.TrimSpace(alias) == "" || index.known[target] == "" {
			return key{}, errors.New("alias must point directly to known evidence")
		}
		index.reserved[alias] = true
	}
	if grades.Clean && len(index.known) != 0 {
		return key{}, errors.New("clean control has known issues")
	}
	if t := grades.Thresholds; t != nil && !(0 < t.Reject && t.Reject < t.Accept && t.Accept <= 1) {
		return key{}, errors.New("invalid calibration thresholds")
	}
	return index, nil
}

func (k key) addEvidence(finding bench.Finding) error {
	id := finding.ID
	if strings.TrimSpace(id) == "" || k.reserved[id] {
		return errors.New("missing or repeated evidence ID")
	}
	k.reserved[id] = true
	switch finding.Basis {
	case "closure", "verified":
		if _, alias := k.aliases[id]; alias {
			return nil // Only the canonical record supplies the axis.
		}
		name, err := axis(finding.Axis)
		if err != nil {
			return err
		}
		k.known[id] = name
		k.closure[id] = finding.Basis == "closure"
	case "candidate":
		// A historical proposal alone is not a recall opportunity.
	default:
		return errors.New("unknown evidence basis")
	}
	return nil
}

func (k key) canonical(id string) string {
	if target, ok := k.aliases[id]; ok {
		return target
	}
	return id
}

func (k key) resolve(judgment Judgment, thresholds *Thresholds) (Verdict, error) {
	// Validate all supplied comparisons even when a verdict overrides them.
	match, err := k.compare(judgment.Probabilities, thresholds)
	if err != nil {
		return Verdict{}, err
	}
	if judgment.Manual != nil {
		return k.validate(*judgment.Manual)
	}
	if judgment.Astra != nil {
		return k.validate(*judgment.Astra)
	}
	if judgment.Supported == nil || !*judgment.Supported || match == "" {
		return Verdict{Outcome: outcomeUnresolved}, nil
	}
	return Verdict{Outcome: outcomeMatch, ID: match, Axis: k.known[match]}, nil
}

// compare returns a target only for a single confident match with confident
// rejection of every alternative. It cannot establish support for the claim.
func (k key) compare(probabilities map[string]*float64, thresholds *Thresholds) (string, error) {
	if len(probabilities) > 0 && thresholds == nil {
		return "", errors.New("probabilities require calibration thresholds")
	}
	seen := make(map[string]bool)
	var match string
	ambiguous := false
	for id, probability := range probabilities {
		id = k.canonical(id)
		if k.known[id] == "" || seen[id] {
			return "", errors.New("unknown or repeated comparison target")
		}
		seen[id] = true
		switch {
		case probability == nil:
			ambiguous = true
		case !inRange(*probability):
			return "", errors.New("invalid probability")
		case *probability >= thresholds.Accept && match == "":
			match = id
		case *probability > thresholds.Reject:
			ambiguous = true
		}
	}
	if ambiguous || len(seen) != len(k.known) {
		return "", nil
	}
	return match, nil
}

func (k key) validate(verdict Verdict) (Verdict, error) {
	switch verdict.Outcome {
	case outcomeMatch:
		verdict.ID = k.canonical(verdict.ID)
		if verdict.Axis != "" || k.known[verdict.ID] == "" {
			return Verdict{}, errors.New("match requires known evidence ID only")
		}
		verdict.Axis = k.known[verdict.ID]
	case outcomeNovel, outcomeInvalid:
		if strings.TrimSpace(verdict.ID) == "" || k.reserved[verdict.ID] {
			return Verdict{}, errors.New("unmatched issue requires a fresh canonical ID")
		}
		a, err := axis(verdict.Axis)
		if err != nil {
			return Verdict{}, err
		}
		verdict.Axis = a
	case outcomeUnresolved:
		if verdict.ID != "" || verdict.Axis != "" {
			return Verdict{}, errors.New("unresolved verdict cannot identify an issue")
		}
	default:
		return Verdict{}, errors.New("unknown verdict")
	}
	return verdict, nil
}
