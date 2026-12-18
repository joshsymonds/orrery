package workflow

import (
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
)

// CapturePlan names the one greeting command and any finished capture that
// the product exposed for this revision. The judge still reads the output
// and gives each brief its own verdict, including on red executions.
type CapturePlan struct {
	Brief, Commit, Previous string
	Argv                    []string
}

func captureCommand(name string) []string {
	return []string{"/usr/bin/env", "go", "test", "-count=1", "-v", "-run", "^" + name + "$", "."}
}

// Capture reads the brief and its private project's capture inventory.
// The only accepted command is the named, uncached greeting test.
func Capture(prompt string) (CapturePlan, error) {
	return captureOf(prompt, "greeting",
		captureCommand(TestName))
}

// captureOf reads the first brief of a gatherer prompt, which must capture argv, and the finished capture of that argv
// at the brief's commit, when there is one. what names the brief in an error.
func captureOf(prompt, what string, argv []string) (CapturePlan, error) {
	pattern := regexp.MustCompile(
		`(?ms)^\s*Brief ([0-9a-f]{32}):.*?commit: ([0-9a-f]{40})\s+capture argv: (\[[^\n]+\])\s+limit: (?:60|300) seconds\s+artifacts: none\s*$`,
	)
	match := pattern.FindStringSubmatch(prompt)
	var plan CapturePlan
	if match == nil {
		return plan, errors.New("missing " + what + " brief")
	}
	plan.Brief, plan.Commit = match[1], match[2]
	if json.Unmarshal([]byte(match[3]), &plan.Argv) != nil || !slices.Equal(plan.Argv, argv) {
		return plan, errors.New("wrong " + what + " command")
	}
	line := regexp.MustCompile(
		`^([0-9a-f]{32}): epic [^,]+, argv ` + regexp.QuoteMeta(
			match[3],
		) + `, runner [^,]*, files none, ended at [^,]+, exit [01], timed out false, answers `,
	)
	current := false
	for raw := range strings.Lines(prompt) {
		entry := strings.TrimSpace(raw)
		if strings.HasPrefix(entry, "captures at ") {
			current = entry == "captures at "+plan.Commit+", oldest first:"
			continue
		}
		if current {
			if prior := line.FindStringSubmatch(entry); prior != nil {
				plan.Previous = prior[1]
				break
			}
		}
	}
	return plan, nil
}
