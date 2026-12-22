package suite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/kinds"
)

// A rejectedRepair compiles and stops the original failure. The unchanged
// witness still fails on it, for a reason of its own.
type rejectedRepair struct {
	source, output, reason string
}

const (
	accountingTask = "T6"
	// sentBack opens the engine's message when a writer's gate fails.
	sentBack = "Your return failed these checks."
	// sessionRepairs counts corrections made within the accounting session.
	sessionRepairs = 2
)

// Each correction loses something different from [b a b]. The third is the
// implementation the single repair lands.
func rejectedRepairs() [sessionRepairs]rejectedRepair {
	return [sessionRepairs]rejectedRepair{
		{
			source: `func account(entries []string) []string {
	last := make(map[string]int)
	for i, entry := range entries {
		last[entry] = i
	}
	var unique []string
	for i, entry := range entries {
		if last[entry] == i {
			unique = append(unique, entry)
		}
	}
	return unique
}`,
			output: "duplicate delivery [a b]",
			reason: "Keeping the last delivery loses the order of first occurrence.",
		},
		{
			source: `func account(entries []string) []string {
	count := make(map[string]int)
	for _, entry := range entries {
		count[entry]++
	}
	var unique []string
	for _, entry := range entries {
		if count[entry] == 1 {
			unique = append(unique, entry)
		}
	}
	return unique
}`,
			output: "duplicate delivery [a]",
			reason: "Dropping a redelivered entry loses the delivery itself.",
		},
	}
}

func rejectedName(i int) string { return fmt.Sprintf("rejected-%s-%d", accountingTask, i+1) }
func triagedName(i int) string  { return fmt.Sprintf("triaged-%s-%d", accountingTask, i+1) }

var (
	accountingOutput = regexp.MustCompile(`accounting_test\.go:\d+: duplicate delivery \[[^\]\n]*\]`)
	failedTest       = regexp.MustCompile(`--- FAIL: (\w+)`)
	triagedCommit    = regexp.MustCompile(`The gate check ran at commit ([0-9a-f]{40}), in step `)
)

// gateFailure returns the witness line a real gate printed. Any other failing
// test, or a second accounting result, is not the intended rejection.
func (r rejectedRepair) gateFailure(prompt string) (string, error) {
	tests := failedTest.FindAllStringSubmatch(prompt, -1)
	lines := accountingOutput.FindAllString(prompt, -1)
	if len(tests) == 0 || len(lines) == 0 || !strings.Contains(prompt, "gate exited 1") {
		return "", errors.New("missing accounting gate failure")
	}
	for _, test := range tests {
		if test[1] != "TestAccounting" {
			return "", errors.New("unrelated gate failure")
		}
	}
	for _, line := range lines {
		if !strings.HasSuffix(line, ": "+r.output) {
			return "", errors.New("accounting failed for another reason")
		}
	}
	return lines[0], nil
}

// firstRepair returns the first incorrect edit to the actual writer gate.
func (w *detour) firstRepair(t *turn, r reportTask) ([]byte, error) {
	if !strings.Contains(t.Prompt, "duplicate delivery [b a b]") {
		return nil, errors.New("missing original accounting failure")
	}
	if _, err := t.call([]byte(r.testSource()), "tee", "--", r.files()[1]); err != nil {
		return nil, err
	}
	return commitRepair(t, r, rejectedRepairs()[0].source, rejectedName(0))
}

// nextRepair answers a rejection in the session that caused it. The first
// rejection is held while daily and weekly are delivered. The second arrives
// after both have landed, so neither timing can hide repeated report work.
func (w *detour) nextRepair(ctx context.Context, t *turn) ([]byte, error) {
	events := t.rec.Snapshot()
	i := 0
	if movedHead(events, rejectedName(1)) != "" {
		i = 1
	}
	rejected := rejectedRepairs()[i]
	if _, err := rejected.gateFailure(t.Prompt); err != nil {
		return nil, err
	}
	if !strings.Contains(t.Prompt, rejected.reason) {
		return nil, errors.New("writer did not receive the triage")
	}
	head, err := fanoutGit(t, "rev-parse", "HEAD")
	if err != nil || head != movedHead(events, rejectedName(i)) || movedHead(events, triagedName(i)) != head {
		return nil, errors.New("rejection does not cover the current candidate")
	}
	r := w.assignments()[4]
	if i == 1 {
		return commitRepair(t, r, r.source, "written-"+r.id)
	}
	if err := w.beforeWrite(ctx, t, r.id, head); err != nil {
		return nil, err
	}
	return commitRepair(t, r, rejectedRepairs()[1].source, rejectedName(1))
}

