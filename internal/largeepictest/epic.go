package largeepictest

import (
	"fmt"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// The large epic's Requirements, one per brief its gatherer holds, and the gate its tasks name.
const (
	RequirementCount = BriefCount
	TaskGate         = "check"
)

// The task statuses Grow gives the large epic's tasks: the first openTasks are open and the rest done.
const (
	openTasks  = 4
	taskOpen   = "open"
	taskDone   = "done"
	taskPerDir = 3
)

// deliverableRepeats is how many times a task's deliverable repeats its paragraph, so it is as long as real ones, and
// captureLimit is the limit in seconds of each brief's capture.
const (
	deliverableRepeats = 6
	captureLimit       = 1800
)

// Grow returns row grown into the large epic: the decisions, questions and turns of Epic(row.ID), in place of row's;
// RequirementCount Requirements, row's own kept where it has one of the same id; and TaskCount tasks, row's own kept
// where it has one of the same number. The first task's files are in FailingPackage, and the other tasks' in packages
// the ledger holds no item of.
func Grow(row store.ChangeRow) store.ChangeRow {
	large := Epic(row.ID)
	row.Decisions, row.Questions, row.Turns = large.Decisions, large.Questions, large.Turns
	for n := 1; n <= RequirementCount; n++ {
		id := RequirementID(n)
		if !slices.ContainsFunc(row.Requirements, func(r store.ChangeRequirement) bool { return r.ID == id }) {
			row.Requirements = append(row.Requirements, Requirement(n))
		}
	}
	for seq := int64(1); seq <= TaskCount; seq++ {
		if !slices.ContainsFunc(row.Tasks, func(t store.ChangeTask) bool { return t.Seq == seq }) {
			row.Tasks = append(row.Tasks, Task(seq))
		}
	}
	slices.SortFunc(row.Tasks, func(a, b store.ChangeTask) int { return int(a.Seq - b.Seq) })
	return row
}

// RequirementID returns the id of Requirement n, R<n>.
func RequirementID(n int) string {
	return fmt.Sprintf("R%d", n)
}

// Requirement returns Requirement n of the large epic, with its evidence item (BriefItem).
func Requirement(n int) store.ChangeRequirement {
	return store.ChangeRequirement{
		ID: RequirementID(n),
		Text: fmt.Sprintf("Requirement %d: the holder of a pane that ends while orreryd restarts reports the pane "+
			"ended once orreryd is back, with its last line and its exit, so no step waits on a pane that is gone and "+
			"no epic parks on a holder that lost its pane; the report names the pane, the session and the host.", n),
		Evidence: "capture",
		Kind:     string(evidence.KindCapture),
		Item:     BriefItem(n),
	}
}

// Task returns task seq of the large epic: a task of six files with a long deliverable, its own Requirement and an
// evidence item, open for the first openTasks and done after. Task 1's files are in FailingPackage; the others' are in
// packages of their own, taskPerDir tasks to a package.
func Task(seq int64) store.ChangeTask {
	dir := fmt.Sprintf("internal/lean/step%02d", seq/taskPerDir)
	if seq == 1 {
		dir = FailingPackage
	}
	status := taskDone
	if seq <= openTasks {
		status = taskOpen
	}
	files := make([]string, 0, 6)
	for _, name := range []string{"holder.go", "holder_test.go", "reattach.go", "reattach_test.go", "doc.go"} {
		files = append(files, fmt.Sprintf("%s/%s", dir, name))
	}
	files = append(files, "docs/contract.md")
	return store.ChangeTask{
		Seq: seq, Turn: 1, Title: fmt.Sprintf("Task %d: report a pane that ends across a restart", seq),
		Deliverable: strings.Repeat(fmt.Sprintf("Task %d changes the holder so a pane that ends while orreryd "+
			"restarts is reported ended with its last line and exit once orreryd reconnects, and adds a test that "+
			"kills the pane during a restart on a fake clock and reads the report. ", seq), deliverableRepeats),
		Files: files, Requirements: []string{RequirementID(int(1 + (seq-1)%RequirementCount))}, Gate: TaskGate,
		Evidence: BriefItem(int(seq)), Status: status,
	}
}

// The shape of the large epic's evidence gatherer: its open briefs, all at one commit, the captures at that commit,
// and how many earlier judged runs each brief's item has.
const (
	BriefCount    = 20
	CaptureCount  = 30
	JudgedPerItem = 3
)

// BriefItem returns the evidence item of Requirement n, which its brief asks the gatherer to show: a capture of the
// tests that name it, with a conclusion of the length real ones have.
func BriefItem(n int) evidence.Item {
	return evidence.Item{
		Kind:    evidence.KindCapture,
		Capture: CaptureArgv(n),
		Limit:   captureLimit,
		Conclusion: fmt.Sprintf("The run exits 0 and shows passing tests whose names contain LeanR%02d, covering: a "+
			"pane killed while orreryd restarts is reported ended once orreryd is back, with its last line and its "+
			"exit; a pane that ends before the holder reattaches is reported once, not twice; and a holder whose "+
			"pane is still running reports nothing. Tests use invented data and fake clocks and wait only on "+
			"signals. A run that shows no such test does not meet this requirement.", n),
		Judge: "sonnet-high",
	}
}

// CaptureArgv returns the argv of the capture of Requirement n: the tests that name it, in FailingPackage.
func CaptureArgv(n int) []string {
	return []string{
		"scripts/in-devenv", "-c",
		fmt.Sprintf("go test -count=1 -v -run 'LeanR%02d' ./%s/... ./internal/holder/...", n, FailingPackage),
	}
}

// JudgeReason returns the reason the judge gave earlier judged run k of Requirement n's item: a run that showed no
// test of the conclusion, of the length real reasons have.
func JudgeReason(n, k int) string {
	return fmt.Sprintf("Run %d of R%d: the log shows ok lines for %s and internal/holder but no === RUN line of a "+
		"test whose name contains LeanR%02d, so the capture ran no test the conclusion names; the conclusion asks for "+
		"passing tests that kill a pane during a restart, and none ran. A command that names those tests is needed.",
		k, n, FailingPackage, n)
}
