package stepmcp

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// The parts design_stage reads. The list parts give one line per item; choice gives the chosen approach; step, report,
// item, question, approach, line and delegation give one item each.
const (
	stagePartSteps       = "steps"
	stagePartPasses      = "passes"
	stagePartLedger      = "ledger"
	stagePartQuestions   = "questions"
	stagePartApproaches  = "approaches"
	stagePartLog         = "log"
	stagePartDelegations = "delegations"
	stagePartChoice      = "choice"
	stagePartStep        = "step"
	stagePartReport      = "report"
	stagePartItem        = "item"
	stagePartQuestion    = "question"
	stagePartApproach    = "approach"
	stagePartLine        = "line"
	stagePartDelegation  = "delegation"
)

// stagePartNames names the parts design_stage accepts, in the order its refusal of an unknown part lists them.
const stagePartNames = "steps, passes, ledger, questions, approaches, log, delegations, choice, step, report, item, " +
	"question, approach, line, delegation"

// The labels of the lists that open narrows, which a page's first line and the summary's sections name them by.
const (
	stageRunningSteps        = "running steps"
	stageOpenItems           = "open items"
	stageUnansweredQuestions = "unanswered questions"
)

// The words of a stage's records that design_stage reads: the kinds of a steelman pass's step, the disposition of a
// ledger item no one has disposed of, and a closure pass's word on an item its revision does not resolve.
const (
	stageKindDiscovery    = "discovery"
	stageKindClosure      = "closure"
	stageDispositionOpen  = "open"
	stageWordNotSatisfied = "not_satisfied"
)

// The states a question's line names: unanswered, answered, or closed by an accept that left it open.
const (
	stageQuestionUnanswered = "unanswered"
	stageQuestionAnswered   = "answered"
	stageQuestionClosed     = "closed_by_accept"
)

// checkDesignStageArgs refuses the arguments of design_stage that no read can answer: an empty design, a part that is
// not one of stagePartNames, a step, item, question, seq or open given with a part that does not take it, a one-item
// part without its item, a question or seq that is negative, offset or limit with no part, and a negative offset or
// limit. It runs before the stage is read.
func checkDesignStageArgs(args designStageArgs) error {
	if err := requireString("design", args.Design); err != nil {
		return err
	}
	if args.Part != "" && !isStagePart(args.Part) {
		return fmt.Errorf("part: unknown part %q, want one of %s", args.Part, stagePartNames)
	}
	if err := checkStageKeys(args); err != nil {
		return err
	}
	if err := checkStageItems(args); err != nil {
		return err
	}
	return checkPageArgs(args.Part, pageArgs{offset: args.Offset, limit: args.Limit})
}

// isStagePart reports whether part is one of the parts design_stage reads.
func isStagePart(part string) bool {
	switch part {
	case stagePartSteps, stagePartPasses, stagePartLedger, stagePartQuestions, stagePartApproaches, stagePartLog,
		stagePartDelegations, stagePartChoice, stagePartStep, stagePartReport, stagePartItem, stagePartQuestion,
		stagePartApproach, stagePartLine, stagePartDelegation:
		return true
	}
	return false
}

// checkStageKeys refuses a step, item, question, seq or open given with a part that does not take it, and a question
// or seq that is negative.
func checkStageKeys(args designStageArgs) error {
	switch {
	case args.Question < 0:
		return fmt.Errorf("question %d is not a positive integer", args.Question)
	case args.Seq < 0:
		return fmt.Errorf("seq %d is not a positive integer", args.Seq)
	case args.Step != "" && args.Part != stagePartStep && args.Part != stagePartReport:
		return needsPart("step", "step or report", args.Part)
	case args.Item != "" && args.Part != stagePartItem:
		return needsPart("item", stagePartItem, args.Part)
	case args.Question != 0 && args.Part != stagePartQuestion:
		return needsPart("question", stagePartQuestion, args.Part)
	case args.Seq != 0 && !isStageSeqPart(args.Part):
		return needsPart("seq", "approach, line or delegation", args.Part)
	case args.Open && !isStageOpenPart(args.Part):
		return needsPart("open", "steps, ledger or questions", args.Part)
	}
	return nil
}

// isStageSeqPart reports whether part reads one item by its seq: an approach, a log line or a delegation.
func isStageSeqPart(part string) bool {
	return part == stagePartApproach || part == stagePartLine || part == stagePartDelegation
}

// isStageOpenPart reports whether part is a list that open narrows: the steps, the ledger or the questions.
func isStageOpenPart(part string) bool {
	return part == stagePartSteps || part == stagePartLedger || part == stagePartQuestions
}

