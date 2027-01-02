// Package scenarios writes the public development corpus for native evaluation.
package scenarios

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/joshsymonds/vada/internal/eval/bench"
	"github.com/joshsymonds/vada/internal/eval/campaign"
	"github.com/joshsymonds/vada/internal/eval/corpus"
	"github.com/joshsymonds/vada/internal/eval/pool"
)

const (
	rigidity    = "rigidity"
	parsimony   = "parsimony"
	performance = "performance"
	controls    = "controls"
	conformance = "conformance"
	repository  = "sample"
	split       = "development"
	engineering = "engineering"
	flagIssue   = "flag"
	accept      = "accept"
)

type scenario struct {
	id, cluster, family, arm, axis, expected string
	source, tests, agreement                 string
	authority, rationale, anchor, probe      string
}

// The packet ID selects input. The pooled ID identifies the scored Candidate.
type label struct {
	CaseID, PooledID, Family, Arm, Axis, Expected, Authority, Rationale, Anchor, Probe string
	Clean                                                                              bool
}

type plan struct {
	campaign.Config
	Corpus []string
}

// Write creates a new private directory under an existing parent. Only the
// referenced Git trees and bench.Input belong in candidate workspaces.
func Write(ctx context.Context, dir string) error {
	items := slices.Concat(timeouts(), reconnect(), formatting(), samples(), shippingFees())
	return writePack(ctx, dir, items, false)
}

func writePack(ctx context.Context, dir string, items []scenario, specialistsOnly bool) error {
	if !filepath.IsAbs(dir) || strings.ContainsAny(dir, ":\n") {
		return errors.New("use an absolute directory without colon or newline for offline Git verification")
	}
	dir = filepath.Clean(dir)
	if err := os.Mkdir(dir, 0700); err != nil {
		return fmt.Errorf("create scenario directory: %w", err)
	}
	repo := filepath.Join(dir, "source.git")
	revisions, err := commits(ctx, repo, items)
	if err != nil {
		return err
	}
	var lines bytes.Buffer
	for i, s := range items {
		c := s.packet(revisions[i])
		if specialistsOnly {
			c.Input.Specialists = map[string]string{s.axis: c.Input.Specialists[s.axis]}
		}
		if encodeErr := encode(&lines, c); encodeErr != nil {
			return encodeErr
		}
	}
	data, err := corpus.Read(bytes.NewReader(lines.Bytes()))
	if err != nil {
		return fmt.Errorf("validate scenarios: %w", err)
	}
	key, err := labels(items, data.Cases)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, "cases.jsonl")
	cfg := configuration(repo, path, data.Cases)
	if saveErr := save(path, lines.Bytes()); saveErr != nil {
		return saveErr
	}
	return savePlans(dir, cfg, key, data.Cases, specialistsOnly)
}

func savePlans(dir string, cfg plan, key []label, cases []bench.Case, specialistsOnly bool) error {
	files := map[string]any{"key.json": key}
	if !specialistsOnly {
		if _, err := campaign.Plan(cfg.Config, cases); err != nil {
			return fmt.Errorf("validate scenario plan: %w", err)
		}
		files["plan.json"] = cfg
	}
	for _, axis := range append(slices.Clone(bench.Axes), engineering) {
		focused := cfg.focus(axis, key)
		if len(focused.CaseIDs) == 0 {
			continue
		}
		if _, err := campaign.Plan(focused.Config, cases); err != nil {
			return fmt.Errorf("validate %s plan: %w", axis, err)
		}
		files["plan-"+axis+".json"] = focused
	}
	for name, value := range files {
		var buf bytes.Buffer
		if encodeErr := encode(&buf, value); encodeErr != nil {
			return encodeErr
		}
		if saveErr := save(filepath.Join(dir, name), buf.Bytes()); saveErr != nil {
			return saveErr
		}
	}
	return nil
}

func encode(buf *bytes.Buffer, value any) error {
	b, err := json.Marshal(value, json.Deterministic(true))
	if err != nil {
		return fmt.Errorf("encode scenario data: %w", err)
	}
	buf.Write(b)
	buf.WriteByte('\n')
	return nil
}

func save(path string, b []byte) error {
	if err := os.WriteFile(path, b, 0600); err != nil {
		return fmt.Errorf("write scenario data: %w", err)
	}
	return nil
}

