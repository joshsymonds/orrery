// Package pool assembles Discovery packets for Candidate-level evaluation.
package pool

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/joshsymonds/vada/internal/eval/bench"
)

// Row pairs one trial and its response with the private scoring case.
type Row struct {
	Case          bench.Case
	Trial         bench.Trial
	Response      bench.Response
	MissingAnswer bool
	Rounds        int
	Summaries     []string // Private worker text for optional manual restraint grading.
}

func (r Row) matchesTrial() bool {
	c, t := r.Case, r.Trial
	return t.Kind == c.Input.Kind && t.CaseID == c.ID && t.Cluster == c.Cluster && t.Split == c.Split
}

type candidate struct {
	repo, revision, cluster, split string
}

func subject(c bench.Case) candidate {
	return candidate{c.Input.Repo, c.Input.Revision, c.Cluster, c.Split}
}

func (c candidate) id() string {
	// Corpus identities exclude control characters, so NUL separates fields unambiguously.
	hash := sha256.Sum256([]byte(c.repo + "\x00" + c.revision + "\x00" + c.cluster))
	return fmt.Sprintf("candidate-%x", hash)
}

type run struct {
	candidate
	model, effort, harness, route, pipeline string
	repeat                                  int
}

type selection struct {
	indices  []int
	seen     map[string]bool
	expected int
}

// Group replaces each full Discovery selection with a single row at its
// first packet's position. Supply ungraded rows in run order and the full
// validated corpus to establish sibling membership. Incomplete selections
// retain their individual rows with "-packet" appended to the pipeline.
// Engineering rows pass through unchanged.
func Group(rows []Row, corpus []bench.Case) ([]Row, error) {
	groups, err := selections(rows, corpus)
	if err != nil {
		return nil, err
	}
	out := make([]Row, 0, len(rows))
	for i, row := range rows {
		g := groups[i]
		switch {
		case g == nil:
			// Engineering.
		case len(g.indices) < g.expected:
			row.Trial.Pipeline += "-packet"
		case i != g.indices[0]:
			continue
		default:
			row, err = combine(rows, g.indices)
			if err != nil {
				return nil, fmt.Errorf("pool starting at row %d: %w", i+1, err)
			}
		}
		out = append(out, row)
	}
	return out, nil
}

func selections(rows []Row, corpus []bench.Case) ([]*selection, error) {
	packets := make(map[string]candidate)
	counts := make(map[candidate]int)
	for _, c := range corpus {
		if c.Input.Kind != "discovery" {
			continue
		}
		if _, ok := packets[c.ID]; ok {
			return nil, errors.New("duplicate Discovery case in corpus")
		}
		key := subject(c)
		packets[c.ID] = key
		counts[key]++
	}

	groups := make(map[run]*selection)
	byRow := make([]*selection, len(rows))
	for i, row := range rows {
		c, t := row.Case, row.Trial
		if !row.matchesTrial() {
			return nil, fmt.Errorf("row %d has inconsistent case and trial identities", i+1)
		}
		if c.Input.Kind == "engineering" {
			continue
		}
		key, ok := packets[c.ID]
		if !ok || key != subject(c) || c.Input.Kind != "discovery" {
			return nil, fmt.Errorf("row %d does not match a Discovery packet", i+1)
		}
		if priority(t.Status) < 0 {
			return nil, fmt.Errorf("row %d has unknown status", i+1)
		}
		k := run{key, t.Model, t.Effort, t.Harness, t.Route, t.Pipeline, t.Repeat}
		g := groups[k]
		if g == nil {
			g = &selection{expected: counts[key], seen: make(map[string]bool)}
			groups[k] = g
		}
		if g.seen[c.ID] {
			return nil, fmt.Errorf("row %d repeats a Discovery trial", i+1)
		}
		g.seen[c.ID] = true
		g.indices = append(g.indices, i)
		byRow[i] = g
	}
	return byRow, nil
}

