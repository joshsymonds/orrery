package stepmcp

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// List parts give one line per item, text parts give their text and singular parts give one item as protobuf JSON.
const (
	partTasks        = "tasks"
	partTurns        = "turns"
	partDecisions    = "decisions"
	partQuestions    = "questions"
	partRequirements = "requirements"
	partAmendments   = "amendments"
	partHistory      = "history"
	partContract     = "contract"
	partWorkflow     = "workflow"
	partReport       = "report"
	partReleases     = "releases"
	partTask         = "task"
	partQuestion     = "question"
	partDecision     = "decision"
	partTurn         = "turn"
	partRequirement  = "requirement"
	partAmendment    = "amendment"
)

// epicPartNames names the parts change_get accepts, in the order its refusal of an unknown part lists them.
const epicPartNames = "tasks, turns, decisions, questions, requirements, amendments, history, contract, workflow, " +
	"report, releases, task, question, decision, turn, requirement, amendment or planner/<topic>"

// The limits of change_get and design_stage. A list part's limit counts items, and a text part's or an item's limit counts
// runes; an absent or zero limit is the default of the part's kind. itemTextCap is the rune cap of an item line's text.
const (
	listLimitDefault = 50
	textLimitDefault = 8000
	itemTextCap      = 120
)

// checkEpicGetArgs refuses unknown parts, missing or mismatched item keys and invalid pages before reading the epic.
func checkEpicGetArgs(args epicGetArgs, localGuide bool) error {
	if args.Part != "" && !localGuide && !isEpicPart(args.Part) {
		return fmt.Errorf("part: unknown part %q, want one of %s", args.Part, epicPartNames)
	}
	if err := checkItemArgs(args); err != nil {
		return err
	}
	return checkPageArgs(args.Part, pageArgs{offset: args.Offset, limit: args.Limit})
}

// checkPageArgs refuses the offset and limit no read of part can answer: either given with no part, and a negative one.
func checkPageArgs(part string, paged pageArgs) error {
	if part == "" {
		if paged.offset != nil {
			return errors.New("offset needs a part")
		}
		if paged.limit != nil {
			return errors.New("limit needs a part")
		}
		return nil
	}
	if paged.offset != nil && *paged.offset < 0 {
		return errors.New("offset must not be negative")
	}
	if paged.limit != nil && *paged.limit < 0 {
		return errors.New("limit must not be negative")
	}
	return nil
}

// checkItemArgs requires exactly the key matching a single-item part, and a positive integer for turn.
func checkItemArgs(args epicGetArgs) error {
	var missing string
	for _, item := range []struct{ part, key, example string }{
		{partTask, args.Task, "T3"},
		{partQuestion, args.Question, "Q2"},
		{partDecision, args.Decision, "DL3"},
		{partTurn, args.Turn, "3"},
		{partRequirement, args.Requirement, "R2"},
		{partAmendment, args.Amendment, "A2"},
	} {
		if item.key != "" && args.Part != item.part {
			return needsPart(item.part, item.part, args.Part)
		}
		if item.key == "" && args.Part == item.part {
			missing = item.example
		}
	}
	if missing != "" {
		return fmt.Errorf("part %s needs %s, such as %s", args.Part, args.Part, missing)
	}
	if args.Part == partTurn {
		if _, err := turnSeq(args.Turn); err != nil {
			return err
		}
	}
	return nil
}

// turnSeq returns the number turn names, which is a positive integer, and an error naming turn when it is not one.
func turnSeq(turn string) (int64, error) {
	seq, err := strconv.ParseInt(turn, 10, 64)
	if err != nil || seq < 1 {
		return 0, fmt.Errorf("turn %q is not a positive integer", turn)
	}
	return seq, nil
}

// needsPart refuses a key given to a part other than want. An empty part means the call names no part.
func needsPart(key, want, part string) error {
	if part == "" {
		return fmt.Errorf("%s needs part %s", key, want)
	}
	return fmt.Errorf("%s needs part %s, not part %s", key, want, part)
}

