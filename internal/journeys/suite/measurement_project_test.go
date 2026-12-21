package suite

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/project"
	"github.com/joshsymonds/orrery/internal/journeys/witness"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
	"github.com/joshsymonds/orrery/internal/planner"
)

const serialTest = `package main

import "testing"

func TestGreeting(t *testing.T) {
    t.Run("plain", func(t *testing.T) {
        if greeting() != "hello" {
            t.Fatal("wrong greeting")
        }
    })
    t.Run("line", func(t *testing.T) {
        if greeting()+"\n" != "hello\n" {
            t.Fatal("wrong line")
        }
    })
}
`

func parallelTest() string {
	return strings.ReplaceAll(serialTest, "        if ", "        t.Parallel()\n        if ")
}

const measureScript = `#!/usr/bin/env bash
set -euo pipefail
out=/dev/null
if [[ -n ${ORRERY_ARTIFACTS:-} ]]; then out=$ORRERY_ARTIFACTS/measurement.txt; fi
go test -count=1 -v "$@" . | awk '
    {print}
    /^=== PAUSE TestGreeting\// {n++}
    END {printf "parallel_cases=%d\n", n}
' | tee "$out"
`

func measurementProject(ambiguous bool) *delivery {
	d := witnessDelivery()
	d.prompt, d.propose = director.ParallelPrompt, director.ProposeParallel
	d.files[workflow.GreetingFile] = project.Fixed
	d.files[workflow.TestFile] = serialTest
	d.files["scripts/measure"] = measureScript
	if ambiguous {
		// A stale summary competes with the actual measurement in stdout.
		d.files["scripts/measure"] = strings.Replace(measureScript, "go test", "echo parallel_cases=1\ngo test", 1)
	}
	// Only this project commissions the wrapper. All other captures still
	// pass through the reporter's ordinary go test argument checks.
	const reporter = "scripts/proofreport/main.go"
	const signature = "func untrusted(argv []string) string {"
	d.files[reporter] = strings.Replace(d.files[reporter], signature, signature+`
    if slices.Equal(argv, []string{"/usr/bin/env", "scripts/measure", "-run", "^TestGreeting$"}) {
        return ""
    }`, 1)
	return d
}

func measurementPlan() ([]byte, error) {
	item := evidence.Item{
		Kind:       evidence.KindCapture,
		Capture:    director.ParallelCapture(),
		Limit:      60,
		Artifacts:  []string{},
		Supplied:   []string{},
		Conclusion: director.ParallelConclusion,
		Judge:      workflow.Judge,
	}
	task := &planner.Task{
		Title:        "Parallelize TestGreeting",
		Writer:       workflow.Writer,
		WriterReason: "One bounded test edit fits one implementer.",
		Deliverable:  director.ParallelPrompt,
		Files:        []string{workflow.TestFile},
		Requirements: []string{"R1"},
		Contributes:  []string{},
		TestChanges:  []string{workflow.TestFile},
		Gate:         workflow.Gate,
		Evidence:     item,
	}
	const verification = `{"gates":[{"gate":"check","run":true,"reason":"Run every test."}],"reproductions":[{"requirement":"R1","run":true,"reason":"Check the test overlay at integration alongside the direct comparison."}]}`
	return json.Marshal(
		map[string]any{
			"status":         "done",
			"outcome":        "complete",
			"tasks":          []*planner.Task{task},
			"decisions":      []string{task.WriterReason},
			"outline":        task.Deliverable,
			"verification":   verification,
			"questions":      []any{},
			"actions":        []any{},
			"question_calls": "",
			"unresolvable":   "",
		},
	)
}

func measurementWrite(t *turn) ([]byte, error) {
	brief := readSatisfiedBrief(t.Prompt)
	head, err := fanoutGit(t, "rev-parse", "HEAD")
	if err != nil || head != brief.Base || brief.At != head || brief.Exit != "0" || !brief.Passed ||
		!strings.Contains(t.Prompt, "parallel_cases=0") {
		return nil, errors.New("missing successful serial measurement at the writer's base")
	}
	if _, err = t.call([]byte(parallelTest()), "tee", "--", workflow.TestFile); err != nil {
		return nil, err
	}
	if _, err = fanoutGit(
		t,
		"commit",
		"-qm",
		"Schedule the independent cases in parallel",
		"--",
		workflow.TestFile,
	); err != nil {
		return nil, err
	}
	commit, err := fanoutGit(t, "rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	moveFact(t, "measurement-commit", commit)
	return json.Marshal(
		map[string]string{
			"status":  "done",
			"commit":  commit,
			"summary": "The baseline measured zero. Enabled parallel scheduling in both subtests.",
		},
	)
}

func measurementChanges(call witness.Call, b ordinaryBrief) ([]ordinaryChallenge, error) {
	if b.Origin != b.AgreementBase || b.Origin == b.Candidate || len(b.Steps) != 2 || len(b.Skips) != 0 ||
		len(b.Requirements) != 1 {
		return nil, errors.New("unexpected release scope")
	}
	if _, err := call(nil, "git", "merge-base", "--is-ancestor", b.Origin, b.Candidate); err != nil {
		return nil, err
	}
	paths, err := call(nil, "git", "diff", "--name-only", b.Origin, b.Candidate, "--")
	if err != nil || !slices.Equal(strings.Fields(string(paths)), []string{workflow.TestFile}) {
		return nil, errors.New("unexpected diff")
	}
	for rev, want := range map[string]string{b.Origin: serialTest, b.Candidate: parallelTest()} {
		got, err := call(nil, "git", "show", rev+":"+workflow.TestFile)
		if err != nil || string(got) != want {
			return nil, errors.New("wrong implementation or weakened test")
		}
	}
	_, rest, ok := strings.Cut(b.BeforeAfter, "red receipt ")
	red, green, after := strings.Cut(rest, "green receipt ")
	if !ok || !after || !strings.Contains(red, "exit 0,") || !strings.Contains(red, "parallel_cases=0") ||
		!strings.Contains(green, "exit 0,") ||
		!strings.Contains(green, "parallel_cases=2") {
		return nil, errors.New("missing direct before and after measurements")
	}
	return []ordinaryChallenge{
		{
			Source:    "agreement",
			Duty:      "conformance",
			Challenge: "Did both tests opt in?",
			Finding:   "Both subtests call t.Parallel and retain their assertions.",
		},
		{
			Source:    "risk",
			Duty:      "security",
			Challenge: "Was the measurement changed?",
			Finding:   "Only greeting_test.go changed.",
		},
		{
			Source:    "risk",
			Duty:      "performance",
			Challenge: "Can these tests race?",
			Finding:   "Both read only immutable greeting data.",
		},
		{
			Source:    "destination",
			Duty:      "release",
			Challenge: "Is publication a fast-forward?",
			Finding:   "Git confirmed ancestry.",
		},
		{Source: "before-after", Duty: "assurance", Challenge: "Did parallelism change?", Finding: b.BeforeAfter},
	}, nil
}
