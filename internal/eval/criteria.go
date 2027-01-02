package eval

import (
	"context"
	"errors"
	"fmt"
	"maps"

	"github.com/joshsymonds/vada/internal/eval/bench"
	engineeringrubric "github.com/joshsymonds/vada/internal/eval/engineering"
	"github.com/joshsymonds/vada/internal/eval/judge"
	"github.com/joshsymonds/vada/internal/eval/score"
	"github.com/joshsymonds/vada/internal/eval/verify"
)

type criteria struct {
	model           string
	questionVersion *string
	thresholds      *score.Thresholds
	keys            map[string]score.Grades
}

func (f *criteria) validate(id string, a assessment) error {
	g := a.Grades
	if f.keys == nil {
		f.keys = make(map[string]score.Grades)
	}
	if prev, ok := f.keys[id]; ok &&
		(prev.Clean != g.Clean || prev.Restraint != g.Restraint || !maps.Equal(prev.Aliases, g.Aliases) || !sameArm(prev.Counterfactual, g.Counterfactual)) {
		return errors.New("inconsistent case controls or aliases across trial grades")
	}
	f.keys[id] = g
	return f.validateJudge(a)
}

func (f *criteria) validateJudge(a assessment) error {
	if a.EvidenceConcern != nil {
		return errors.New("comparison held: review the private evidence concern before judging")
	}
	g := a.Grades
	if a.QuestionVersion != "" && (a.QuestionVersion != judge.SameIssueVersion || a.Model == "") {
		return errors.New("expected campaign question version and pinned judge")
	}
	if a.Model != "" || a.hasProbabilities() {
		if f.questionVersion != nil && *f.questionVersion != a.QuestionVersion {
			return errors.New("inconsistent judge question versions")
		}
		f.questionVersion = &a.QuestionVersion
	}
	if a.Model != "" {
		if f.model != "" && f.model != a.Model {
			return errors.New("inconsistent judge models")
		}
		f.model = a.Model
	}
	if g.Thresholds != nil {
		if f.thresholds != nil && *f.thresholds != *g.Thresholds {
			return errors.New("inconsistent calibration thresholds")
		}
		f.thresholds = g.Thresholds
	}
	return nil
}

func (s study) metrics(
	ctx context.Context,
	item bench.Case,
	answer bench.Response,
	a assessment,
	check bool,
) (map[string]float64, error) {
	var extra map[string]float64
	if a.Engineering != nil {
		if item.Input.Kind != engineering {
			return nil, errors.New("engineering evidence on a discovery answer")
		}
		var err error
		extra, err = engineeringrubric.Score(*a.Engineering)
		if err != nil {
			return nil, fmt.Errorf("engineering evidence: %w", err)
		}
	}
	available := 0.0
	doCheck := check && item.Gold.Oracle != nil
	if doCheck {
		a.Grades.Behavior, a.Grades.Preservation = nil, nil
		result, checkErr := verify.Check(ctx, item, s.cfg.Repos[item.Input.Repo], answer.Patch)
		if ctx.Err() != nil {
			return nil, fmt.Errorf("verification interrupted: %w", ctx.Err())
		}
		if checkErr == nil {
			available = 1
			a.Grades.Behavior, a.Grades.Preservation = &result.Behavior, &result.Preservation
		}
	}
	metrics, err := score.Score(item, answer, a.Grades)
	if err != nil {
		return nil, fmt.Errorf("score: %w", err)
	}
	for key, value := range extra {
		if _, exists := metrics[key]; exists {
			return nil, fmt.Errorf("duplicate grade %s", key)
		}
		metrics[key] = value
	}
	if doCheck {
		metrics["verification_available"] = available
	}
	return metrics, nil
}

// Validate the frozen scoring key before spending on any comparison.
func canonical(item bench.Case, aliases map[string]string) (bench.Case, error) {
	if _, err := score.Score(item, bench.Response{}, score.Grades{Aliases: aliases}); err != nil {
		return bench.Case{}, fmt.Errorf("invalid evidence key: %w", err)
	}
	var refs []bench.Finding
	for _, f := range item.Gold.Evidence {
		if _, alias := aliases[f.ID]; !alias && f.Basis != "candidate" {
			refs = append(refs, f)
		}
	}
	item.Gold.Evidence = refs
	return item, nil
}

func sameArm(a, b *score.Counterfactual) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Family == b.Family && a.Arm == b.Arm
}

func (a assessment) hasProbabilities() bool {
	for _, finding := range a.Grades.Findings {
		if len(finding.Probabilities) > 0 {
			return true
		}
	}
	return false
}
