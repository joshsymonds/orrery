package stepmcp

import (
	"fmt"
	"slices"
	"strings"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// stageSummaryBytesCap is the most bytes of the stage summary.
const stageSummaryBytesCap = 6000

// stageSummaryHint is the last line of the stage summary: how to read one part of the stage, and one item of it.
const stageSummaryHint = "Read a part with part. One step: part step with step, and its report: part report with " +
	"step. One ledger item: part item with item. One question: part question with question."

// summaryList is one list of the stage summary: its header, which counts what the list holds, the line of each item,
// and the read that lists every item, which the summary names when it leaves lines out.
type summaryList struct {
	header string
	lines  []string
	rest   string
}

// stageSummary returns the one-screen text summary of stage, which design_stage answers in place of the stage. It
// names the design and whether its ledger is frozen, then gives four lists: the steps, the running ones first and then
// the ended ones, each newest first; each contract and draft with its counted passes; the open ledger items; and the
// unanswered questions. It ends with each part's item count and byte size and the hint. The lists share the bytes
// stageSummaryBytesCap leaves after the other lines: each has a quarter of them and what the lists before it did not
// use, and a list that does not fit ends with a line that counts the lines left out and names the read that lists
// them. A summary that is still longer is cut to stageSummaryBytesCap bytes.
func stageSummary(stage *v1.DesignStage) (string, error) {
	lists := stageSummaryLists(stage)
	head := []string{
		"design " + capRunes(stage.GetDesign(), summaryTitleCap),
		"ledger frozen: " + yesNo(stage.GetFrozen()),
	}
	parts, err := stagePartLines(stage)
	if err != nil {
		return "", err
	}
	tail := append(append([]string{"parts:"}, parts...), stageSummaryHint)
	// The headers sit between the head and the tail, each joined to the line before it by a newline, and one more
	// newline joins the tail: those bytes come out of the room with the headers' own.
	room := stageSummaryBytesCap - len(strings.Join(head, "\n")) - len(strings.Join(tail, "\n")) - len("\n")
	for _, list := range lists {
		room -= len("\n") + len(list.header)
	}
	share := max(room, 0) / len(lists)
	lines := head
	unused := 0
	for _, list := range lists {
		kept, size := fitLines(list.lines, share+unused, list.rest)
		unused += share - size
		lines = append(append(lines, list.header), kept...)
	}
	return capBytes(strings.Join(append(lines, tail...), "\n"), stageSummaryBytesCap), nil
}

// stageSummaryLists returns the four lists of the stage summary, in order: the steps, the contracts with their
// counted passes, the open ledger items and the unanswered questions.
func stageSummaryLists(stage *v1.DesignStage) []summaryList {
	steps := stage.GetSteps()
	contracts := passesByContract(stage)
	open := openItems(stage.GetLedger())
	unanswered := unansweredQuestions(stage.GetQuestions())
	return []summaryList{
		{
			header: stepsHeader(steps),
			lines:  mapItems(newestSteps(steps), stageStepItem),
			rest:   "part steps lists every step",
		},
		{
			header: fmt.Sprintf("contracts: %d", len(contracts)),
			lines:  mapItems(contracts, contractLine),
			rest:   "part passes lists every counted pass",
		},
		{
			header: fmt.Sprintf("%s: %d of %d", stageOpenItems, len(open), len(stage.GetLedger())),
			lines:  mapItems(open, ledgerItemLine),
			rest:   "part ledger with open lists them",
		},
		{
			header: fmt.Sprintf("%s: %d of %d", stageUnansweredQuestions, len(unanswered), len(stage.GetQuestions())),
			lines:  mapItems(unanswered, stageQuestionItem),
			rest:   "part questions with open lists them",
		},
	}
}

// fitLines returns the lines of lines that fit in room bytes, in order and each indented, and the bytes they take.
// The bytes of a line count with the newline that joins it to the line before, and with the line that counts the
// lines left out after it, which is written last when any are left out, even when room is too small for it.
func fitLines(lines []string, room int, rest string) ([]string, int) {
	kept := make([]string, 0, len(lines))
	size := 0
	for i, line := range lines {
		line = "  " + line
		next := size + len("\n") + len(line)
		if left := len(lines) - i - 1; left > 0 {
			next += len("\n") + len(leftOutLine(left, rest))
		}
		if next > room {
			break
		}
		kept = append(kept, line)
		size += len("\n") + len(line)
	}
	if left := len(lines) - len(kept); left > 0 {
		last := leftOutLine(left, rest)
		kept = append(kept, last)
		size += len("\n") + len(last)
	}
	return kept, size
}

// leftOutLine returns the line counting the lines a list of the stage summary leaves out, left of them, with the read
// that lists them.
func leftOutLine(left int, rest string) string {
	return fmt.Sprintf("  and %d more: %s", left, rest)
}

// stepsHeader returns the header of the summary's steps: the step count, the count of each kind in kind-name order,
// and the count of the steps that are running.
func stepsHeader(steps []*v1.StageStep) string {
	if len(steps) == 0 {
		return "steps: 0"
	}
	kinds := mapItems(steps, (*v1.StageStep).GetKind)
	return fmt.Sprintf("%s, running %d", countsLine("steps", kinds), len(runningSteps(steps)))
}

// newestSteps returns steps in the order the summary lists them: the running steps, then the ended ones, each newest
// first.
func newestSteps(steps []*v1.StageStep) []*v1.StageStep {
	var running, ended []*v1.StageStep
	for _, step := range slices.Backward(steps) {
		if step.GetEnded() == 0 {
			running = append(running, step)
		} else {
			ended = append(ended, step)
		}
	}
	return slices.Concat(running, ended)
}

// contractLine returns the summary's line of one contract or draft: its id, then its counted discoveries and its
// counted closures, each as kindPasses writes them.
func contractLine(entry contractPasses) string {
	return fmt.Sprintf("%s: %s; %s", entry.contract,
		kindPasses("discoveries", entry.discoveries), kindPasses("closures", entry.closures))
}

// kindPasses returns the counted passes of one kind as the summary writes them: name and their count, then in
// parentheses the newest pass, as its step id and verdict, and its item counts. With no pass it is name and 0.
func kindPasses(name string, passes []*v1.StageStep) string {
	if len(passes) == 0 {
		return name + " 0"
	}
	newest := passes[len(passes)-1]
	detail := []string{
		strings.Join(nonEmpty([]string{"newest", newest.GetStep(), newest.GetVerdict()}), " "),
		passCounts(newest),
	}
	return fmt.Sprintf("%s %d (%s)", name, len(passes), strings.Join(nonEmpty(detail), ", "))
}

// stagePartLines returns the summary's line of each list part of stage and of its choice, in the order steps, passes,
// ledger, questions, approaches, log, delegations and choice. A list part has one item per entry, and its bytes are
// the sum of its items' compact protobuf JSON. Passes has one item per line of the passes part, and its bytes are
// those lines'. Choice has one item when it is set, and its bytes are its text's.
func stagePartLines(stage *v1.DesignStage) ([]string, error) {
	steps, err := compactBytes(stage.GetSteps())
	if err != nil {
		return nil, err
	}
	ledger, err := compactBytes(stage.GetLedger())
	if err != nil {
		return nil, err
	}
	questions, err := compactBytes(stage.GetQuestions())
	if err != nil {
		return nil, err
	}
	approaches, err := compactBytes(stage.GetApproaches())
	if err != nil {
		return nil, err
	}
	logged, err := compactBytes(stage.GetLog())
	if err != nil {
		return nil, err
	}
	delegations, err := compactBytes(stage.GetDelegations())
	if err != nil {
		return nil, err
	}
	choice, err := choiceText(stage.GetChoice())
	if err != nil {
		return nil, err
	}
	passes := stagePassItems(stage)
	return []string{
		partLine(stagePartSteps, len(stage.GetSteps()), steps),
		partLine(stagePartPasses, len(passes), len(strings.Join(passes, "\n"))),
		partLine(stagePartLedger, len(stage.GetLedger()), ledger),
		partLine(stagePartQuestions, len(stage.GetQuestions()), questions),
		partLine(stagePartApproaches, len(stage.GetApproaches()), approaches),
		partLine(stagePartLog, len(stage.GetLog()), logged),
		partLine(stagePartDelegations, len(stage.GetDelegations()), delegations),
		partLine(stagePartChoice, setItems(stage.GetChoice() != nil), len(choice)),
	}, nil
}