// isEpicPart reports whether part is one of the parts change_get reads.
func isEpicPart(part string) bool {
	switch part {
	case partTasks, partTurns, partDecisions, partQuestions, partRequirements, partAmendments, partHistory,
		partReleases, partContract, partWorkflow, partReport, partTask, partQuestion, partDecision, partTurn, partRequirement, partAmendment:
		return true
	}
	return false
}

// epicGetText returns the text change_get answers with for args, which checkEpicGetArgs has accepted: the one-screen
// summary of epic when args names no part, and else the text of that part.
func epicGetText(args epicGetArgs, epic *v1.StoredEpic) (string, error) {
	if args.Part == "" {
		return epicSummary(epic)
	}
	return epicPartText(args, epic)
}

// epicPartText returns the page of the part args names. An item the epic lacks is an error.
func epicPartText(args epicGetArgs, epic *v1.StoredEpic) (string, error) {
	paged := pageArgs{offset: args.Offset, limit: args.Limit}
	switch args.Part {
	case partTasks:
		return taskListPage(epic, paged), nil
	case partTurns:
		return pageList(partTurns, mapItems(epic.GetTurns(), turnItem), paged), nil
	case partDecisions:
		return pageList(partDecisions, mapItems(epic.GetDecisions(), decisionItem), paged), nil
	case partQuestions:
		return pageList(partQuestions, mapItems(epic.GetQuestions(), questionItem), paged), nil
	case partRequirements:
		return pageList(partRequirements, mapItems(epic.GetContract().GetRequirements(), requirementItem), paged), nil
	case partAmendments:
		return pageList(partAmendments, mapItems(epic.GetAmendments(), amendmentItem), paged), nil
	case partHistory:
		lines := slices.Concat(mapItems(epic.GetTriggers(), triggerItem), mapItems(epic.GetTells(), tellItem))
		return pageList(partHistory, lines, paged), nil
	case partContract:
		text, err := contractText(epic.GetContract())
		if err != nil {
			return "", err
		}
		return pageText(partContract, text, paged), nil
	case partWorkflow:
		return pageText(partWorkflow, workflowText(epic.GetWorkflow()), paged), nil
	case partReleases:
		return releasePage(epic.GetReleases(), paged)
	case partReport:
		text, err := reportText(epic.GetReport())
		if err != nil {
			return "", err
		}
		return pageText(partReport, text, paged), nil
	default:
		return itemPartText(args, epic)
	}
}

func taskListPage(epic *v1.StoredEpic, paged pageArgs) string {
	page := pageList(partTasks, mapItems(epic.GetTasks(), taskItem), paged)
	if epic.GetTaskCandidate() != "" || epic.GetStoredBase() != "" {
		page = fmt.Sprintf(
			"candidate %s, stored base %s\n%s",
			cmp.Or(epic.GetTaskCandidate(), "none"),
			cmp.Or(epic.GetStoredBase(), "none"),
			page,
		)
	}
	return page
}

// itemPartText returns one item as paged protobuf JSON, including the entire evidence spec when present.
func itemPartText(args epicGetArgs, epic *v1.StoredEpic) (string, error) {
	paged := pageArgs{offset: args.Offset, limit: args.Limit}
	switch args.Part {
	case partTask:
		return namedItemPage(args, epic.GetTasks(), args.Task, paged)
	case partDecision:
		return namedItemPage(args, epic.GetDecisions(), args.Decision, paged)
	case partRequirement:
		return namedItemPage(args, epic.GetContract().GetRequirements(), args.Requirement, paged)
	case partAmendment:
		for _, amendment := range epic.GetAmendments() {
			if fmt.Sprintf("A%d", amendment.GetSeq()) == args.Amendment {
				return pageItem(partAmendment, amendment, paged)
			}
		}
		return "", fmt.Errorf("amendment: no amendment %s in epic %s", args.Amendment, args.ID)
	case partTurn:
		seq, err := turnSeq(args.Turn)
		if err != nil {
			return "", err
		}
		turn, ok := turnNamed(epic.GetTurns(), seq)
		if !ok {
			return "", fmt.Errorf("turn: no turn %d in epic %s", seq, args.ID)
		}
		return pageItem(partTurn, turn, paged)
	default: // checkEpicGetArgs accepts only question here.
		return namedItemPage(args, epic.GetQuestions(), args.Question, paged)
	}
}

