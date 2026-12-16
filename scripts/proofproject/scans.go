package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

const (
	scanSockets = "scan-sockets"
	scanBudget  = "scan-budget"
)

type scanReader struct {
	expected     Expected
	pkg, pattern string
}

type scanMeasurement struct {
	start  int
	state  v1.ProofRecord_Outcome
	gaps   []string
	cpuErr error
}

func (m *scanMeasurement) witness(id string) (v1.ProofRecord_Outcome, string) {
	if len(m.gaps) > 0 {
		return m.state, strings.Join(m.gaps, ", ")
	}
	if id == scanBudget && m.cpuErr != nil {
		return goMissing, m.cpuErr.Error()
	}
	return goOK, ""
}

// Scope is the result of repeating discovery and comparing the sealed
// manifest. Recheck is the original input and may contain inapplicable
// readers. Never schedule directly from that list or the full catalog.
func (b *goRun) scanPlan(recipe proof.Recipe, scope []Expected) ([]scanReader, error) {
	members := b.req.Manifest.GetCoverage().GetMembers()
	if len(scope) == 0 {
		// Without a recheck the only available authority is the scheduled set.
		scope = b.req.Expected
	}
	if len(members) == 0 || len(members) != len(scope) {
		return nil, errors.New("missing complete scan discovery")
	}
	original := b.req
	original.Expected = scope
	if err := original.validateExpected(recipe); err != nil {
		return nil, fmt.Errorf("scan discovery: %w", err)
	}
	var readers []scanReader
	seen := map[string]bool{}
	for i, item := range scope {
		if item.Member != members[i] || seen[item.Member] {
			return nil, fmt.Errorf("ambiguous scan discovery for %s", item.Member)
		}
		seen[item.Member] = true
		if item.Member == scanBudget || item.Member == scanSockets {
			continue
		}
		reader, err := resolveScan(recipe, item)
		if err != nil {
			return nil, err
		}
		readers = append(readers, reader)
	}
	if len(readers) == 0 {
		return nil, errors.New("no applicable scan readers")
	}
	return readers, nil
}

func resolveScan(recipe proof.Recipe, item Expected) (scanReader, error) {
	var reader scanReader
	for _, member := range recipe.Members {
		if member.ID != item.Member {
			continue
		}
		pkg, pattern, ok := scanSelector(member)
		if !ok || strings.Contains(pkg, "...") || reader.pkg != "" || strings.TrimSpace(pattern) == "" {
			return scanReader{}, fmt.Errorf("invalid or ambiguous scan selector for %s", item.Member)
		}
		if _, err := regexp.Compile(pattern); err != nil {
			return scanReader{}, fmt.Errorf("scan %s: %w", item.Member, err)
		}
		reader = scanReader{item, pkg, pattern}
	}
	if reader.pkg == "" || !slices.Equal(item.Packages, []string{reader.pkg}) || len(item.Tests) == 0 ||
		item.Tests[0] != reader.pattern {
		return scanReader{}, fmt.Errorf("missing or inconsistent scan selector for %s", item.Member)
	}
	return reader, nil
}

func (b *goRun) runScans(ctx context.Context, recipe proof.Recipe, scope []Expected) {
	var budget, sockets string
	if b.wants(scanBudget) {
		budget = scanBudget
	}
	if b.wants(scanSockets) {
		sockets = scanSockets
	}
	if budget == "" && sockets == "" {
		for _, item := range b.req.Expected {
			b.scan(ctx, recipe, item)
		}
		b.budget(ctx, "")
		return
	}
	start := len(b.obs.Outputs)
	readers, err := b.scanPlan(recipe, scope)
	if err != nil {
		for _, item := range b.req.Expected {
			b.add(item.Member, goMissing, err.Error(), start)
		}
		return
	}
	b.scans = &scanMeasurement{start: start, state: goOK}
	var cpuOffset int64
	for _, reader := range readers {
		b.measureScan(ctx, reader)
		if budget != "" && b.scans.cpuErr == nil {
			cpuOffset, b.scans.cpuErr = b.scanCPU(reader, cpuOffset)
		}
	}
	b.finish(ctx, budget, sockets)
}

func (b *goRun) measureScan(ctx context.Context, reader scanReader) {
	start := len(b.obs.Outputs)
	id := reader.expected.Member
	report, err := b.test(ctx, id, "-run", reader.pattern, reader.pkg)
	state, reason := report.result(reader.expected, reader.pattern, err)
	// Keep prerequisite streams and individual test outcomes in the report.
	// Only scheduled readers may own a scan witness.
	if b.wants(id) {
		b.add(id, state, reason, start)
	}
	if state != goOK {
		m := b.scans
		if m.state == goOK {
			m.state = state
		} else if m.state != state {
			m.state = goMixed
		}
		m.gaps = append(m.gaps, id+": "+reason)
	}
}

// Check the bytes appended by this binary before starting the next one.
// Two expressions in the same package must each produce their own line.
func (b *goRun) scanCPU(reader scanReader, offset int64) (int64, error) {
	file, err := b.files.Open(cpuRecord)
	if err != nil {
		return offset, fmt.Errorf("scan CPU record: %w", err)
	}
	if _, seekErr := file.Seek(offset, io.SeekStart); seekErr != nil {
		return offset, errors.Join(seekErr, file.Close())
	}
	lines := bufio.NewScanner(file)
	if !lines.Scan() || !strings.HasPrefix(lines.Text(), strings.TrimPrefix(reader.pkg, "./")+" ") || lines.Scan() {
		return offset, errors.Join(
			fmt.Errorf("missing or ambiguous CPU record for %s", reader.expected.Member),
			lines.Err(),
			file.Close(),
		)
	}
	next, posErr := file.Seek(0, io.SeekCurrent)
	return next, errors.Join(posErr, lines.Err(), file.Close())
}
