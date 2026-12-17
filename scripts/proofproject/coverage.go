package main

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

const (
	coverageMinimum = 80.0
	profileID       = "coverage-profile"
	floorID         = "coverage-floor"
	rawProfile      = "coverage.out"
	filteredProfile = "coverage.cov.out"
)

func (b *goRun) coverage(ctx context.Context, complete bool) {
	start := len(b.obs.Outputs)
	if err := b.filterProfile(); err != nil {
		b.add(profileID, goMissing, err.Error(), start)
		b.add(floorID, goMissing, "no usable atomic profile", start)
		return
	}
	if !complete {
		b.add(profileID, goMixed, "incomplete whole race", start)
		b.add(floorID, goMissing, "incomplete whole race", start)
		return
	}
	b.add(profileID, goOK, "", start)
	if err := b.command(
		ctx,
		floorID,
		"go",
		"tool",
		"cover",
		"-func="+filepath.Join(b.files.Name(), filteredProfile),
	); err != nil {
		b.add(floorID, goFailed, err.Error(), start)
		return
	}
	data, err := b.files.ReadFile(floorID)
	if err != nil {
		b.add(floorID, goMissing, err.Error(), start)
		return
	}
	totals := regexp.MustCompile(`(?m)^total:\s+\(statements\)\s+([0-9]+\.[0-9]+)%[ \t]*$`).
		FindAllSubmatch(data, -1)
	if len(totals) != 1 || bytes.Count(data, []byte("total:")) != 1 ||
		!strings.HasSuffix(strings.TrimSpace(string(data)), strings.TrimSpace(string(totals[0][0]))) {
		b.add(floorID, goMissing, "missing or ambiguous coverage total", start)
		return
	}
	pct, err := strconv.ParseFloat(string(totals[0][1]), 64)
	if err != nil || pct > 100 {
		b.add(floorID, goConflict, "invalid percentage", start)
		return
	}
	state := goOK
	if pct < coverageMinimum {
		state = goFailed
		if b.wants(floorID) {
			b.obs.Coverage.Members = append(b.obs.Coverage.Members, floorID)
		}
	}
	b.add(floorID, state, fmt.Sprintf("total %s%%, minimum 80.0%%", totals[0][1]), start)
}

func (b *goRun) filterProfile() error {
	if err := b.retain(rawProfile, "profile"); err != nil {
		return err
	}
	data, err := b.files.ReadFile(rawProfile)
	if err != nil {
		return fmt.Errorf("profile: %w", err)
	}
	header, body, ok := bytes.Cut(data, []byte("\n"))
	if !ok || string(header) != "mode: atomic" || !bytes.HasSuffix(body, []byte("\n")) {
		return fmt.Errorf("invalid atomic profile")
	}
	row := regexp.MustCompile(`^.+\.go:[0-9]+\.[0-9]+,[0-9]+\.[0-9]+ [0-9]+ [0-9]+$`)
	var filtered bytes.Buffer
	filtered.WriteString("mode: atomic\n")
	for line := range bytes.SplitSeq(bytes.TrimSuffix(body, []byte("\n")), []byte("\n")) {
		if !row.Match(line) {
			return fmt.Errorf("invalid coverage row")
		}
		if bytes.Contains(line, []byte("/cmd/")) || bytes.Contains(line, []byte("/internal/gen/")) {
			continue
		}
		filtered.Write(line)
		filtered.WriteByte('\n')
	}
	if filtered.Len() <= len(header)+1 {
		return fmt.Errorf("no included coverage rows")
	}
	if err = b.files.WriteFile(filteredProfile, filtered.Bytes(), privateMode); err != nil {
		return fmt.Errorf("filter: %w", err)
	}
	return b.retain(filteredProfile, "filtered")
}