// checkStageItems refuses a one-item part that lacks its item.
func checkStageItems(args designStageArgs) error {
	switch {
	case (args.Part == stagePartStep || args.Part == stagePartReport) && args.Step == "":
		return fmt.Errorf("part %s needs step, a step's id as part steps lists it", args.Part)
	case args.Part == stagePartItem && args.Item == "":
		return errors.New("part item needs item, such as S2")
	case args.Part == stagePartQuestion && args.Question == 0:
		return errors.New("part question needs question, such as 3")
	case isStageSeqPart(args.Part) && args.Seq == 0:
		return fmt.Errorf("part %s needs seq, such as 2", args.Part)
	}
	return nil
}

// designStageText returns the text design_stage answers with for args, which checkDesignStageArgs has accepted: the
// one-screen summary of stage when args names no part, and else the text of that part.
func designStageText(args designStageArgs, stage *v1.DesignStage) (string, error) {
	if args.Part == "" {
		return stageSummary(stage)
	}
	return stagePartText(args, stage)
}

// stagePartText returns the text of the part args names, paged as its kind pages. With open, steps lists the running
// steps, ledger the open items and questions the unanswered ones, and the page's first line names them so.
func stagePartText(args designStageArgs, stage *v1.DesignStage) (string, error) {
	paged := pageArgs{offset: args.Offset, limit: args.Limit}
	switch args.Part {
	case stagePartSteps:
		if args.Open {
			return pageList(stageRunningSteps, mapItems(runningSteps(stage.GetSteps()), stageStepItem), paged), nil
		}
		return pageList(stagePartSteps, mapItems(stage.GetSteps(), stageStepItem), paged), nil
	case stagePartPasses:
		return pageList(stagePartPasses, stagePassItems(stage), paged), nil
	case stagePartLedger:
		if args.Open {
			return pageList(stageOpenItems, mapItems(openItems(stage.GetLedger()), ledgerItemLine), paged), nil
		}
		return pageList(stagePartLedger, mapItems(stage.GetLedger(), ledgerItemLine), paged), nil
	case stagePartQuestions:
		if args.Open {
			lines := mapItems(unansweredQuestions(stage.GetQuestions()), stageQuestionItem)
			return pageList(stageUnansweredQuestions, lines, paged), nil
		}
		return pageList(stagePartQuestions, mapItems(stage.GetQuestions(), stageQuestionItem), paged), nil
	case stagePartApproaches:
		chosen := stage.GetChoice().GetApproach()
		lines := mapItems(stage.GetApproaches(), func(approach *v1.StageApproach) string {
			return approachItem(approach, chosen)
		})
		return pageList(stagePartApproaches, lines, paged), nil
	case stagePartLog:
		return pageList(stagePartLog, mapItems(stage.GetLog(), logItem), paged), nil
	case stagePartDelegations:
		return pageList(stagePartDelegations, mapItems(stage.GetDelegations(), delegationItem), paged), nil
	case stagePartChoice:
		text, err := choiceText(stage.GetChoice())
		if err != nil {
			return "", err
		}
		return pageText(stagePartChoice, text, paged), nil
	default: // The part reads one item: checkDesignStageArgs accepts no other part here.
		return stageItemText(args, stage, paged)
	}
}

// stageItemText returns the text of the one item args names: a step's record or its report, a ledger item, a
// question, an approach, a log line or a delegation. An item the stage lacks is an error.
func stageItemText(args designStageArgs, stage *v1.DesignStage, paged pageArgs) (string, error) {
	switch args.Part {
	case stagePartStep, stagePartReport:
		step, ok := stepNamed(stage.GetSteps(), args.Step)
		if !ok {
			return "", fmt.Errorf("step: no step %s in design %s", args.Step, args.Design)
		}
		if args.Part == stagePartReport {
			return pageText(stagePartReport, step.GetReport(), paged), nil
		}
		return pageItem(stagePartStep, stepRecord(step), paged)
	case stagePartItem:
		item, ok := itemNamed(stage.GetLedger(), args.Item)
		if !ok {
			return "", fmt.Errorf("item: no ledger item %s in design %s", args.Item, args.Design)
		}
		return pageItem(stagePartItem, item, paged)
	case stagePartQuestion:
		question, ok := numbered(stage.GetQuestions(), args.Question, (*v1.StageQuestion).GetId)
		if !ok {
			return "", fmt.Errorf("question: no question %d in design %s", args.Question, args.Design)
		}
		return pageItem(stagePartQuestion, question, paged)
	case stagePartApproach:
		approach, ok := numbered(stage.GetApproaches(), args.Seq, (*v1.StageApproach).GetSeq)
		if !ok {
			return "", fmt.Errorf("seq: no approach %d in design %s", args.Seq, args.Design)
		}
		return pageItem(stagePartApproach, approach, paged)
	case stagePartLine:
		line, ok := numbered(stage.GetLog(), args.Seq, (*v1.StageLogLine).GetSeq)
		if !ok {
			return "", fmt.Errorf("seq: no log line %d in design %s", args.Seq, args.Design)
		}
		return pageItem(stagePartLine, line, paged)
	default: // The part is delegation: checkDesignStageArgs accepts no other part here.
		delegation, ok := numbered(stage.GetDelegations(), args.Seq, (*v1.StageDelegation).GetSeq)
		if !ok {
			return "", fmt.Errorf("seq: no delegation %d in design %s", args.Seq, args.Design)
		}
		return pageItem(stagePartDelegation, delegation, paged)
	}
}

