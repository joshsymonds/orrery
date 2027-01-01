// Package corpus reads private JSON Lines cases for offline evaluation.
package corpus

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"
	"unicode"

	"github.com/joshsymonds/vada/internal/eval/bench"
)

const (
	discovery   = "discovery"
	engineering = "engineering"
)

// Data preserves case order. History contains one trial per case with recorded runs.
type Data struct {
	Cases   []bench.Case
	History []bench.Trial
	Digest  string
}

type identities struct {
	cases  map[string]bool
	runs   map[string]bool
	splits map[string]string
}

// Read validates the inputs as one corpus. Digest is the hex SHA-256 of the
// original case lines in order, each terminated by one LF regardless of file
// boundaries or line endings. Changes to private fields also invalidate resume.
func Read(readers ...io.Reader) (Data, error) {
	if len(readers) == 0 {
		return Data{}, errors.New("no corpus inputs")
	}
	var data Data
	seen := identities{cases: make(map[string]bool), runs: make(map[string]bool), splits: make(map[string]string)}
	digest := sha256.New()
	for i, r := range readers {
		if r == nil {
			return Data{}, fmt.Errorf("input %d: missing reader", i+1)
		}
		const maxLine = 64 << 20
		scanner := bufio.NewScanner(r)
		scanner.Buffer(nil, maxLine)
		line := 0
		for scanner.Scan() {
			line++
			var c bench.Case
			if err := json.Unmarshal(scanner.Bytes(), &c, json.RejectUnknownMembers(true)); err != nil {
				return Data{}, fmt.Errorf("input %d line %d: invalid case JSON", i+1, line)
			}
			if err := seen.validate(c); err != nil {
				return Data{}, fmt.Errorf("input %d line %d: %w", i+1, line, err)
			}
			data.Cases = append(data.Cases, c)
			if len(c.Gold.Runs) > 0 {
				data.History = append(data.History, recorded(c))
			}
			digest.Write(scanner.Bytes())
			digest.Write([]byte{'\n'})
		}
		// A reader or decoder error can include arbitrary private content.
		if scanner.Err() != nil {
			return Data{}, fmt.Errorf("input %d line %d: cannot read case", i+1, line+1)
		}
		if line == 0 {
			return Data{}, fmt.Errorf("input %d: empty corpus input", i+1)
		}
	}
	data.Digest = hex.EncodeToString(digest.Sum(nil))
	return data, nil
}

func identity(s string) bool {
	return s != "" && strings.TrimSpace(s) == s && !strings.ContainsFunc(s, unicode.IsControl)
}

func revision(s string) bool {
	const commitLength = 40
	return len(s) == commitLength && strings.Trim(s, "0123456789abcdef") == ""
}

func validateInput(in bench.Input) error {
	if in.Kind != engineering && in.Kind != discovery {
		return errors.New("invalid case kind")
	}
	if !identity(in.Repo) || !revision(in.Revision) || strings.TrimSpace(in.Prompt) == "" {
		return errors.New("invalid repository, revision or prompt")
	}
	return nil
}

func (seen identities) validate(c bench.Case) error {
	if !identity(c.ID) || seen.cases[c.ID] || !identity(c.Cluster) {
		return errors.New("invalid or repeated case identity")
	}
	if c.Split != "development" && c.Split != "calibration" && c.Split != "holdout" {
		return errors.New("invalid split")
	}
	if split := seen.splits[c.Cluster]; split != "" && split != c.Split {
		return errors.New("cluster crosses splits")
	}
	if err := validateInput(c.Input); err != nil {
		return err
	}
	// Independently scoped engineering briefs have no historical attempt.
	if c.Input.Kind == discovery && len(c.Gold.Runs) == 0 {
		return errors.New("missing Discovery history")
	}
	seen.cases[c.ID] = true
	seen.splits[c.Cluster] = c.Split
	for i, run := range c.Gold.Runs {
		if seen.runs[run.ID] || !validRun(run) {
			return fmt.Errorf("invalid or repeated historical run %d", i+1)
		}
		seen.runs[run.ID] = true
	}
	return nil
}

func validRun(r bench.Record) bool {
	return identity(r.ID) && identity(r.Model) && r.StartMS > 0 && r.EndMS >= r.StartMS && r.Tokens >= 0 &&
		(r.Revision == "" || revision(r.Revision)) &&
		(r.ListUSD == nil || *r.ListUSD >= 0) && (r.RoutedUSD == nil || *r.RoutedUSD >= 0)
}

func recorded(c bench.Case) bench.Trial {
	first := c.Gold.Runs[0]
	start, end := first.StartMS, first.EndMS
	trial := bench.Trial{
		CaseID: c.ID, Cluster: c.Cluster, Split: c.Split, Kind: c.Input.Kind,
		Model: first.Model, Harness: "recorded", Route: "historical", Pipeline: pipeline(c),
		Repeat: 1, Status: "ungraded", ListUSD: new(float64), RoutedUSD: new(float64),
	}
	for _, run := range c.Gold.Runs {
		start = min(start, run.StartMS)
		end = max(end, run.EndMS)
		trial.ListUSD = addCost(trial.ListUSD, run.ListUSD)
		trial.RoutedUSD = addCost(trial.RoutedUSD, run.RoutedUSD)
		if run.Model != first.Model {
			trial.Model = "mixed"
		}
		switch run.Status {
		case "missing", "":
			trial.Status = "unavailable"
		case "blocked":
			if trial.Status != "unavailable" {
				trial.Status = "blocked"
			}
		}
	}
	trial.WallMS = end - start
	return trial
}

func addCost(total, cost *float64) *float64 {
	if total == nil || cost == nil || math.IsInf(*total+*cost, 1) {
		return nil
	}
	*total += *cost
	return total
}

func pipeline(c bench.Case) string {
	if c.Input.Kind == discovery {
		return "five"
	}
	var notes struct {
		Cohort string `json:"cohort"`
	}
	if json.Unmarshal([]byte(c.Gold.Notes), &notes) == nil {
		switch notes.Cohort {
		case "commission", "initial-correction", "subsequent-correction":
			return notes.Cohort
		}
	}
	return engineering
}