func combine(rows []Row, indices []int) (Row, error) {
	first := rows[indices[0]]
	c := first.Case
	c.ID = subject(c).id()
	c.Input.Specialists = nil
	c.Gold = bench.Gold{}
	trial := first.Trial
	trial.CaseID, trial.Metrics, trial.WallMS = c.ID, nil, 0
	trial.RoutedUSD, trial.ListUSD, trial.JudgeUSD = new(float64), new(float64), new(float64)
	trial.ObservedTokens = new(int64)

	var response bench.Response
	var summaries []string
	var missing bool
	rounds := 0
	prompts := make([]string, 0, len(indices))
	known := make(map[string]bench.Finding)
	for _, i := range indices {
		row := rows[i]
		missing = missing || row.MissingAnswer
		rounds = max(rounds, row.Rounds)
		summaries = append(summaries, row.Summaries...)
		if err := accumulate(&trial, row.Trial); err != nil {
			return Row{}, err
		}
		prompts = append(prompts, row.Case.Input.Prompt)
		// The corpus stores each canonical root on its owning packet.
		// A linked_elsewhere packet still contributes every submitted report.
		for _, f := range row.Case.Gold.Evidence {
			if prior, ok := known[f.ID]; ok {
				if prior != f {
					return Row{}, errors.New("conflicting evidence for one canonical ID")
				}
				continue
			}
			known[f.ID] = f
			c.Gold.Evidence = append(c.Gold.Evidence, f)
		}
		for _, f := range row.Response.Findings {
			f.ID = fmt.Sprintf("r%d", len(response.Findings)+1)
			response.Findings = append(response.Findings, f)
		}
	}
	if trial.Route == "historical" && trial.Harness == "recorded" {
		trial.WallMS = elapsed(rows, indices)
	}
	c.Input.Prompt = strings.Join(prompts, "\n\n")
	return Row{
		Case:          c,
		Trial:         trial,
		Response:      response,
		MissingAnswer: missing,
		Rounds:        rounds,
		Summaries:     summaries,
	}, nil
}

// Keep campaign failure precedence and retain unavailable or ungraded history.
func priority(status string) int {
	return slices.Index(
		[]string{"complete", "ungraded", "blocked", "timeout", "harness_failure", "infrastructure", "unavailable"},
		status,
	)
}

func accumulate(total *bench.Trial, packet bench.Trial) error {
	if priority(packet.Status) > priority(total.Status) {
		total.Status = packet.Status
	}
	// Trials run serially. Worker overlap is already accounted for within each packet.
	if packet.WallMS < 0 || packet.WallMS > math.MaxInt64-total.WallMS {
		return errors.New("invalid total wall time")
	}
	total.WallMS += packet.WallMS
	total.RoutedUSD = addCost(total.RoutedUSD, packet.RoutedUSD)
	total.ListUSD = addCost(total.ListUSD, packet.ListUSD)
	total.JudgeUSD = addCost(total.JudgeUSD, packet.JudgeUSD)
	n := packet.ObservedTokens
	if total.ObservedTokens == nil || n == nil || *n < 0 || *n > math.MaxInt64-*total.ObservedTokens {
		total.ObservedTokens = nil
	} else {
		*total.ObservedTokens += *n
	}
	return nil
}

func addCost(total, cost *float64) *float64 {
	if total == nil || cost == nil || *cost < 0 || math.IsNaN(*cost) || math.IsInf(*total+*cost, 1) {
		return nil
	}
	*total += *cost
	return total
}

// Historical packets can overlap. Use the original interval, including waits.
func elapsed(rows []Row, indices []int) int64 {
	var first, last int64
	for _, i := range indices {
		runs := rows[i].Case.Gold.Runs
		if len(runs) == 0 {
			return 0
		}
		for _, r := range runs {
			if first == 0 || r.StartMS < first {
				first = r.StartMS
			}
			last = max(last, r.EndMS)
		}
	}
	return last - first
}
