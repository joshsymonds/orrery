package eval

import (
	"context"
	"crypto/sha256"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/vada/internal/eval/bench"
	"github.com/joshsymonds/vada/internal/eval/campaign"
	"github.com/joshsymonds/vada/internal/eval/decisions"
	engineeringrubric "github.com/joshsymonds/vada/internal/eval/engineering"
	"github.com/joshsymonds/vada/internal/eval/judge"
	"github.com/joshsymonds/vada/internal/eval/pool"
	"github.com/joshsymonds/vada/internal/eval/report"
	"github.com/joshsymonds/vada/internal/eval/score"
)

const (
	complete       = "complete"
	engineering    = "engineering"
	discovery      = "discovery"
	infrastructure = "infrastructure"
)

type assessment struct {
	// EvidenceConcern is a private reviewer objection to the test or key.
	EvidenceConcern *string
	Grades          score.Grades
	Engineering     *engineeringrubric.Grades
	JudgeUSD        *float64
	Model           string
	QuestionVersion string
}

type packet struct {
	ID, Kind, Prompt string
	Response         bench.Response
}

func (s study) id(row pool.Row) (string, error) {
	t := row.Trial
	b, err := json.Marshal(
		[]any{s.run.Fingerprint, t.CaseID, t.Model, t.Harness, t.Effort, t.Pipeline, t.Route, t.Repeat, row.Response},
	)
	if err != nil {
		return "", fmt.Errorf("bind blind ID: %w", err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(b)), nil
}

func (s study) blind(ctx context.Context, out io.Writer, includeHistory, summaries bool) error {
	rows, err := s.rows(ctx, includeHistory)
	if err != nil {
		return err
	}
	var packets []packet
	for _, rec := range rows {
		if rec.Trial.Status != complete || rec.MissingAnswer {
			continue
		}
		id, idErr := s.id(rec)
		if idErr != nil {
			return idErr
		}
		rec.Response.Summary = ""
		if summaries {
			rec.Response.Summary = strings.Join(rec.Summaries, "\n\n")
		}
		packets = append(packets, packet{id, rec.Trial.Kind, rec.Case.Input.Prompt, rec.Response})
	}
	slices.SortFunc(packets, func(a, b packet) int { return strings.Compare(a.ID, b.ID) })
	for _, p := range packets {
		if writeErr := writeLine(out, p); writeErr != nil {
			return writeErr
		}
	}
	return nil
}

func writeLine(out io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("encode eval record: %w", err)
	}
	_, err = out.Write(append(b, '\n'))
	return errors.Join(err)
}

func (s study) compare(ctx context.Context, out io.Writer, o options) error {
	baseline, baseErr := o.profile()
	if baseErr != nil {
		return baseErr
	}
	var grades map[string]assessment
	if o.grades != "" {
		if err := readJSON(o.grades, &grades); err != nil {
			return err
		}
	}
	rows, err := s.rows(ctx, o.history)
	if err != nil {
		return err
	}
	trials := make([]bench.Trial, 0, len(rows))
	ids := make([]string, 0, len(rows))
	arms := make([]*score.Counterfactual, 0, len(rows))
	var f criteria
	for _, r := range rows {
		id, idErr := s.id(r)
		if idErr != nil {
			return idErr
		}
		a, ok := grades[id]
		delete(grades, id)
		t, scoreErr := s.assess(ctx, r, a, ok, o.verify, &f)
		if scoreErr != nil {
			return fmt.Errorf("grade %s: %w", id, scoreErr)
		}
		if t.Status != complete || r.MissingAnswer {
			id = ""
		}
		ids = append(ids, id)
		trials = append(trials, t)
		arms = append(arms, a.Grades.Counterfactual)
	}
	if len(grades) != 0 {
		return errors.New("grade IDs do not match this campaign")
	}
	if hold := comparisonHold(o, trials); hold != nil {
		return hold
	}
	if err = score.ScorePairs(trials, arms); err != nil {
		return fmt.Errorf("pair grades: %w", err)
	}
	if o.jsonl {
		return exportTrials(out, trials, ids)
	}
	return errors.Join(report.Write(out, trials, baseline))
}

func (s study) assess(
	ctx context.Context,
	r pool.Row,
	a assessment,
	graded, check bool,
	f *criteria,
) (bench.Trial, error) {
	t := r.Trial
	if t.Status != complete || r.MissingAnswer {
		if graded {
			return t, errors.New("cannot grade a failed or unavailable response")
		}
		return t, nil
	}
	if graded {
		if err := f.validate(t.CaseID, a); err != nil {
			return t, err
		}
	}
	if graded || check && r.Case.Gold.Oracle != nil {
		if t.Kind == discovery {
			r.Response.Summary = strings.Join(r.Summaries, "\n\n")
		}
		metrics, err := s.metrics(ctx, r.Case, r.Response, a, check)
		if err != nil {
			return t, err
		}
		t.Metrics = metrics
		t.JudgeUSD = a.JudgeUSD
	}
	if r.Rounds > 0 {
		if t.Metrics == nil {
			t.Metrics = map[string]float64{}
		}
		t.Metrics["first_round"] = 0
		if r.Rounds == 1 {
			t.Metrics["first_round"] = 1
		}
	}
	return t, nil
}

