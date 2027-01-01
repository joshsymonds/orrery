// Package history recovers recorded execution and submissions for offline evaluation.
package history

import (
	"encoding/json/v2"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/joshsymonds/vada/internal/eval/bench"
)

const (
	discovery   = "discovery"
	engineering = "engineering"
	complete    = "complete"
)

// Pipeline matches corpus.Read for recorded cases. Standalone engineering
// briefs have no attempt of their own, even when derived from a correction.
func Pipeline(item bench.Case) string {
	if item.Input.Kind == discovery {
		return "five"
	}
	var notes struct {
		Cohort string `json:"cohort"`
	}
	if len(item.Gold.Runs) > 0 && json.Unmarshal([]byte(item.Gold.Notes), &notes) == nil {
		switch notes.Cohort {
		case "commission", "initial-correction", "subsequent-correction":
			return notes.Cohort
		}
	}
	return engineering
}

// Restore fills in execution status and observed usage on the matching trial
// from corpus.Read. Only a complete, recoverable Discovery response returns
// true. Engineering requires a separate Patch lookup in a trusted repository.
func Restore(item bench.Case, trial bench.Trial) (bench.Trial, bench.Response, bool) {
	if trial.Status == "ungraded" {
		trial.Status = execution(item.Gold.Runs)
	}
	if tokens := observed(item.Gold.Runs); tokens != nil {
		trial.ObservedTokens = tokens
	}
	if trial.Status != complete || item.Input.Kind != discovery {
		return trial, bench.Response{}, false
	}
	response, ok := submissions(item)
	return trial, response, ok
}

func execution(runs []bench.Record) string {
	if len(runs) == 0 {
		return "unavailable"
	}
	for _, run := range runs {
		switch run.Status {
		case "ready", "done":
		case "blocked", "timeout", "infrastructure":
			return run.Status
		default:
			return "unavailable"
		}
	}
	return complete
}

// The historical counter has no presence flag. As in the original report,
// only a positive total establishes observed usage.
func observed(runs []bench.Record) *int64 {
	var total int64
	for _, run := range runs {
		if run.Tokens < 0 || run.Tokens > math.MaxInt64-total {
			return nil
		}
		total += run.Tokens
	}
	if total == 0 {
		return nil
	}
	return &total
}

// Claims were submitted separately from the final summary. Ignore original
// IDs, ratings, proposed experiments and all later dispositions.
type answer struct {
	Status      string `json:"status"`
	Submissions []struct {
		Claim struct {
			Failure   string `json:"failure"`
			Anchor    string `json:"anchor"`
			Reproduce string `json:"reproduce"`
		} `json:"claim"`
	} `json:"submissions"`
}

func submissions(item bench.Case) (bench.Response, bool) {
	var response bench.Response
	seen := make(map[string]bool)
	for _, run := range item.Gold.Runs {
		if !slices.Contains(bench.Axes, run.Axis) || seen[run.Axis] || run.Revision != item.Input.Revision {
			return bench.Response{}, false
		}
		seen[run.Axis] = true
		var a answer
		if json.Unmarshal([]byte(run.Answer), &a) != nil || a.Submissions == nil || a.Status != run.Status {
			return bench.Response{}, false
		}
		for _, s := range a.Submissions {
			c := s.Claim
			if strings.TrimSpace(c.Failure) == "" || strings.TrimSpace(c.Anchor) == "" ||
				strings.TrimSpace(c.Reproduce) == "" {
				return bench.Response{}, false
			}
			response.Findings = append(response.Findings, bench.Finding{
				ID: fmt.Sprintf("r%d", len(response.Findings)+1), Axis: run.Axis, Basis: "candidate",
				Claim: c.Failure, Anchor: c.Anchor, Reproduce: c.Reproduce,
			})
		}
	}
	if len(seen) != len(bench.Axes) {
		return bench.Response{}, false
	}
	return response, true
}
