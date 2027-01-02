// Package report compares offline Vada trials without ranking profiles.
package report

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"slices"
	"strings"
	"unicode"

	"github.com/joshsymonds/vada/internal/eval/bench"
	"github.com/joshsymonds/vada/internal/eval/score"
)

const (
	maxLineBytes = 1 << 20
	complete     = "complete"
	wallMS       = "WallMS"
)

// Profile identifies one execution configuration, including the resolved route.
type Profile struct {
	Model, Effort, Harness, Route, Pipeline string
}

func profile(t bench.Trial) Profile {
	return Profile{t.Model, t.Effort, t.Harness, t.Route, t.Pipeline}
}

// Read decodes one JSONL stream. Write checks identities across all streams.
func Read(r io.Reader) ([]bench.Trial, error) {
	var trials []bench.Trial
	scanner := bufio.NewScanner(r)
	scanner.Buffer(nil, maxLineBytes)
	line := 0
	for scanner.Scan() {
		line++
		if len(bytes.TrimSpace(scanner.Bytes())) == 0 {
			continue
		}
		// Unmarshalling a JSON null into float64 would silently score it zero.
		var record struct {
			bench.Trial
			Metrics map[string]*float64
		}
		//nolint:musttag // The shared bench.Trial protocol uses exported Go field names verbatim.
		if err := json.Unmarshal(scanner.Bytes(), &record); err != nil {
			return nil, fmt.Errorf("line %d: %w", line, err)
		}
		entry := record.Trial
		entry.Metrics = make(map[string]float64, len(record.Metrics))
		for k, v := range record.Metrics {
			if v != nil {
				entry.Metrics[k] = *v
			}
		}
		if err := validate(entry); err != nil {
			return nil, fmt.Errorf("line %d: %w", line, err)
		}
		trials = append(trials, entry)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("line %d: %w", line+1, err)
	}
	return trials, nil
}

func countMetrics() []string {
	return []string{"false_positives", "omissions", "duplicates", "novel", "unresolved"}
}

func isCount(name string) bool {
	switch name {
	case "obligation_yes", "obligation_no", "obligation_unknown", "obligation_na":
		return true
	default:
		return slices.Contains(countMetrics(), name) || score.IsReviewCount(name)
	}
}

func failureStatuses() []string {
	return []string{"blocked", "timeout", "harness_failure", "infrastructure", "ungraded", "unavailable"}
}

func resourceMetrics() []string {
	return []string{wallMS, "RoutedUSD", "ListUSD", "JudgeUSD", "ObservedTokens"}
}

func validateIdentity(entry bench.Trial) error {
	if entry.CaseID == "" || entry.Split == "" || entry.Model == "" || entry.Pipeline == "" {
		return fmt.Errorf("missing CaseID, Split, Model or Pipeline")
	}
	for _, field := range []string{entry.Split, entry.Model, entry.Effort, entry.Harness, entry.Route, entry.Pipeline} {
		if strings.IndexFunc(field, unicode.IsControl) >= 0 {
			return fmt.Errorf("control character in split or profile")
		}
	}
	if entry.Kind != "engineering" && entry.Kind != "discovery" {
		return fmt.Errorf("invalid Kind %q", entry.Kind)
	}
	if entry.Status != complete && !slices.Contains(failureStatuses(), entry.Status) {
		return fmt.Errorf("invalid Status %q", entry.Status)
	}
	return nil
}

func validate(entry bench.Trial) error {
	if err := validateIdentity(entry); err != nil {
		return err
	}
	if entry.ObservedTokens != nil && *entry.ObservedTokens < 0 {
		return fmt.Errorf("negative token count")
	}
	if entry.Repeat < 0 || entry.WallMS < 0 {
		return fmt.Errorf("negative Repeat or WallMS")
	}
	for _, cost := range []*float64{entry.RoutedUSD, entry.ListUSD, entry.JudgeUSD} {
		if cost != nil && (*cost < 0 || math.IsInf(*cost, 0) || math.IsNaN(*cost)) {
			return fmt.Errorf("invalid cost")
		}
	}
	for name, score := range entry.Metrics {
		if err := validateMetric(name, score); err != nil {
			return err
		}
	}
	return nil
}