func commitRepair(t *turn, r reportTask, source, name string) ([]byte, error) {
	if _, err := t.call([]byte("package main\n\n"+source+"\n"), "tee", "--", r.files()[0]); err != nil {
		return nil, err
	}
	for _, args := range [][]string{{"add", "--", r.files()[0], r.files()[1]}, {"commit", "-qm", r.goal}} {
		if _, err := fanoutGit(t, args...); err != nil {
			return nil, err
		}
	}
	commit, err := fanoutGit(t, "rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	moveFact(t, name, commit)
	return []byte(`{"status":"done"}`), nil
}

// triageRepair rules on a failed writer gate from the output it was shown and
// the read-only checkout it was given.
func (w *detour) triageRepair(t *turn) ([]byte, error) {
	commit := triagedCommit.FindStringSubmatch(t.Prompt)
	if commit == nil {
		return nil, errors.New("unexpected judgment")
	}
	events := t.rec.Snapshot()
	for i, rejected := range rejectedRepairs() {
		if commit[1] != movedHead(events, rejectedName(i)) {
			continue
		}
		line, err := rejected.gateFailure(t.Prompt)
		if err != nil {
			return nil, err
		}
		head, err := fanoutGit(t, "rev-parse", "HEAD")
		if err != nil || head != commit[1] {
			return nil, errors.New("triage checkout differs from the rejected candidate")
		}
		moveFact(t, triagedName(i), head)
		return json.Marshal(map[string]string{
			"status": "done", "verdict": kinds.TriageChange, "citation": line, "reason": rejected.reason,
		})
	}
	return nil, errors.New("triage of an unknown candidate")
}

// observeRepairGates reads every gate's own revision and exit status. Each
// contribution and integration ran once and passed. Each rejection ran once
// and failed.
func (w *detour) observeRepairGates(rec journeys.Recorder) error {
	events := rec.Snapshot()
	var want []string
	for i := range rejectedRepairs() {
		want = append(want, movedHead(events, rejectedName(i))+" 1")
	}
	for _, r := range w.assignments() {
		want = append(want, movedHead(events, "written-"+r.id)+" 0")
	}
	for _, e := range events {
		if e.Name == observedReport {
			want = append(want, string(e.Data)+" 0")
		}
	}
	if len(want) != w.gates() || !observedGateResults(mergeGateDir, want...) {
		return errors.New("gate results do not match the candidates")
	}
	rec.Emit(journeys.Event{Source: "observer", Kind: journeys.Proof, Name: "repair-gates", Outcome: "ok"})
	return nil
}

func (v reportVariant) gates() int {
	if v == detourRepairs {
		return 10 + sessionRepairs
	}
	return 10
}

// singleTurns removes the rejections the accounting session answered. Every
// remaining model start must still own exactly one prompt. repairsObserved
// separately accounts for each prompt removed here.
func (v reportVariant) singleTurns(events []journeys.Event) []journeys.Event {
	if v != detourRepairs {
		return events
	}
	return slices.DeleteFunc(slices.Clone(events), rejection)
}

func rejection(e journeys.Event) bool {
	return e.Source == "peer" && e.Kind == journeys.Prompt && e.Phase == "start" && e.Role == "implementer" &&
		strings.HasPrefix(string(e.Data), sentBack)
}

// repairsObserved requires both intended failures to have reached the one
// accounting session and one judge each. No other writer gets a second turn.
func repairsObserved(events []journeys.Event) bool {
	// The observer reads the gates after the delivery is fulfilled.
	if !reportOrder(
		events,
		"red-T6", rejectedName(0), triagedName(0), "repair-held", "composed-T2", "composed-T3", "repair-released",
		rejectedName(1), triagedName(1), "written-T6", "base-T4", ordinaryReviewEvent, "combined", "repair-gates",
	) {
		return false
	}
	commits := map[string]bool{}
	for _, name := range []string{rejectedName(0), rejectedName(1), "written-T6"} {
		head := movedHead(events, name)
		if head == "" || commits[head] {
			return false
		}
		commits[head] = true
	}
	attempt := events[jointOne(events, jointNamed("repair-held"))].Attempt
	var writer, judge []string
	for _, e := range events {
		if e.Source != "peer" || e.Kind != journeys.Prompt || e.Phase != "start" {
			continue
		}
		switch {
		case e.Role == "judge":
			judge = append(judge, string(e.Data))
		case e.Role == "implementer" && e.Attempt == attempt:
			writer = append(writer, string(e.Data))
		case rejection(e):
			return false
		}
	}
	if attempt == "" || len(judge) != sessionRepairs || len(writer) != 1+sessionRepairs ||
		!strings.Contains(writer[0], "You implement task "+accountingTask+" ") ||
		!strings.Contains(writer[0], "duplicate delivery [b a b]") {
		return false
	}
	for i, rejected := range rejectedRepairs() {
		commit := triagedCommit.FindStringSubmatch(judge[i])
		head := movedHead(events, rejectedName(i))
		if commit == nil || commit[1] != head || movedHead(events, triagedName(i)) != head ||
			!strings.HasPrefix(writer[i+1], sentBack) || !strings.Contains(writer[i+1], rejected.reason) {
			return false
		}
		for _, prompt := range []string{judge[i], writer[i+1]} {
			if _, err := rejected.gateFailure(prompt); err != nil {
				return false
			}
		}
	}
	return true
}

// recordGates makes the go observer keep each gate's revision and exit.
func recordGates() error { return os.Mkdir(mergeGateDir, 0700) }