// stepNamed returns the step of steps whose id is id, and whether there is one.
func stepNamed(steps []*v1.StageStep, id string) (*v1.StageStep, bool) {
	i := slices.IndexFunc(steps, func(step *v1.StageStep) bool { return step.GetStep() == id })
	if i < 0 {
		return nil, false
	}
	return steps[i], true
}

// numbered returns the item of items whose number, as number reads it, is want, and whether there is one.
func numbered[Item any](items []Item, want int64, number func(Item) int64) (Item, bool) {
	for _, item := range items {
		if number(item) == want {
			return item, true
		}
	}
	var none Item
	return none, false
}

// stepRecord returns the record part step gives: step without its report, which part report reads. A steelman pass
// keeps its typed return, so the record holds the pass whole.
func stepRecord(step *v1.StageStep) *v1.StageStep {
	record := &v1.StageStep{}
	proto.Merge(record, step)
	record.Report = ""
	return record
}

// choiceText is the text of the choice part: the choice as indented protobuf JSON, empty when it is unset.
func choiceText(choice *v1.StageChoice) (string, error) {
	if choice == nil {
		return "", nil
	}
	return indentedJSON(choice)
}

// runningSteps returns the steps that have not ended, in order.
func runningSteps(steps []*v1.StageStep) []*v1.StageStep {
	var running []*v1.StageStep
	for _, step := range steps {
		if step.GetEnded() == 0 {
			running = append(running, step)
		}
	}
	return running
}

// openItems returns the ledger items whose disposition is open, in order.
func openItems(ledger []*v1.StageLedgerItem) []*v1.StageLedgerItem {
	var open []*v1.StageLedgerItem
	for _, item := range ledger {
		if item.GetDisposition() == stageDispositionOpen {
			open = append(open, item)
		}
	}
	return open
}

// unansweredQuestions returns the questions that have no answer and that no accept closed, in order.
func unansweredQuestions(questions []*v1.StageQuestion) []*v1.StageQuestion {
	var unanswered []*v1.StageQuestion
	for _, question := range questions {
		if questionState(question) == stageQuestionUnanswered {
			unanswered = append(unanswered, question)
		}
	}
	return unanswered
}

// questionState returns the state a question's line names: closed_by_accept for one an accept closed, answered for
// one with an answer, and else unanswered.
func questionState(question *v1.StageQuestion) string {
	switch {
	case question.GetClosedByAccept():
		return stageQuestionClosed
	case question.GetAnswered() != 0:
		return stageQuestionAnswered
	default:
		return stageQuestionUnanswered
	}
}

// isPass reports whether step is a steelman pass: a discovery or a closure step.
func isPass(step *v1.StageStep) bool {
	return step.GetKind() == stageKindDiscovery || step.GetKind() == stageKindClosure
}

// stageStepItem returns the line of a step: its id, kind and status, a pass's verdict and, once the pass has ended,
// whether it counted, and the size of its report when it has one, then its subject.
func stageStepItem(step *v1.StageStep) string {
	fields := []string{step.GetStep(), step.GetKind(), step.GetStatus(), step.GetVerdict()}
	if isPass(step) && step.GetEnded() != 0 {
		if step.GetCounted() {
			fields = append(fields, "counted")
		} else {
			fields = append(fields, "uncounted")
		}
	}
	if size := len(step.GetReport()); size > 0 {
		fields = append(fields, fmt.Sprintf("report %d bytes", size))
	}
	return itemLine(fields, step.GetSubject())
}

