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
	"github.com/joshsymonds/vada/internal/eval/judge"
	"github.com/joshsymonds/vada/internal/eval/report"
	"github.com/joshsymonds/vada/internal/eval/score"
	"github.com/joshsymonds/vada/internal/eval/verify"
)

const complete = "complete"

type assessment struct {
	Grades   score.Grades
	JudgeUSD *float64
	Model    string
}

type packet struct {
	ID, Kind, Prompt string
	Response         bench.Response
}

func (s study) answer(i int) (campaign.Record, string, error) {
	rec, err := s.run.Read(i)
	if err != nil {
		return rec, "", fmt.Errorf("trial %d: %w", i+1, err)
	}
	b, err := json.Marshal(rec.Response)
	if err != nil {
		return rec, "", fmt.Errorf("encode response: %w", err)
	}
	id := sha256.New()
	fmt.Fprintf(id, "%s/%d/", s.run.Fingerprint, i)
	id.Write(b)
	return rec, fmt.Sprintf("%x", id.Sum(nil)), nil
}

func (s study) blind(out io.Writer) error {
	var packets []packet
	for i, p := range s.run.Plans {
		rec, id, err := s.answer(i)
		if err != nil {
			return err
		}
		if rec.Trial.Status != complete {
			continue
		}
		rec.Response.Summary = ""
		packets = append(packets, packet{id, rec.Trial.Kind, s.data.Cases[p.Index].Input.Prompt, rec.Response})
	}
	slices.SortFunc(packets, func(a, b packet) int { return strings.Compare(a.ID, b.ID) })
	for _, p := range packets {
		if err := writeLine(out, p); err != nil {
			return err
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
	selected := map[string]bool{}
	var trials []bench.Trial
	for i, p := range s.run.Plans {
		rec, id, err := s.answer(i)
		if err != nil {
			return err
		}
		item := s.data.Cases[p.Index]
		selected[item.ID] = true
		a, ok := grades[id]
		if ok && rec.Trial.Status != complete {
			return errors.New("cannot grade a failed trial")
		}
		delete(grades, id)
		if rec.Trial.Status == complete && (ok || o.verify && item.Gold.Oracle != nil) {
			if err = s.grade(ctx, item, &rec, a, o.verify); err != nil {
				return fmt.Errorf("grade trial %d: %w", i+1, err)
			}
		}
		rec.Trial.ObservedTokens = observed(rec.Workers)
		trials = append(trials, rec.Trial)
	}
	if len(grades) != 0 {
		return errors.New("grade IDs do not match this campaign")
	}
	if o.history {
		trials = append(trials, s.history(selected)...)
	}
	return errors.Join(report.Write(out, trials, baseline))
}

func (s study) grade(ctx context.Context, item bench.Case, rec *campaign.Record, a assessment, checkGates bool) error {
	if checkGates && item.Gold.Oracle != nil {
		if err := s.check(ctx, item, rec.Response.Patch, &a.Grades); err != nil {
			return err
		}
	}
	metrics, err := score.Score(item, rec.Response, a.Grades)
	if err != nil {
		return fmt.Errorf("score: %w", err)
	}
	rec.Trial.Metrics = metrics
	rec.Trial.JudgeUSD = a.JudgeUSD
	return nil
}

func (s study) judge(ctx context.Context, o options, out io.Writer, getenv func(string) string) error {
	if o.id == "" || o.model == "" || o.maxQuestions < 1 {
		return errors.New("judge requires --id, --model and --max-questions")
	}
	for i, p := range s.run.Plans {
		rec, id, err := s.answer(i)
		if err != nil {
			return err
		}
		if id != o.id {
			continue
		}
		item := s.data.Cases[p.Index]
		if item.Input.Kind != "discovery" || rec.Trial.Status != complete {
			return errors.New("judge requires completed Discovery")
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
		a := assessment{Model: o.model, JudgeUSD: result.JudgeUSD}
		a.Grades.Findings = map[string]score.Judgment{}
		for reportID, row := range result.Probabilities {
			a.Grades.Findings[reportID] = score.Judgment{Probabilities: row}
		}
		return errors.Join(matchErr, writeLine(out, map[string]assessment{id: a}))
	}
	return errors.New("unknown blind ID")
}

func (s study) history(selected map[string]bool) []bench.Trial {
	tokens := make(map[string]int64)
	for _, c := range s.data.Cases {
		for _, r := range c.Gold.Runs {
			tokens[c.ID] += r.Tokens
		}
	}
	var rows []bench.Trial
	for _, t := range s.data.History {
		if selected[t.CaseID] {
			if n := tokens[t.CaseID]; n > 0 {
				t.ObservedTokens = &n
			}
			rows = append(rows, t)
		}
	}
	return rows
}
func (s study) check(ctx context.Context, item bench.Case, patch string, g *score.Grades) error {
	result, err := verify.Check(ctx, item, s.cfg.Repos[item.Input.Repo], patch)
	if err != nil {
		return fmt.Errorf("verify patch: %w", err)
	}
	g.Behavior, g.Preservation = &result.Behavior, &result.Preservation
	return nil
}

func (o options) profile() (*report.Profile, error) {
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
		if w.Requests == 0 {
			return nil
		}
		tokens += w.InputTokens + w.OutputTokens + w.CacheReadTokens + w.CacheWriteTokens
	}
	return &tokens
}