func (s study) judge(ctx context.Context, o options, out io.Writer, getenv func(string) string) error {
	if o.id == "" || o.model == "" || o.maxQuestions < 1 {
		return errors.New("judge requires --id, --model and --max-questions")
	}
	rows, err := s.rows(ctx, o.history)
	if err != nil {
		return err
	}
	for _, rec := range rows {
		id, idErr := s.id(rec)
		if idErr != nil {
			return idErr
		}
		if id != o.id {
			continue
		}
		return s.match(ctx, o, rec, out, getenv)
	}
	return errors.New("unknown blind ID")
}

func (s study) match(ctx context.Context, o options, rec pool.Row, out io.Writer, getenv func(string) string) error {
	id := o.id
	item := rec.Case
	if item.Input.Kind != discovery || rec.Trial.Status != complete || rec.MissingAnswer {
		return errors.New("judge requires completed Discovery")
	}
	var frozen map[string]assessment
	if o.grades != "" {
		if err := readJSON(o.grades, &frozen); err != nil {
			return err
		}
		if _, ok := frozen[id]; !ok {
			return errors.New("no grading key for this blind ID")
		}
	}
	a := frozen[id]
	frozenJudge := criteria{model: o.model}
	if err := frozenJudge.validateJudge(a); err != nil {
		return err
	}
	item, err := canonical(item, a.Grades.Aliases)
	if err != nil {
		return err
	}
	if n := len(rec.Response.Findings); n > 0 && len(item.Gold.Evidence) > o.maxQuestions/n {
		return errors.New("judge exceeds question limit")
	}
	const limit = time.Minute
	client, clientErr := decisions.NewClient(getenv("OPENROUTER_API_KEY"), limit)
	if clientErr != nil {
		return fmt.Errorf("judge: %w", clientErr)
	}
	result, matchErr := judge.Match(ctx, client, o.model, item, rec.Response)
	a.Model, a.JudgeUSD, a.QuestionVersion = o.model, result.JudgeUSD, judge.SameIssueVersion
	if a.Grades.Findings == nil {
		a.Grades.Findings = map[string]score.Judgment{}
	}
	for reportID, row := range result.Probabilities {
		judgment := a.Grades.Findings[reportID]
		judgment.Probabilities = row
		a.Grades.Findings[reportID] = judgment
	}
	return errors.Join(matchErr, writeLine(out, map[string]assessment{id: a}))
}

func (o options) profile() (*report.Profile, error) {
	if o.jsonl && o.baseline != "" {
		return nil, errors.New("--baseline requires a table, omit --jsonl")
	}

	if o.baseline == "" {
		return nil, nil //nolint:nilnil // report.Write takes nil to omit baseline comparisons.
	}
	var b report.Profile
	if err := readJSON(o.baseline, &b); err != nil {
		return nil, err
	}
	return &b, nil
}

// A missing worker makes the group total unknown even when its siblings reported usage.
func observed(workers []campaign.Worker) *int64 {
	var tokens int64
	for _, w := range workers {
		if w.Requests == 0 || w.TokensMissing {
			return nil
		}
		tokens += w.InputTokens + w.OutputTokens + w.CacheReadTokens + w.CacheWriteTokens
	}
	return &tokens
}

func exportTrials(out io.Writer, trials []bench.Trial, ids []string) error {
	if err := report.Validate(trials); err != nil {
		return fmt.Errorf("validate export: %w", err)
	}
	for i, t := range trials {
		record := struct {
			bench.Trial
			BlindID string
		}{t, ids[i]}
		if writeErr := writeLine(out, record); writeErr != nil {
			return writeErr
		}
	}
	return nil
}

// A bare JSONL export remains available for accounting and investigation.
// Withhold the entire comparison rather than dropping unsuccessful cells.
func comparisonHold(o options, trials []bench.Trial) error {
	if o.jsonl && o.grades == "" && !o.verify {
		return nil
	}
	for _, trial := range trials {
		if trial.Status == "harness_failure" || trial.Status == infrastructure {
			return fmt.Errorf(
				"comparison held: %s in case %s; inspect the retained worker records",
				trial.Status,
				trial.CaseID,
			)
		}
		if available, checked := trial.Metrics["verification_available"]; checked && available == 0 {
			return fmt.Errorf("comparison held: verifier unavailable for case %s", trial.CaseID)
		}
	}
	return nil
}