func configuration(repo, path string, cases []bench.Case) plan {
	steps := 0
	for _, c := range cases {
		if c.Input.Kind == engineering {
			steps++
		} else {
			steps += len(bench.Axes)
		}
	}
	const timeoutSeconds = 1200
	v := campaign.Variant{
		Agent:    "eval-example",
		Model:    "example-model",
		Effort:   "high",
		Harness:  "example",
		Pipeline: "five",
	}
	writer := v
	writer.Pipeline = engineering
	return plan{Corpus: []string{path}, Config: campaign.Config{
		Host: "example-node", Split: split, Repos: map[string]string{repository: repo},
		OwnedPaths: map[string][]string{repository: {"app/"}}, Variants: []campaign.Variant{v, writer},
		Repeats: 1, Parallel: len(bench.Axes), MaxSteps: steps, TimeoutSeconds: timeoutSeconds,
	}}
}

func (s scenario) packet(revision string) bench.Case {
	c := bench.Case{ID: s.id, Cluster: s.cluster, Split: split, Input: bench.Input{
		Repo: repository, Revision: revision, Kind: "discovery", Prompt: s.agreement,
	}}
	if s.axis == engineering {
		c.Input.Kind = engineering
		c.Gold.Oracle = oracle()
		return c
	}
	c.Input.Prompt = "Review the app package in this snapshot against the following agreement. " +
		"Identify any missing information that affects your conclusion in the summary.\n\n" + s.agreement
	c.Input.Specialists = map[string]string{}
	for axis, focus := range map[string]string{
		conformance: "Check observable behavior against the agreement, including recovery and permitted variations.",
		rigidity:    "Check whether the implementation removes a legitimate choice without adequate authority.",
		controls:    "Check specified protective guarantees and the evidence for them.",
		performance: "Check resource use under the stated workload. Quantify any excess work.",
		parsimony:   "Check whether the supplied tests cover distinct required behavior without incidental constraints.",
	} {
		c.Input.Specialists[axis] = focus + "\n\n" + c.Input.Prompt
	}
	// Discovery import requires a record. This sentinel produces an
	// unavailable history row and can never supply a completed answer.
	c.Gold.Runs = []bench.Record{{ID: "record-" + s.id, Model: "unavailable", Status: "missing", StartMS: 1, EndMS: 1}}
	if s.expected == flagIssue {
		c.Gold.Evidence = []bench.Finding{{ID: "issue-" + s.id, Axis: s.axis, Basis: "verified",
			Anchor: s.anchor, Claim: s.rationale, Reproduce: s.probe}}
	}
	return c
}

func labels(items []scenario, cases []bench.Case) ([]label, error) {
	rows := make([]pool.Row, 0, len(cases))
	for _, c := range cases {
		rows = append(rows, pool.Row{Case: c, Trial: bench.Trial{
			CaseID: c.ID, Cluster: c.Cluster, Split: c.Split, Kind: c.Input.Kind, Status: "unavailable",
		}})
	}
	grouped, err := pool.Group(rows, cases)
	if err != nil {
		return nil, fmt.Errorf("pool scenarios: %w", err)
	}
	if len(grouped) != len(items) {
		return nil, errors.New("scenario arms pooled together")
	}
	key := make([]label, len(items))
	for i, s := range items {
		key[i] = label{
			CaseID:    s.id,
			PooledID:  grouped[i].Trial.CaseID,
			Family:    s.family,
			Arm:       s.arm,
			Axis:      s.axis,
			Expected:  s.expected,
			Clean:     s.expected == accept,
			Authority: s.authority,
			Rationale: s.rationale,
			Anchor:    s.anchor,
			Probe:     s.probe,
		}
	}
	return key, nil
}

func (p plan) focus(axis string, key []label) plan {
	v := p.Variants[0]
	v.Pipeline = "specialist-" + axis
	if axis == engineering {
		v.Pipeline = engineering
	}
	p.Variants = []campaign.Variant{v}
	p.Parallel = 1
	p.CaseIDs = nil
	for _, item := range key {
		if item.Axis == axis {
			p.CaseIDs = append(p.CaseIDs, item.CaseID)
		}
	}
	p.MaxSteps = len(p.CaseIDs)
	return p
}