// passCounts returns the item counts of a pass's kept return: a discovery pass's findings, or a closure pass's words,
// those of them that are not_satisfied, and its concerns. A pass that kept no typed return has none.
func passCounts(step *v1.StageStep) string {
	ret := step.GetSteelman()
	if ret == nil {
		return ""
	}
	if step.GetKind() == stageKindDiscovery {
		return fmt.Sprintf("findings %d", len(ret.GetFindings()))
	}
	unsatisfied := 0
	for _, word := range ret.GetLedger() {
		if word.GetWord() == stageWordNotSatisfied {
			unsatisfied++
		}
	}
	return fmt.Sprintf("words %d, not satisfied %d, concerns %d",
		len(ret.GetLedger()), unsatisfied, len(ret.GetConcerns()))
}

// contractPasses is the counted passes of one contract or draft of a design, each kind in step order.
type contractPasses struct {
	contract    string
	discoveries []*v1.StageStep
	closures    []*v1.StageStep
}

// passesByContract returns the counted passes of each contract and draft of stage, in the order the stage gives its
// contracts. A pass id the stage's steps lack is left out.
func passesByContract(stage *v1.DesignStage) []contractPasses {
	steps := stage.GetSteps()
	stepsOf := func(ids []string) []*v1.StageStep {
		var found []*v1.StageStep
		for _, id := range ids {
			if step, ok := stepNamed(steps, id); ok {
				found = append(found, step)
			}
		}
		return found
	}
	passes := make([]contractPasses, 0, len(stage.GetContractPasses()))
	for _, entry := range stage.GetContractPasses() {
		passes = append(passes, contractPasses{
			contract:    entry.GetContract(),
			discoveries: stepsOf(entry.GetDiscoveries()),
			closures:    stepsOf(entry.GetClosures()),
		})
	}
	return passes
}

// stagePassItems returns the lines of the passes part: for each contract and draft, a line per counted pass, the
// discoveries and then the closures, as its contract, the pass's step id, kind and verdict, then its item counts. A
// contract with no counted pass has one line that says so.
func stagePassItems(stage *v1.DesignStage) []string {
	var lines []string
	for _, entry := range passesByContract(stage) {
		if len(entry.discoveries)+len(entry.closures) == 0 {
			lines = append(lines, itemLine([]string{entry.contract}, "no counted pass"))
			continue
		}
		for _, step := range slices.Concat(entry.discoveries, entry.closures) {
			fields := []string{entry.contract, step.GetStep(), step.GetKind(), step.GetVerdict()}
			lines = append(lines, itemLine(fields, passCounts(step)))
		}
	}
	return lines
}

// ledgerItemLine returns the line of a ledger item: its id, disposition and origin, the contract or contract element
// it names, closure's word on it and whether the owner accepted it open, then its impact.
func ledgerItemLine(item *v1.StageLedgerItem) string {
	fields := []string{item.GetId(), item.GetDisposition(), item.GetOrigin(), item.GetContract(), item.GetClosureWord()}
	if item.GetFrozen() {
		fields = append(fields, "accepted open")
	}
	return itemLine(fields, item.GetImpact())
}

// stageQuestionItem returns the line of a question: Q and its id, its state, the contract it names and the ledger item
// it was raised for, then its text.
func stageQuestionItem(question *v1.StageQuestion) string {
	fields := []string{"Q" + strconv.FormatInt(question.GetId(), 10), questionState(question), question.GetContract()}
	if finding := question.GetFinding(); finding != "" {
		fields = append(fields, "for", finding)
	}
	return itemLine(fields, question.GetText())
}

// approachItem returns the line of an approach: its seq, whether the planner recommends it and whether it is the one
// chosen, the approach whose seq is chosen, then its name.
func approachItem(approach *v1.StageApproach, chosen int64) string {
	fields := []string{strconv.FormatInt(approach.GetSeq(), 10)}
	if approach.GetRecommended() {
		fields = append(fields, "recommended")
	}
	if chosen != 0 && approach.GetSeq() == chosen {
		fields = append(fields, "chosen")
	}
	return itemLine(fields, approach.GetName())
}

// logItem returns the line of a log line: its seq, what was done and the ids it touched, then its words.
func logItem(line *v1.StageLogLine) string {
	fields := []string{strconv.FormatInt(line.GetSeq(), 10), line.GetWhat(), strings.Join(line.GetIds(), ",")}
	return itemLine(fields, line.GetWords())
}

// delegationItem returns the line of a delegation: its seq, the kinds of decision it covers and the count of the
// decisions made under it, then the owner's message.
func delegationItem(delegation *v1.StageDelegation) string {
	fields := []string{
		strconv.FormatInt(delegation.GetSeq(), 10),
		strings.Join(delegation.GetKinds(), ","),
		fmt.Sprintf("decisions %d", len(delegation.GetDecisions())),
	}
	return itemLine(fields, delegation.GetMessage())
}