// namedItemPage looks up an item by its exact stored id and pages only that item.
func namedItemPage[Item interface {
	proto.Message
	GetId() string
}](args epicGetArgs, items []Item, id string, paged pageArgs) (string, error) {
	item, ok := itemNamed(items, id)
	if !ok {
		return "", fmt.Errorf("%s: no %s %s in epic %s", args.Part, args.Part, id, args.ID)
	}
	return pageItem(args.Part, item, paged)
}

// itemNamed returns the item of items whose id is id, and whether there is one.
func itemNamed[Item interface{ GetId() string }](items []Item, id string) (Item, bool) {
	for _, item := range items {
		if item.GetId() == id {
			return item, true
		}
	}
	var none Item
	return none, false
}

// turnNamed returns the turn of turns whose seq is seq, and whether there is one.
func turnNamed(turns []*v1.EpicTurn, seq int64) (*v1.EpicTurn, bool) {
	i := slices.IndexFunc(turns, func(turn *v1.EpicTurn) bool { return turn.GetSeq() == seq })
	if i < 0 {
		return nil, false
	}
	return turns[i], true
}

// pageItem returns the protobuf JSON of item, paged as the text of part is.
func pageItem(part string, item proto.Message, paged pageArgs) (string, error) {
	text, err := indentedJSON(item)
	if err != nil {
		return "", err
	}
	return pageText(part, text, paged), nil
}

// pageArgs is the offset and limit a read of a part was called with, each nil when the call gave none.
type pageArgs struct {
	offset *int
	limit  *int
}

// page is the offset and limit of one read of a part: the first item or rune read, and how many.
type page struct {
	offset int
	limit  int
}

// pageOf returns the page args asks for, where an absent or zero limit is defaultLimit.
func pageOf(args pageArgs, defaultLimit int) page {
	paged := page{limit: defaultLimit}
	if args.offset != nil {
		paged.offset = *args.offset
	}
	if args.limit != nil && *args.limit != 0 {
		paged.limit = *args.limit
	}
	return paged
}

// pageList returns the page of a list part: its header, which names the items the page holds and the offset it starts
// at, then the lines of those items. When items remain past the page, its last line names the offset that continues.
func pageList(part string, items []string, args pageArgs) string {
	paged := pageOf(args, listLimitDefault)
	start := min(paged.offset, len(items))
	end := start + min(paged.limit, len(items)-start)
	lines := make([]string, 0, end-start+2)
	lines = append(lines, fmt.Sprintf("%s: %d of %d from offset %d", part, end-start, len(items), paged.offset))
	lines = append(lines, items[start:end]...)
	if end < len(items) {
		lines = append(lines, fmt.Sprintf("offset %d continues", end))
	}
	return strings.Join(lines, "\n")
}

// pageText returns the page of a text part or an item: the runes of text from the offset, up to the limit. When text
// remains past them, a last line names the offset that continues. An empty text is none, and an offset at or past the
// end of a text is named as such.
func pageText(part, text string, args pageArgs) string {
	if text == "" {
		return part + ": none"
	}
	paged := pageOf(args, textLimitDefault)
	runes := []rune(text)
	total := len(runes)
	if paged.offset >= total {
		return fmt.Sprintf("%s: no text from offset %d of %d runes", part, paged.offset, total)
	}
	end := paged.offset + min(paged.limit, total-paged.offset)
	body := string(runes[paged.offset:end])
	if end < total {
		return fmt.Sprintf("%s\n… cut at rune %d of %d; offset %d continues", body, end, total, end)
	}
	return body
}

// mapItems returns the line of each item, in order.
func mapItems[Item any](items []Item, line func(Item) string) []string {
	lines := make([]string, 0, len(items))
	for _, item := range items {
		lines = append(lines, line(item))
	}
	return lines
}

// requirementItem indexes the contract without the capture or its output.
func requirementItem(requirement *v1.EpicRequirement) string {
	kind := cmp.Or(requirement.GetItem().GetKind(), requirement.GetKind())
	return itemLine([]string{requirement.GetId(), kind}, requirement.GetText())
}