func validateMetric(name string, score float64) error {
	if name == "" || name == complete || slices.Contains(resourceMetrics(), name) ||
		strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return fmt.Errorf("invalid metric name %q", name)
	}
	if isCount(name) {
		if score < 0 || math.Trunc(score) != score || math.IsInf(score, 0) {
			return fmt.Errorf("invalid count %q", name)
		}
	} else if score < 0 || score > 1 || math.IsNaN(score) {
		return fmt.Errorf("invalid rate %q", name)
	}
	return nil
}

type row struct {
	Profile
	trials []bench.Trial
	status map[string]int
}

type section struct {
	split, kind string
	rows        []row
	baseline    int // one-based row number, zero if absent
}

func compare(left, right bench.Trial) int {
	return cmp.Or(
		cmp.Compare(left.Split, right.Split), cmp.Compare(left.Kind, right.Kind),
		cmp.Compare(left.Model, right.Model), cmp.Compare(left.Effort, right.Effort),
		cmp.Compare(left.Harness, right.Harness), cmp.Compare(left.Route, right.Route),
		cmp.Compare(left.Pipeline, right.Pipeline), cmp.Compare(left.CaseID, right.CaseID),
		cmp.Compare(left.Repeat, right.Repeat),
	)
}

// Validate checks a private trial export with the same rules as the table.
func Validate(trials []bench.Trial) error {
	_, err := group(trials, nil)
	return err
}

func group(trials []bench.Trial, baseline *Profile) ([]section, error) {
	if len(trials) == 0 {
		return nil, fmt.Errorf("no trials")
	}
	for i, t := range trials {
		if err := validate(t); err != nil {
			return nil, fmt.Errorf("trial %d: %w", i+1, err)
		}
	}
	trials = slices.Clone(trials)
	slices.SortFunc(trials, compare)
	found := false
	var sections []section
	var current *section
	var clusters map[string]string
	for i, entry := range trials {
		if current == nil || current.split != entry.Split || current.kind != entry.Kind {
			sections = append(sections, section{split: entry.Split, kind: entry.Kind})
			current = &sections[len(sections)-1]
			clusters = make(map[string]string)
		}
		if i > 0 && compare(trials[i-1], entry) == 0 {
			return nil, fmt.Errorf(
				"duplicate trial in %s/%s for %+v, case %q repeat %d",
				entry.Split, entry.Kind, profile(entry), entry.CaseID, entry.Repeat,
			)
		}
		if err := current.add(entry, baseline, clusters); err != nil {
			return nil, err
		}
		found = found || current.baseline != 0
	}
	if baseline != nil && !found {
		return nil, fmt.Errorf("baseline profile not found")
	}
	return sections, nil
}

func (s *section) add(entry bench.Trial, baseline *Profile, clusters map[string]string) error {
	if entry.Cluster != "" {
		if prior := clusters[entry.CaseID]; prior != "" && entry.Cluster != prior {
			return fmt.Errorf("conflicting clusters for case %q in %s/%s", entry.CaseID, s.split, s.kind)
		}
		clusters[entry.CaseID] = entry.Cluster
	}
	config := profile(entry)
	if len(s.rows) == 0 || s.rows[len(s.rows)-1].Profile != config {
		s.rows = append(s.rows, row{Profile: config, status: make(map[string]int)})
		if baseline != nil && *baseline == config {
			s.baseline = len(s.rows)
		}
	}
	last := &s.rows[len(s.rows)-1]
	last.trials = append(last.trials, entry)
	last.status[entry.Status]++
	return nil
}