// amendmentItem identifies an amendment and the Requirement it concerns without either evidence item.
func amendmentItem(amendment *v1.EpicAmendment) string {
	return itemLine([]string{fmt.Sprintf("A%d", amendment.GetSeq()), amendment.GetRequirement(), amendment.GetState()},
		amendment.GetReason())
}

// taskItem returns the line of a task: its id and status, then its title.
func taskItem(task *v1.EpicTask) string {
	fields := []string{task.GetId(), task.GetStatus()}
	if task.GetIntegrated() {
		fields = append(fields, "integrated")
	}
	if sha := task.GetComposedCommit(); sha != "" {
		fields = append(fields, "composed", sha)
	}
	return itemLine(fields, task.GetTitle())
}

// turnItem returns the line of a turn: turn, its seq, its state and its outcome, then the first line of its outline, or
// else of its reason.
func turnItem(turn *v1.EpicTurn) string {
	text := firstLine(turn.GetOutline())
	if text == "" {
		text = firstLine(turn.GetReason())
	}
	return itemLine([]string{"turn", strconv.FormatInt(turn.GetSeq(), 10), turn.GetState(), turn.GetOutcome()}, text)
}

// decisionItem returns the line of a decision: its id, and answers and its question when it answers one, then its text.
func decisionItem(decision *v1.EpicDecision) string {
	fields := []string{decision.GetId()}
	if question := decision.GetQuestion(); question != "" {
		fields = append(fields, "answers", question)
	}
	return itemLine(fields, decision.GetText())
}

// questionItem returns the line of a question: its id, its state and its label, then its text.
func questionItem(question *v1.EpicQuestion) string {
	return itemLine([]string{question.GetId(), question.GetState(), question.GetLabel()}, question.GetText())
}

// triggerItem returns the line of a trigger: trigger, its id and its state, then its cause.
func triggerItem(trigger *v1.EpicTrigger) string {
	return itemLine([]string{"trigger", trigger.GetId(), trigger.GetState()}, trigger.GetCause())
}

// tellItem returns the line of a tell: tell, its seq and whether it was told, then its text.
func tellItem(tell *v1.EpicTell) string {
	told := "untold"
	if tell.GetTold() {
		told = "told"
	}
	return itemLine([]string{"tell", strconv.FormatInt(tell.GetSeq(), 10), told}, tell.GetText())
}

// itemLine returns the line of an item: its fields that are not empty, then ": " and the first line of text, cut to
// itemTextCap runes, when that line is not empty.
func itemLine(fields []string, text string) string {
	line := strings.Join(nonEmpty(fields), " ")
	if first := capRunes(firstLine(text), itemTextCap); first != "" {
		line += ": " + first
	}
	return line
}

// nonEmpty returns the fields that are not empty.
func nonEmpty(fields []string) []string {
	kept := make([]string, 0, len(fields))
	for _, field := range fields {
		if field != "" {
			kept = append(kept, field)
		}
	}
	return kept
}

// firstLine returns text up to its first newline.
func firstLine(text string) string {
	first, _, _ := strings.Cut(text, "\n")
	return first
}

// releasePage exposes the destination checks on the same authorized Change read.
// Keep reviewer and planner records out of the response. A step can succeed
// on a queue receipt, so the reason must travel with its result.
func releasePage(runs []*v1.EpicReleaseRun, page pageArgs) (string, error) {
	type result struct {
		Part     string `json:"part"`
		Position int64  `json:"position"`
		Attempt  int64  `json:"attempt"`
		Head     string `json:"head"`
		Passed   bool   `json:"passed"`
		Reason   string `json:"reason"`
		Evidence string `json:"evidence"`
	}
	rows := make([]result, 0, len(runs))
	for _, r := range runs {
		if r.GetPart() == "release" || r.GetPart() == "named" {
			rows = append(
				rows,
				result{
					r.GetPart(),
					r.GetPosition(),
					r.GetAttempt(),
					r.GetHead(),
					r.GetPassed(),
					r.GetReason(),
					r.GetEvidence(),
				},
			)
		}
	}
	data, err := json.Marshal(rows)
	if err != nil {
		return "", fmt.Errorf("encode release results: %w", err)
	}
	return pageText(partReleases, string(data), page), nil
}
