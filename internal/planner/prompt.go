package planner

import (
	"cmp"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/taskspec"
)

//go:embed role.md
var roleText string

//go:embed question_calls.md
var callsRole string

//go:embed gaps.md
var gapsRole string

// Keep one source for both roles. Only paragraphs explicitly marked as recovery
// instructions can be left out of the creation turn.
//
//nolint:gochecknoglobals // Immutable renderings of the embedded role, shared by all turns.
var role, creationRole = plannerRoles()

func plannerRoles() (string, string) {
	const recovery = "<!-- recovery -->\n"
	var initial []string
	for paragraph := range strings.SplitSeq(roleText, "\n\n") {
		if !strings.HasPrefix(paragraph, recovery) {
			initial = append(initial, paragraph)
		}
	}
	return strings.ReplaceAll(roleText, recovery, ""), strings.Join(initial, "\n\n")
}

// What a section says when it has no lines, and the states a turn is read by.
const (
	none         = "None."
	questionOpen = "open"
	turnFailed   = "failed"
	turnFree     = "free"
)

// Held is what an epic holds when its planner turn is prompted. Wait is the standing wait the epic holds, and Waiting is set
// when it holds one. At is the time the turn is prompted, from which the Wait section gives the time left to the next
// check and the deadline. Gaps are the lines of the gap turns the turn was woken for, as GapHistory gives them. TaskChains
// is the history of each task park the epic's tasks hold, by task number, as Store.TaskParkHistory gives it.
// Declarations are the most recent gap judgments to reconsider.
// ImplementTimes is the wall time each task's implementer steps took, by task number, as the runner sums them. Known is
// the slice of the failure ledger the turn is shown, as Store.KnownFailures chose it, and KnownErr is set when that read
// failed, so the Known failures section states the failure in its place. Origin are the lines of the Origin section: how
// far origin's default branch is past the epic's base, as the turn read it, and a take main that has not ended
// (originLines). Writers is the selection guidance for eligible writer profiles.
type Held struct {
	Wait           store.Wait
	Waiting        bool
	At             time.Time
	Gaps           []string
	Declarations   []store.GapDeclaration
	TaskChains     map[int64]store.ParkHistory
	ImplementTimes map[int64]time.Duration
	Known          store.LedgerSlice
	KnownErr       error
	Origin         []string
	Writers        []string
}

// A turn claims all pending triggers together. Keep the full role for any other
// wake, a reclaimed creation trigger, or work already present when the turn reads it.
func (held Held) turnRole(epic store.ChangeRow, turn int64, triggers []store.EpicTrigger) string {
	if turn == 1 && len(triggers) == 1 && triggers[0].ID == "created" &&
		epic.Parked == "" && len(epic.Tasks) == 0 && len(epic.Questions) == 0 && !held.Waiting {
		return creationRole
	}
	return role
}

// Prompt renders the prompt of the planner turn turn of epic: the role text, then the reading section that names the
// step tool for the epic, then the contract, the decisions, the new notes, the open questions, the advice followed, the
// tasks, the plan shape of the tasks, the Requirements no live task claims, the Requirements read after release, the
// known failures, the evidence amendments, the Origin section when the turn read origin's default branch, the triggers,
// a standing wait or the wait that woke the turn, the gap turns the turn was woken for when there are any, the
// park chain when the epic holds a planner park, then one park chain headed with its task's number for each task that
// holds a park, the spent lines and the failed turns that ran before turn. epic is read after the turn is claimed, so
// its Turns include turn, and triggers are the triggers turn claimed. follows are the store's follow counts per label,
// spent are the spent lines of failed tasks (spentLines), held is what the epic holds (Held), and history is the
// history of the planner park the epic holds, the zero ParkHistory when it holds none. It returns an error when
// a gate cannot be encoded.
func Prompt(
	epic store.ChangeRow,
	turn int64,
	triggers []store.EpicTrigger,
	follows []store.LabelFollow,
	spent []SpentLine,
	held Held,
	history store.ParkHistory,
) (string, error) {
	var out strings.Builder
	fmt.Fprintln(&out, strings.TrimRight(held.turnRole(epic, turn, triggers), "\n"))
	fields := held.fields(epic, triggers)
	if fields.calls {
		fmt.Fprintln(&out, "\n"+strings.TrimSpace(callsRole))
	}
	if fields.gaps {
		fmt.Fprintln(&out, "\n"+strings.TrimSpace(gapsRole))
		for _, declaration := range held.Declarations {
			fmt.Fprintf(&out, "- Previously declared %s (%s): %s\n",
				declaration.Gap, declaration.Recommended, declaration.Reason)
		}
	}
	WriteSection(&out, "Reading the Change", readingLines(epic.ID))
	last, found := lastTurn(epic.Turns, turn)
	contract, err := CompactContractLines(epic)
	if err != nil {
		return "", fmt.Errorf("contract section: %w", err)
	}
	WriteSection(&out, "Contract", contract)
	WriteSection(&out, "Decisions", DecisionsSummary(epic, turn, ""))
	WriteSection(&out, "New notes", newNoteLines(epic.Decisions, last, found))
	WriteSection(&out, "Open questions", questionLines(epic.Questions))
	WriteSection(&out, "Advice followed", followLines(follows))
	WriteSection(&out, "Tasks", summaryTaskLines(epic.Tasks, triggers, held.ImplementTimes))
	WriteSection(&out, "Plan shape", planShapeLines(epic.Tasks))
	WriteSection(&out, "Unclaimed requirements", unclaimedLines(unclaimedIDs(epic.Requirements), epic.Tasks))
	WriteSection(&out, "Read after release", afterReleaseLines(epic.Requirements))
	WriteSection(&out, "Known failures", knownFailureLines(held))
	WriteSection(&out, "Evidence amendments", amendmentLines(epic))
	if len(held.Origin) > 0 {
		WriteSection(&out, "Origin", held.Origin)
	}
	WriteSection(&out, "Triggers", triggerLines(triggers))
	if held.Waiting || waitWoken(triggers) {
		WriteSection(&out, "Wait", waitSectionLines(held, triggers))
	}
	if len(held.Gaps) > 0 {
		WriteSection(&out, "Gap turns", held.Gaps)
	}
	if history.Seq != 0 {
		WriteSection(&out, "Park chain", chainLines(epic.ParkClass, history.Park, history))
	}
	for _, task := range epic.Tasks {
		if task.Park.Parked() {
			WriteSection(&out, fmt.Sprintf("Park chain T%d", task.Seq),
				chainLines(task.Park.Class, task.Park.Reason, held.TaskChains[task.Seq]))
		}
	}
	spentText := make([]string, len(spent))
	for i, line := range spent {
		spentText[i] = spentLineText(line)
	}
	WriteSection(&out, "Spent lines", spentText)
	WriteSection(&out, "Failed turns", failureLines(epic.Turns, turn))
	if len(held.Writers) > 0 {
		WriteSection(&out, "Writer profiles", held.Writers)
	}
	out.WriteString(selectionSection(epic))
	return out.String(), nil
}

// readingLines names the step tools for the epic and a failure's full check output.
func readingLines(id string) []string {
	return []string{
		proof.Guide(id),
		`This prompt is a summary of the Change. Use change_get with {"id":"` + id + `","part":"<part>"}.`,
		`Parent agreement: plan_get with {"change":"` + id + `","part":"requirement","key":"<id>"}.`,
		"The planner may run `orrery tool change_get` or `orrery tool plan_get` with the corresponding JSON on stdin; the read changes nothing.",
		"Lists: tasks, turns, decisions, questions, requirements, amendments and history. Text: contract, workflow and report.",
		`For one item use its singular part and matching key: "task":"T<n>", "question":"Q<n>", ` +
			`"decision":"<id>", "turn":"<n>", "requirement":"<id>" or "amendment":"A<n>".`,
		"Page with offset and limit (items for lists, runes for text and single items). Follow each continuation offset.",
		"A long failure keeps its leading lines, up to the output it quotes, and the end of that output around a " +
			"`[<n> bytes cut]` line. A rung names the step its " +
			"failure came from, whose checks keep the whole output: step_status with {\"id\":\"<step>\"} lists them, " +
			"and step_check with {\"id\":\"<step>\",\"check\":\"<check>\"} reads one, 40 lines at a time from its end; " +
			"its before argument pages back and its match argument keeps only the lines that hold its text. Each is " +
			"the MCP tool of its name, or `orrery tool step_status` or `orrery tool step_check` with that JSON on stdin.",
	}
}

// WriteSection writes a `## ` heading, then each of lines on its own line, or None. when there are none.
func WriteSection(out *strings.Builder, heading string, lines []string) {
	fmt.Fprintf(out, "\n## %s\n", heading)
	if len(lines) == 0 {
		lines = []string{none}
	}
	for _, line := range lines {
		fmt.Fprintln(out, line)
	}
}

// lastTurn returns the latest turn before turn that is not free, and whether there is one.
func lastTurn(turns []store.EpicTurn, turn int64) (store.EpicTurn, bool) {
	var last store.EpicTurn
	found := false
	for _, t := range turns {
		if t.Seq < turn && t.State != turnFree && (!found || t.Seq > last.Seq) {
			last, found = t, true
		}
	}
	return last, found
}

// ContractLines renders the contract with the exact evidence spec of every Requirement.
func ContractLines(epic store.ChangeRow) ([]string, error) {
	requirements, err := RequirementItems(epic.Requirements)
	if err != nil {
		return nil, err
	}
	return contractLines(epic, requirements)
}

// CompactContractLines indexes every Requirement in contract order. The index is for discovery; change_get reads
// the exact claim, current ownership and evidence, including captures too long to put in a prompt.
func CompactContractLines(epic store.ChangeRow) ([]string, error) {
	const previewRunes = 160
	items := make([]string, 0, len(epic.Requirements)+1)
	for _, requirement := range epic.Requirements {
		kind := cmp.Or(string(requirement.Item.Kind), requirement.Kind, "no kind")
		if requirement.Item.AfterRelease {
			kind += "; after release"
		}
		preview := oneLine(cutRunes(requirement.Text, previewRunes))
		items = append(items, fmt.Sprintf("- %s: %s [%s]", requirement.ID, preview, kind))
	}
	if len(items) != 0 {
		items = append(items, `For the exact claim, owner, contributors and full evidence item use `+
			`change_get with {"id":"`+epic.ID+`","part":"requirement","requirement":"<id>"}. `+
			`Page by offset and limit in runes; follow continuation offsets.`)
	}
	return contractLines(epic, items)
}

// contractLines gives both renderings the same contract sections surrounding their Requirement lines.
func contractLines(epic store.ChangeRow, requirements []string) ([]string, error) {
	lines := []string{"Title: " + epic.Title, "Approved: " + epic.Approved, "Intent: " + epic.Intent}
	lines = append(lines, ListLines("Failures", failureItems(epic.Failures))...)
	lines = append(lines, "Care: "+epic.Care)
	lines = append(lines, ListLines("Additions", additionItems(epic.Additions))...)
	lines = append(lines, ListLines("Requirements", requirements)...)
	gates, err := gateItems(epic.Gates)
	if err != nil {
		return nil, err
	}
	lines = append(lines, ListLines("Gates", gates)...)
	lines = append(lines, nameLine("Done gates", epic.DoneGates), nameLine("Review gates", epic.ReviewGates))
	lines = append(lines, ListLines("Premises", premiseItems(epic.Premises))...)
	lines = append(lines, ListLines("Must Not Ship", exclusionItems(epic.Exclusions))...)
	lines = append(lines, "Approach: "+epic.Approach)
	lines = append(lines, ListLines("Alternatives", alternativeItems(epic.Alternatives))...)
	lines = append(lines, ListLines("Release steps", releaseStepItems(epic.ReleaseSteps))...)
	return append(lines, "Release then: "+epic.ReleaseThen, "Checks: "+epic.Checks), nil
}

// nameLine returns label with names joined by commas, or with None. when there are none.
func nameLine(label string, names []string) string {
	return label + ": " + nameList(names)
}

// ListLines returns label alone above items, or label with None. when there are no items.
func ListLines(label string, items []string) []string {
	if len(items) == 0 {
		return []string{label + ": " + none}
	}
	return append([]string{label + ":"}, items...)
}

// failureItems returns each failure as its id, rating and text, then its response, which leads with the failure's verb
// when the contract names one.
func failureItems(failures []store.EpicFailure) []string {
	items := make([]string, 0, 2*len(failures))
	for _, f := range failures {
		response := f.Response
		if f.Verb != "" {
			response = f.Verb + ": " + f.Response
		}
		items = append(items, fmt.Sprintf("- %s [%s]: %s", f.ID, f.Rating, f.Text), "  response: "+response)
	}
	return items
}

// additionItems returns each addition as its location and what, then why and cost.
func additionItems(additions []store.EpicAddition) []string {
	items := make([]string, 0, 3*len(additions))
	for _, a := range additions {
		items = append(items, fmt.Sprintf("- %s: %s", a.Location, a.What), "  why: "+a.Why, "  cost: "+a.Cost)
	}
	return items
}

// RequirementItems returns each requirement as its id and text, then its evidence and kind, then its evidence item as
// compact JSON, including any pinned sources and after-release mark.
func RequirementItems(requirements []store.ChangeRequirement) ([]string, error) {
	items := make([]string, 0, 4*len(requirements))
	for _, r := range requirements {
		item, err := json.Marshal(r.Item)
		if err != nil {
			return nil, fmt.Errorf("encode evidence item of %s: %w", r.ID, err)
		}
		items = append(items, fmt.Sprintf("- %s: %s", r.ID, r.Text), "  evidence: "+r.Evidence, "  kind: "+r.Kind,
			"  evidence item: "+string(item))
	}
	return items, nil
}

// gateItems returns each gate as its name and what it is. A command gate is `- name: command` with its argv as a JSON
// array, then its limit in seconds and the pools it needs as `pool x count`, then `always: runs on every verification`
// when it is declared always. An agent gate is `- name: agent` and its agent, then what it must and must not find, one
// line each. Either kind ends with `note: <note>` when it has a note, which says what the gate covers.
func gateItems(gates []store.EpicGate) ([]string, error) {
	items := make([]string, 0, 3*len(gates))
	for _, gate := range gates {
		if gate.Agent != "" {
			items = append(items, fmt.Sprintf("- %s: agent %s", gate.Name, gate.Agent))
			for _, must := range gate.Must {
				items = append(items, "  must: "+must)
			}
			for _, mustNot := range gate.MustNot {
				items = append(items, "  must not: "+mustNot)
			}
			items = append(items, noteItems(gate)...)
			continue
		}
		argv, err := json.Marshal(gate.Argv)
		if err != nil {
			return nil, fmt.Errorf("encode argv of gate %s: %w", gate.Name, err)
		}
		needs := make([]string, 0, len(gate.Needs))
		for _, need := range gate.Needs {
			needs = append(needs, fmt.Sprintf("%s x %d", need.Pool, need.Count))
		}
		items = append(items, fmt.Sprintf("- %s: command %s", gate.Name, argv), fmt.Sprintf("  limit: %ds", gate.Limit),
			"  needs: "+nameList(needs))
		if gate.Always {
			items = append(items, "  always: runs on every verification")
		}
		items = append(items, noteItems(gate)...)
	}
	return items, nil
}

// noteItems returns the note line of gate, `  note: <note>`, or none when the gate has no note.
func noteItems(gate store.EpicGate) []string {
	if gate.Note == "" {
		return nil
	}
	return []string{"  note: " + gate.Note}
}

// nameList returns names joined by commas, or None. when there are none.
func nameList(names []string) string {
	if len(names) == 0 {
		return none
	}
	return strings.Join(names, ", ")
}

// premiseItems returns each premise as its id and text, then its if-wrong clause, which leads with whether what the
// owner asked for survives the premise being wrong when the contract says.
func premiseItems(premises []store.EpicPremise) []string {
	items := make([]string, 0, 2*len(premises))
	for _, p := range premises {
		items = append(items, fmt.Sprintf("- %s: %s", p.ID, p.Text), "  if wrong: "+survivalIfWrong(p))
	}
	return items
}

// survivalIfWrong returns the if-wrong clause of p, led by `survives:` or `cannot survive:` when p says whether what
// the owner asked for survives it being wrong.
func survivalIfWrong(premise store.EpicPremise) string {
	switch {
	case premise.Survives == nil:
		return premise.IfWrong
	case *premise.Survives:
		return "survives: " + premise.IfWrong
	default:
		return "cannot survive: " + premise.IfWrong
	}
}

// exclusionItems returns each exclusion as a bullet.
func exclusionItems(exclusions []string) []string {
	items := make([]string, 0, len(exclusions))
	for _, text := range exclusions {
		items = append(items, "- "+text)
	}
	return items
}

// alternativeItems returns each alternative, then why it was not taken and when to reconsider it.
func alternativeItems(alternatives []store.EpicAlternative) []string {
	items := make([]string, 0, 3*len(alternatives))
	for _, a := range alternatives {
		items = append(items, "- "+a.Alternative, "  why not: "+a.WhyNot, "  reconsider when: "+a.Reconsider)
	}
	return items
}

// releaseStepItems returns each release step, then its target, how to undo it, and the kind it runs as when it names
// one.
func releaseStepItems(steps []store.EpicReleaseStep) []string {
	items := make([]string, 0, 3*len(steps))
	for _, s := range steps {
		items = append(items, "- "+s.Step, "  target: "+s.Target, "  undo: "+s.Undo)
		if s.Kind != "" {
			items = append(items, "  runs as code: "+s.Kind)
		}
	}
	return items
}

// DecisionLines returns every epic decision whole, as decisionLine renders it, with no turn's decisions.
func DecisionLines(epic store.ChangeRow) []string {
	choices := questionChoices(epic.Questions)
	lines := make([]string, 0, len(epic.Decisions))
	for _, d := range epic.Decisions {
		lines = append(lines, decisionLine(d, choices[d.Question]))
	}
	return lines
}

// DecisionsSummary returns the Decisions section a step's prompt gives of epic: the planner's, the orchestrator's, the
// release integrator's and the closure verifier's. Whole, as decisionLine renders them, are every decision the owner or
// a conversation made, every answer to a question, and, when task is a task's label such as T9, every decision whose id
// begins with that label and a hyphen, a decision about the task. Every other epic decision, orreryd's own records and
// those of an unknown maker, is its decisionLine with only its firstSentence. Then come the decisions of the turns
// before turn: those of the latest that recorded any whole, as `- turn n: text`, and each older turn's as `- turn n: `
// and their firstSentence. A turn of 0 lists no turn's decisions. The section ends with how many of its lines are cut
// and the commands that read a decision and a turn whole. An epic with no decision to list gives no lines.
func DecisionsSummary(epic store.ChangeRow, turn int64, task string) []string {
	lines, cut := decisionLines(epic, task)
	latest, found := latestDecidingTurn(epic.Turns, turn)
	for _, earlier := range epic.Turns {
		if earlier.Seq >= turn {
			continue
		}
		for _, text := range earlier.Decisions {
			if !found || earlier.Seq != latest {
				short := firstSentence(text)
				if short != text {
					cut++
					text = short
				}
			}
			lines = append(lines, fmt.Sprintf("- turn %d: %s", earlier.Seq, text))
		}
	}
	if len(lines) == 0 {
		return nil
	}
	return append(lines, fmt.Sprintf(
		"Lines cut to their first sentence: %d. For a full decision use "+
			`change_get with {"id":%q,"part":"decision","decision":"<id>"}; for a turn's decisions use `+
			`change_get with {"id":%q,"part":"turn","turn":"<n>"}.`,
		cut, epic.ID, epic.ID,
	))
}

// wholeDecision reports whether DecisionsSummary gives decision whole: a decision the owner or a conversation made, an
// answer to a question, or, when task is a task's label, a decision whose id begins with task and a hyphen.
func wholeDecision(decision store.EpicDecision, task string) bool {
	switch {
	case decision.Maker.By == store.MakerOwner, decision.Maker.By == store.MakerConversation:
		return true
	case decision.Question != 0:
		return true
	default:
		return task != "" && strings.HasPrefix(decision.ID, task+"-")
	}
}

// questionChoices returns the choice each of questions was answered with, by its seq, "" for one answered with none.
func questionChoices(questions []store.EpicQuestion) map[int64]string {
	choices := make(map[int64]string, len(questions))
	for _, q := range questions {
		choices[q.Seq] = q.Choice
	}
	return choices
}

// latestDecidingTurn returns the seq of the turn before turn with the greatest seq that recorded any decisions, and
// whether there is one.
func latestDecidingTurn(turns []store.EpicTurn, turn int64) (int64, bool) {
	var latest int64
	found := false
	for _, t := range turns {
		if t.Seq < turn && len(t.Decisions) > 0 && (!found || t.Seq > latest) {
			latest, found = t.Seq, true
		}
	}
	return latest, found
}

// firstSentence returns the text up to and including the first '.' that is followed by whitespace or by the end of
// the text, never past the first newline. Without such a period it is the whole first line.
func firstSentence(text string) string {
	line, _, _ := strings.Cut(text, "\n")
	for i, r := range line {
		if r != '.' {
			continue
		}
		if i+1 == len(line) {
			return line[:i+1]
		}
		if next, _ := utf8.DecodeRuneInString(line[i+1:]); unicode.IsSpace(next) {
			return line[:i+1]
		}
	}
	return line
}

// decisionLine returns one epic decision as `- id (by maker): text`, where maker is makerWord of its maker. A decision
// that answers question n is `- id (answers Qn, by maker): text`. When choice is the choice it answered with, it is
// `- id (answers Qn with choice, by maker): text`, which has no `: text` when its text is empty.
func decisionLine(decision store.EpicDecision, choice string) string {
	maker := makerWord(decision.Maker)
	switch {
	case decision.Question == 0:
		return fmt.Sprintf("- %s (by %s): %s", decision.ID, maker, decision.Text)
	case choice == "":
		return fmt.Sprintf("- %s (answers Q%d, by %s): %s", decision.ID, decision.Question, maker, decision.Text)
	case decision.Text == "":
		return fmt.Sprintf("- %s (answers Q%d with %s, by %s)", decision.ID, decision.Question, choice, maker)
	default:
		return fmt.Sprintf("- %s (answers Q%d with %s, by %s): %s",
			decision.ID, decision.Question, choice, maker, decision.Text)
	}
}

// makerWord returns who made a decision as the prompt names them: owner, orreryd, `conversation` with its session
// after a space when it has one, or unknown when By is empty, which a decision stored before makers were kept has.
func makerWord(maker store.Maker) string {
	switch {
	case maker.By == "":
		return "unknown"
	case maker.By == store.MakerConversation && maker.Session != "":
		return store.MakerConversation + " " + maker.Session
	default:
		return maker.By
	}
}

// newNoteLines returns notes recorded after the point last had seen, excluding answers and shipping instructions.
// With no earlier turn that is not free there are none.
func newNoteLines(decisions []store.EpicDecision, last store.EpicTurn, found bool) []string {
	if !found {
		return nil
	}
	lines := make([]string, 0, len(decisions))
	for _, d := range decisions {
		if d.Seq > last.Seen && d.Question == 0 && !d.ShippingInstruction() {
			if wholeDecision(d, "") {
				lines = append(lines, fmt.Sprintf("- %s (by %s, see Decisions)", d.ID, makerWord(d.Maker)))
			} else {
				// The summary may shorten engine and unattributed records.
				lines = append(lines, decisionLine(d, ""))
			}
		}
	}
	return lines
}

// questionLines returns each open question as its questionHead, then each declared choice as its choiceLine, then its
// recommendation as `  recommended: id (confidence): why` when it recommends one, then, for a question a planner turn
// asked, which takes a call each turn (takesCall), its lastCallLine.
func questionLines(questions []store.EpicQuestion) []string {
	lines := make([]string, 0, len(questions))
	for _, question := range questions {
		if question.State != questionOpen {
			continue
		}
		lines = append(lines, questionHead(question))
		for _, choice := range question.Choices {
			lines = append(lines, choiceLine(choice))
			if choice.Waits != "" {
				lines = append(lines, "    waits: "+choice.Waits)
			}
		}
		if question.Recommended != "" {
			lines = append(lines, fmt.Sprintf("  recommended: %s (%s): %s",
				question.Recommended, question.Confidence, question.Why))
		}
		if takesCall(question) {
			lines = append(lines, lastCallLine(question.Calls))
		}
	}
	return lines
}

// lastCallLine returns the last of calls, a question's calls in turn order, as `  last call: call at turn n: reason`,
// and `  last call: none` when the question has none.
func lastCallLine(calls []store.QuestionCall) string {
	if len(calls) == 0 {
		return "  last call: none"
	}
	last := calls[len(calls)-1]
	return fmt.Sprintf("  last call: %s at turn %d: %s", last.Call, last.Turn, last.Reason)
}

// choiceLine keeps the effects of an answer visible alongside its description.
func choiceLine(choice store.EpicChoice) string {
	line := fmt.Sprintf("  %s: %s", choice.ID, choice.Does)
	if len(choice.Closes) > 0 {
		line += " (closes " + strings.Join(choice.Closes, ", ") + ")"
	}
	if choice.Releases {
		line += " (resumes release)"
	}
	return line
}

// questionHead returns question q as `- Qseq (park): text` when it is a park question, as
// `- Qseq (turn n, label): text` when it has a label, and as `- Qseq (turn n): text` when it has none.
func questionHead(question store.EpicQuestion) string {
	switch {
	case question.Turn == 0 && question.Label == store.ParkLabel:
		return fmt.Sprintf("- Q%d (park): %s", question.Seq, question.Text)
	case question.Label == "":
		return fmt.Sprintf("- Q%d (turn %d): %s", question.Seq, question.Turn, question.Text)
	default:
		return fmt.Sprintf("- Q%d (turn %d, %s): %s", question.Seq, question.Turn, question.Label, question.Text)
	}
}

// followLines returns each label's follow counts as `- label: followed of answered answers took the recommendation`.
func followLines(follows []store.LabelFollow) []string {
	lines := make([]string, 0, len(follows))
	for _, follow := range follows {
		lines = append(lines, fmt.Sprintf("- %s: %d of %d answers took the recommendation",
			follow.Label, follow.Followed, follow.Answered))
	}
	return lines
}

// taskGap is the status of a task that ended its ladder as a gap. A gap task still holds its claims, so Coverage counts
// it as it counts a task that is not failed, and it is followed by failedLines as a failed task is.
const taskGap = "gap"

// taskDone is the status of a task that is accepted.
const taskDone = "done"

// taskHead returns task's head line, `- Tseq [status] title`, with ` (split from Tn)` after the title when the task was
// split from the task of seq n, as a descendant of a split is. A task that holds a park ends its line with ` parked (class
// c, wake id): ` and the first line of its reason, so the planner sees which trigger wakes it and why it parked.
func taskHead(task store.ChangeTask) string {
	head := fmt.Sprintf("- T%d [%s] %s", task.Seq, task.Status, task.Title)
	if task.SplitFrom != 0 {
		head += fmt.Sprintf(" (split from T%d)", task.SplitFrom)
	}
	if task.Park.Parked() {
		first, _, _ := strings.Cut(task.Park.Reason, "\n")
		head += fmt.Sprintf(" parked (class %s, wake %s): %s", task.Park.Class, task.Park.Wake, first)
	}
	return head
}

// taskLines gives trigger-named tasks their current spec, writer, claims and failure context. The task tool reads
// every evidence item, so a trigger need not copy even a long capture into the prompt.
func taskLines(tasks []store.ChangeTask, implement map[int64]time.Duration) []string {
	lines := make([]string, 0, 8*len(tasks))
	for _, task := range tasks {
		lines = append(lines, taskHead(task))
		if task.Status == taskDone {
			lines = append(lines, implementerCostLine(task, implement))
		}
		for _, line := range taskspec.Lines(task) {
			lines = append(lines, "  "+line)
		}
		for _, rung := range task.Rungs {
			lines = append(lines, rungLine(rung))
		}
		lines = append(lines,
			"  deliverable: "+task.Deliverable,
			"  files: "+strings.Join(task.Files, ", "),
			"  requirements: "+strings.Join(task.Requirements, ", "),
			"  contributes: "+strings.Join(task.Contributes, ", "),
			"  test_changes: "+strings.Join(task.TestChanges, ", "),
			"  gate: "+task.Gate,
			fmt.Sprintf("  evidence: 1 primary, %d additional; change_get part task, task T%d",
				len(task.AdditionalEvidence), task.Seq),
		)
		if task.Writer != "" {
			lines = append(lines, "  writer: "+task.Writer, "  writer_reason: "+task.WriterReason)
		}
		if task.Build.Guard != "" {
			lines = append(lines, "  guard refused: "+task.Build.Guard)
		}
		if len(task.GateChanges) > 0 {
			lines = append(lines, "  gate-needed changes declared: "+gateChangeText(task.GateChanges))
		}
		if task.Status == taskFailed || task.Status == taskGap {
			lines = append(lines, failedLines(task)...)
		}
	}
	return lines
}

// summaryTaskLines gives tasks named by a trigger's T<n> token the context of taskLines. Other tasks get a
// head and either their cost (done tasks) or their files, claims, contributions, tries and first failure line.
func summaryTaskLines(
	tasks []store.ChangeTask,
	triggers []store.EpicTrigger,
	implement map[int64]time.Duration,
) []string {
	tokens := triggerTokens(triggers)
	lines := make([]string, 0, 8*len(tasks))
	for _, task := range tasks {
		if tokens[fmt.Sprintf("T%d", task.Seq)] {
			lines = append(lines, taskLines([]store.ChangeTask{task}, implement)...)
			continue
		}
		lines = append(lines, taskHead(task))
		if task.Status == taskDone {
			lines = append(lines, implementerCostLine(task, implement))
			continue
		}
		for _, rung := range task.Rungs {
			lines = append(lines, rungLine(rung))
		}
		lines = append(lines,
			"  files: "+strings.Join(task.Files, ", "),
			"  requirements: "+strings.Join(task.Requirements, ", "),
			"  contributes: "+strings.Join(task.Contributes, ", "),
		)
		if task.Status == taskFailed || task.Status == taskGap {
			failure, _, _ := strings.Cut(task.Build.Failure, "\n")
			lines = append(lines,
				"  failure: "+failure,
				"  files the next task may need: "+nameList(task.NeedsFiles),
			)
		}
	}
	return lines
}

// heldWaiting is the Held of a build an orchestrator's decision holds until an integrate batch has taken each task it
// waits for after_tasks, the value build.HeldWaiting names. The planner package does not import build.
const heldWaiting = "waiting"

// chainEnd is the longest depends_on chain that ends at a task: its length in tasks, and the seq of the task the chain
// runs through just before it, 0 when the chain starts at the task.
type chainEnd struct {
	length, prev int64
}

// planShapeLines returns the lines of the Plan shape section of tasks, none when there are no tasks: the longest
// depends_on chain among them, and how many open tasks are building against how many are waiting.
func planShapeLines(tasks []store.ChangeTask) []string {
	if len(tasks) == 0 {
		return nil
	}
	return []string{longestChainLine(tasks), buildingLine(tasks)}
}

// longestChainLine returns `Longest depends_on chain: <n> (T<a> -> ... -> T<z>)`, the longest chain of tasks that each
// depends on the one before it among the tasks that are not failed, gaps or split, its path running from the task
// the chain starts at to the task it ends at. Between chains of equal length the one ending at the lower seq wins.
// It names no path when no task counts.
func longestChainLine(tasks []store.ChangeTask) string {
	counted := make(map[int64]store.ChangeTask, len(tasks))
	seqs := make([]int64, 0, len(tasks))
	for _, task := range tasks {
		if task.Status == taskFailed || task.Status == taskGap || task.Status == store.TaskSplit {
			continue
		}
		counted[task.Seq] = task
		seqs = append(seqs, task.Seq)
	}
	slices.Sort(seqs)
	ends := make(map[int64]chainEnd, len(seqs))
	for _, seq := range seqs {
		chainTo(seq, counted, ends, map[int64]bool{})
	}
	var last int64
	var longest chainEnd
	for _, seq := range seqs {
		if end := ends[seq]; end.length > longest.length {
			longest, last = end, seq
		}
	}
	if last == 0 {
		return "Longest depends_on chain: 0"
	}
	var path []string
	for seq := last; seq != 0; seq = ends[seq].prev {
		path = append([]string{fmt.Sprintf("T%d", seq)}, path...)
	}
	return fmt.Sprintf("Longest depends_on chain: %d (%s)", longest.length, strings.Join(path, " -> "))
}

// chainTo records in ends the longest depends_on chain that ends at the task seq among counted, and returns it. A
// depends_on entry that names no counted task adds nothing to a chain. A cycle, which the planner's return refuses,
// adds nothing past the task that closes it.
func chainTo(seq int64, counted map[int64]store.ChangeTask, ends map[int64]chainEnd, visiting map[int64]bool) chainEnd {
	if end, ok := ends[seq]; ok {
		return end
	}
	if visiting[seq] {
		return chainEnd{}
	}
	visiting[seq] = true
	var longest chainEnd
	for _, dep := range counted[seq].DependsOn {
		if _, ok := counted[dep]; !ok {
			continue
		}
		if end := chainTo(dep, counted, ends, visiting); end.length > longest.length {
			longest = chainEnd{length: end.length, prev: dep}
		}
	}
	end := chainEnd{length: longest.length + 1, prev: longest.prev}
	ends[seq] = end
	return end
}

// buildingLine returns `Building: <n>; waiting: <m>`, where n counts the open tasks that are started and not held
// waiting, and m the open tasks that are held waiting for after_tasks or hold a depends_on entry that is not yet
// integrated. A task is integrated once it is done and an integrate batch has claimed it.
func buildingLine(tasks []store.ChangeTask) string {
	integrated := make(map[int64]bool, len(tasks))
	for _, task := range tasks {
		if task.Status == taskDone && task.Batch != "" {
			integrated[task.Seq] = true
		}
	}
	building, waiting := 0, 0
	for _, task := range tasks {
		if task.Status != taskOpen {
			continue
		}
		if task.Build.Held == heldWaiting || !allIntegrated(task.DependsOn, integrated) {
			waiting++
		} else if task.Build.Stage != "" {
			building++
		}
	}
	return fmt.Sprintf("Building: %d; waiting: %d", building, waiting)
}

// allIntegrated reports whether every seq of seqs is integrated.
func allIntegrated(seqs []int64, integrated map[int64]bool) bool {
	for _, seq := range seqs {
		if !integrated[seq] {
			return false
		}
	}
	return true
}

// implementerCostLine returns the line that shows what a done task's implementer steps cost, `  implementer <m>
// min, <k> files`: m is the time implement gives the task, rounded to whole minutes (zero for a task with no
// entry), and k is the task's file count.
func implementerCostLine(task store.ChangeTask, implement map[int64]time.Duration) string {
	minutes := math.Round(implement[task.Seq].Minutes())
	return fmt.Sprintf("  implementer %d min, %d files", int64(minutes), len(task.Files))
}

// triggerTokens returns each token of the ids of triggers: each id split on ':' and '-'.
func triggerTokens(triggers []store.EpicTrigger) map[string]bool {
	tokens := make(map[string]bool)
	for _, trigger := range triggers {
		for _, token := range strings.FieldsFunc(trigger.ID, func(r rune) bool { return r == ':' || r == '-' }) {
			tokens[token] = true
		}
	}
	return tokens
}

// rungLine returns rung as `  rung n kind`, then ` moved by moved_by: cause` when a failure moved the task onto it, with
// ` from step <step>` after moved_by when the rung names the step the failure came from, then ` (gate gate: assertion)`
// when it has a gate, then ` -> outcome` when it has an outcome and `: reason` when it has a reason.
func rungLine(rung store.TaskRung) string {
	line := fmt.Sprintf("  rung %d %s", rung.Rung, rung.Kind)
	if rung.MovedBy != "" {
		from := ""
		if rung.Step != "" {
			from = " from step " + rung.Step
		}
		line += fmt.Sprintf(" moved by %s%s: %s", rung.MovedBy, from, rung.Cause)
	}
	if rung.Gate != "" {
		line += fmt.Sprintf(" (gate %s: %s)", rung.Gate, rung.Assertion)
	}
	if rung.Outcome != "" {
		line += " -> " + rung.Outcome
	}
	if rung.Reason != "" {
		line += ": " + rung.Reason
	}
	return line
}

// gateChangeText returns the gate-needed changes a task's implementers declared, each as `<path> (<reason>)`, joined
// with `; `.
func gateChangeText(changes []store.GateChange) string {
	texts := make([]string, len(changes))
	for i, change := range changes {
		texts[i] = change.Path + " (" + change.Reason + ")"
	}
	return strings.Join(texts, "; ")
}

// failedLines returns the failure of a failed or gapped task as `  failure: reason`, where the reason is the
// implementer's return or the check that failed, then `  files the next task may need: ` with the paths its implementer named
// as needed beyond its owned list, joined by commas, or None. when it named none.
func failedLines(task store.ChangeTask) []string {
	return []string{
		"  failure: " + task.Build.Failure,
		"  files the next task may need: " + nameList(task.NeedsFiles),
	}
}

// amendmentLines names every proposed evidence change, its state and any refusal, with the tool for both items.
func amendmentLines(epic store.ChangeRow) []string {
	if len(epic.Amendments) == 0 {
		return nil
	}
	lines := make([]string, 0, len(epic.Amendments)+1)
	for _, amended := range epic.Amendments {
		lines = append(lines, fmt.Sprintf("- A%d %s by %s [%s]: %s", amended.Seq, amended.Requirement,
			amended.Amender, amended.State, amended.Reason))
		if amended.State == store.AmendmentRefused {
			lines = append(lines, "  refused: "+amended.Refusal)
		}
	}
	return append(lines, `For the prior and proposed items use change_get with {"id":"`+epic.ID+
		`","part":"amendment","amendment":"A<n>"}.`)
}

// chainLines returns the Park chain section of a turn whose park of class holds park as its reason: the park as
// `Park: park`, then its class as `Class: class`. Then the earlier parks of its chain, or the line that the park starts
// its chain when there are none. Then the planner actions on the chain with their outcomes. When the chain has an
// earlier park, the changes since the chain's previous park follow, and the streak line when planner parks came before
// this one with no progress since (streakLine). Each list is `- item` lines under its label, or its label with None when
// it has none. history is the chain of the park, as the store reads it.
func chainLines(class store.ParkClass, park string, history store.ParkHistory) []string {
	lines := []string{"Park: " + park, "Class: " + string(class)}
	if len(history.Earlier) == 0 {
		lines = append(lines, "This park starts its chain.")
	} else {
		lines = append(lines, ListLines("Earlier parks on this chain", bulletItems(history.Earlier))...)
	}
	lines = append(lines, ListLines("Planner actions on this chain", bulletItems(history.Actions))...)
	if len(history.Earlier) > 0 {
		lines = append(lines, ListLines("Changed since the chain's previous park", bulletItems(history.Changes))...)
	}
	if history.Streak > 0 {
		lines = append(lines, streakLine(history.Streak))
	}
	return lines
}

// streakLine returns the line of the Park chain section that says how many planner parks came in a row before this
// one, streak, with no progress since the first of them.
func streakLine(streak int) string {
	parks := "the planner park before this one"
	if streak > 1 {
		parks = fmt.Sprintf("the first of the %d planner parks before this one", streak)
	}
	return "No progress since " + parks + ": no node run or release step passed, and the stored base did not move."
}

// bulletItems returns each of texts as `- text`.
func bulletItems(texts []string) []string {
	items := make([]string, 0, len(texts))
	for _, text := range texts {
		items = append(items, "- "+text)
	}
	return items
}

// triggerLines returns each trigger as `- id: cause`.
func triggerLines(triggers []store.EpicTrigger) []string {
	lines := make([]string, 0, len(triggers))
	for _, trigger := range triggers {
		lines = append(lines, fmt.Sprintf("- %s: %s", trigger.ID, trigger.Cause))
	}
	return lines
}

// The labels of the triggers a standing wait adds: wait:<seq>:<n> when a condition wakes the planner, and
// wait-check:<seq>:<n> at each check (see store.WakeWait and store.CheckWait).
const (
	waitWakeLabel  = "wait"
	waitCheckLabel = "wait-check"
)

// waitWoken reports whether one of triggers is a wait's, a condition's wake or a check, so the turn is woken by a wait.
func waitWoken(triggers []store.EpicTrigger) bool {
	return slices.ContainsFunc(triggers, func(trigger store.EpicTrigger) bool {
		return strings.HasPrefix(trigger.ID, waitWakeLabel+":") ||
			strings.HasPrefix(trigger.ID, waitCheckLabel+":")
	})
}

// waitSectionLines returns the lines of the Wait section of a turn a wait woke: what the wait waits for, each condition
// as it was last read, what changed since the last check, the checks and wakes so far, and the next check and the time
// left to the deadline, measured from held.At. When no wait stands, the section says so.
func waitSectionLines(held Held, triggers []store.EpicTrigger) []string {
	if !held.Waiting {
		return []string{"No wait stands for this epic: the wait this turn was woken for has ended."}
	}
	wait := held.Wait
	lines := make([]string, 0, 8)
	lines = append(lines, "Waits for: "+wait.For+".")
	lines = append(lines, ListLines("Conditions as last read", bulletItems(conditionReadings(wait)))...)
	changed := waitWakeCauses(triggers)
	if len(changed) == 0 {
		changed = []string{"none: no condition's reading woke the planner this turn"}
	}
	lines = append(lines, ListLines("Changed since the last check", bulletItems(changed))...)
	lines = append(lines,
		fmt.Sprintf("Checks: %d; wakes: %d.", wait.Checks, wait.Wakes),
		fmt.Sprintf("Next check at %s. Time left to it: %s.",
			clockText(wait.NextCheck), timeLeft(wait.NextCheck, held.At)),
		fmt.Sprintf("Deadline at %s. Time left to it: %s.",
			clockText(wait.Deadline), timeLeft(wait.Deadline, held.At)),
	)
	return lines
}

// conditionReadings returns each condition of wait with the reading it last showed, in the order of wait.Until: a
// condition with no reading yet is not read yet.
func conditionReadings(wait store.Wait) []string {
	readings := make([]string, 0, len(wait.Until))
	for i, condition := range wait.Until {
		reading := "not read yet"
		if i < len(wait.Seen) && wait.Seen[i] != "" {
			reading = fmt.Sprintf("last read %q", wait.Seen[i])
		}
		readings = append(readings, conditionText(condition)+": "+reading)
	}
	return readings
}

// conditionText names a condition of a wait: the epic it holds for, the task of the epic it holds for, or the ref of a
// repository and what the ref shows.
func conditionText(condition store.WaitCondition) string {
	if condition.Epic != "" {
		return "epic " + condition.Epic
	}
	if condition.Task != 0 {
		return fmt.Sprintf("T%d integrated", condition.Task)
	}
	ref := fmt.Sprintf("ref %s of %s", condition.Ref, condition.Repository)
	switch {
	case condition.Contains != "":
		return fmt.Sprintf("%s contains %s", ref, condition.Contains)
	case condition.Text != "":
		return fmt.Sprintf("%s, path %s, text %q", ref, condition.Path, condition.Text)
	default:
		return fmt.Sprintf("%s, path %s", ref, condition.Path)
	}
}

// waitWakeCauses returns the cause of each trigger a condition's wake added to the turn, in trigger order.
func waitWakeCauses(triggers []store.EpicTrigger) []string {
	causes := make([]string, 0, len(triggers))
	for _, trigger := range triggers {
		if strings.HasPrefix(trigger.ID, waitWakeLabel+":") {
			causes = append(causes, trigger.Cause)
		}
	}
	return causes
}

// clockText returns when as the UTC time a prompt names.
func clockText(when time.Time) string {
	return when.UTC().Format(time.RFC3339)
}

// timeLeft returns how long is left from now until when, or overdue once when has passed.
func timeLeft(when, now time.Time) string {
	left := when.Sub(now)
	if left <= 0 {
		return "overdue"
	}
	return left.Round(time.Second).String()
}

// knownFailureLines returns the lines of the Known failures section of a turn holding held: one line per known failure,
// an open item the epic reported, in the order the store gives them, then how many other items of the repository are open and the commands that
// search them (store.LedgerSlice.OthersLine), or, when the read of them failed, that failure in their place. A ledger
// with no open item gives no line.
func knownFailureLines(held Held) []string {
	if held.KnownErr != nil {
		return []string{"The known failures could not be read, so none is listed this turn: " +
			oneLine(held.KnownErr.Error())}
	}
	if len(held.Known.Items) == 0 && held.Known.Others == 0 {
		return nil
	}
	lines := make([]string, 0, len(held.Known.Items)+1)
	for _, failure := range held.Known.Items {
		lines = append(lines, knownFailureLine(failure))
	}
	return append(lines, held.Known.OthersLine())
}

// knownFailureLine returns a known failure, an open item the epic reported, on one line, as `- item <id>: package
// <package>, test <test>, file <file>, kind <kind>, <n> occurrences: <description>`, with (none) for each empty field.
func knownFailureLine(failure store.FailureItem) string {
	identity := failure.Identity
	return fmt.Sprintf("- item %d: package %s, test %s, file %s, kind %s, %s: %s",
		failure.ID, orNone(identity.Package), orNone(identity.Test), orNone(identity.File), orNone(identity.Kind),
		occurrenceWords(failure.Occurrences), orNone(oneLine(identity.Description)))
}

// occurrenceWords returns n occurrences as words, in the singular when n is one.
func occurrenceWords(n int) string {
	if n == 1 {
		return "1 occurrence"
	}
	return fmt.Sprintf("%d occurrences", n)
}

// oneLine returns text with each run of white space made one space, so a field of a line lists on one line.
func oneLine(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

// orNone returns text, or "(none)" when text is empty.
func orNone(text string) string {
	if text == "" {
		return "(none)"
	}
	return text
}

// failureLines returns the failed turns that ran before turn, as `- turn n: reason` in turn order: the latest turns before
// turn that are not free, back to the first that did not fail. A free turn is skipped, and a succeeded turn ends the run.
func failureLines(turns []store.EpicTurn, turn int64) []string {
	before := make([]store.EpicTurn, 0, len(turns))
	for _, t := range turns {
		if t.Seq < turn && t.State != turnFree {
			before = append(before, t)
		}
	}
	slices.SortFunc(before, func(a, b store.EpicTurn) int { return cmp.Compare(a.Seq, b.Seq) })
	var lines []string
	for i := len(before) - 1; i >= 0 && before[i].State == turnFailed; i-- {
		lines = append([]string{fmt.Sprintf("- turn %d: %s", before[i].Seq, before[i].Reason)}, lines...)
	}
	return lines
}

// GapHistory returns the lines of the Gap turns section of the planner turn of epic that triggers woke. For each gap a
// trigger woke that had turns before the woken one (priorGapTurns), each of those turns is a line: its gap, turn and
// reason, the planner turns started in the time from the turn to the next gap round, the actions those turns returned,
// the tasks they planned, and the node runs that started or ended in that time. The gap's last earlier turn is followed
// by a line of what has moved since it, from its StallMark to the epic's now. It returns no lines when no woken gap had
// an earlier turn, and an error when a read fails.
func GapHistory(ctx context.Context, st Store, epic store.ChangeRow, triggers []store.EpicTrigger) ([]string, error) {
	turns, err := st.GapTurns(ctx, epic.ID)
	if err != nil {
		return nil, fmt.Errorf("read the gap turns of epic %s: %w", epic.ID, err)
	}
	prior := priorGapTurns(turns, triggers)
	if len(prior) == 0 {
		return nil, nil
	}
	actions, err := st.EpicPlannerActions(ctx, epic.ID)
	if err != nil {
		return nil, fmt.Errorf("read the planner actions of epic %s: %w", epic.ID, err)
	}
	runs, err := st.NodeRuns(ctx, epic.ID)
	if err != nil {
		return nil, fmt.Errorf("read the node runs of epic %s: %w", epic.ID, err)
	}
	mark, err := st.StallMark(ctx, epic.ID)
	if err != nil {
		return nil, fmt.Errorf("read the stall mark of epic %s: %w", epic.ID, err)
	}
	history := gapHistory{turns: turns, epic: epic, actions: actions, runs: runs}
	var lines []string
	for _, key := range gapKeys(prior) {
		var earlier []store.GapTurn
		for _, turn := range prior {
			if turn.Gap == key {
				earlier = append(earlier, turn)
			}
		}
		for _, turn := range earlier {
			lines = append(lines, history.turnLine(turn))
		}
		lines = append(lines, sinceLine(earlier[len(earlier)-1], mark))
	}
	return lines, nil
}

// gapHistory is what the gap turn lines are read from: every gap turn of the epic, the epic as the turn is prompted, and
// the planner actions and node runs of the epic.
type gapHistory struct {
	turns   []store.GapTurn
	epic    store.ChangeRow
	actions []store.PlannerAction
	runs    []store.NodeRun
}

// turnLine returns the line of an earlier turn of a gap: its gap, turn and reason, then what the planner turns started in
// its window did, as actions, tasks planned and node runs moved. An empty list reads none.
func (h gapHistory) turnLine(turn store.GapTurn) string {
	window := windowOf(turn, h.turns)
	answered := make(map[int64]bool)
	var seqs []string
	for _, planned := range h.epic.Turns {
		if window.contains(planned.Started) {
			answered[planned.Seq] = true
			seqs = append(seqs, strconv.FormatInt(planned.Seq, 10))
		}
	}
	var actions []string
	for _, action := range h.actions {
		if answered[action.Turn] {
			actions = append(actions, plannerActionText(action))
		}
	}
	var tasks []string
	for _, task := range h.epic.Tasks {
		if answered[task.Turn] {
			tasks = append(tasks, fmt.Sprintf("T%d %q", task.Seq, task.Title))
		}
	}
	var runs []string
	for _, run := range h.runs {
		if window.movedRun(run) {
			runs = append(runs, nodeRunText(run))
		}
	}
	return fmt.Sprintf("gap %s turn %d (%s): planner turns %s; actions %s; tasks planned %s; node runs moved %s",
		turn.Gap, turn.Turn, turn.Reason, listOrNone(seqs), listOrNone(actions), listOrNone(tasks), listOrNone(runs))
}

// roundWindow is the time a gap turn's planner turns were started in: from the turn's own time, up to the time of the next
// gap round when bounded is set.
type roundWindow struct {
	from, to time.Time
	bounded  bool
}

// windowOf returns the window of turn: from its time to the earliest later time a gap turn in turns was recorded at.
func windowOf(turn store.GapTurn, turns []store.GapTurn) roundWindow {
	window := roundWindow{from: turn.Created}
	for _, other := range turns {
		if other.Created.After(turn.Created) && (!window.bounded || other.Created.Before(window.to)) {
			window.to, window.bounded = other.Created, true
		}
	}
	return window
}

// contains reports whether at lies in the window: at or after its start, and before its end when it has one. A planner
// turn is in the window it was started in.
func (w roundWindow) contains(at time.Time) bool {
	return !at.Before(w.from) && (!w.bounded || at.Before(w.to))
}

// movedRun reports whether run moved in the window: it started after the window's start and before its end, or it ended
// after the start and at or before the end. A run that starts at the start is the gap round's own plan run, not what the
// turn did, and a run that ends at the end finished before the next round began.
func (w roundWindow) movedRun(run store.NodeRun) bool {
	started := run.Started.After(w.from) && (!w.bounded || run.Started.Before(w.to))
	ended := !run.Ended.IsZero() && run.Ended.After(w.from) && (!w.bounded || !run.Ended.After(w.to))
	return started || ended
}

// plannerActionText returns the action as its kind, then the reviewer or task it names, when it names one.
func plannerActionText(action store.PlannerAction) string {
	text := action.Kind
	if action.Reviewer != "" {
		text += " " + action.Reviewer
	}
	if action.Task != 0 {
		text += fmt.Sprintf(" T%d", action.Task)
	}
	return text
}

// nodeRunText returns the node run as its path and state, then its outcome when it has one.
func nodeRunText(run store.NodeRun) string {
	if run.Outcome == "" {
		return run.Path + " " + run.State
	}
	return run.Path + " " + run.State + " " + run.Outcome
}

// sinceLine returns what has moved since turn, as the epic's StallMark has moved from turn's mark to mark: each count that
// differs, with its two values, or that nothing has moved.
func sinceLine(turn store.GapTurn, mark store.StallMark) string {
	var moves []string
	if turn.Mark.Tasks != mark.Tasks {
		moves = append(moves, fmt.Sprintf("tasks %d to %d", turn.Mark.Tasks, mark.Tasks))
	}
	if turn.Mark.Runs != mark.Runs {
		moves = append(moves, fmt.Sprintf("node runs %d to %d", turn.Mark.Runs, mark.Runs))
	}
	if turn.Mark.Actions != mark.Actions {
		moves = append(moves, fmt.Sprintf("actions %d to %d", turn.Mark.Actions, mark.Actions))
	}
	if len(moves) == 0 {
		return fmt.Sprintf("since gap %s turn %d nothing has moved: tasks, node runs and actions are as they were",
			turn.Gap, turn.Turn)
	}
	return fmt.Sprintf("since gap %s turn %d the epic has moved: %s", turn.Gap, turn.Turn, strings.Join(moves, "; "))
}

// listOrNone returns items joined by commas, or none when there are none.
func listOrNone(items []string) string {
	if len(items) == 0 {
		return "none"
	}
	return strings.Join(items, ", ")
}

// gapKeys returns the gap of each of turns once, in the order turns first name it.
func gapKeys(turns []store.GapTurn) []string {
	var keys []string
	for _, turn := range turns {
		if !slices.Contains(keys, turn.Gap) {
			keys = append(keys, turn.Gap)
		}
	}
	return keys
}

func decisionLines(epic store.ChangeRow, task string) ([]string, int) {
	choices := questionChoices(epic.Questions)
	lines := make([]string, 0, len(epic.Decisions)+1)
	cut := 0
	for _, decision := range epic.Decisions {
		if decision.ShippingInstruction() {
			continue
		}
		if !wholeDecision(decision, task) {
			short := firstSentence(decision.Text)
			if short != decision.Text {
				cut++
				decision.Text = short
			}
		}
		lines = append(lines, decisionLine(decision, choices[decision.Question]))
	}
	return lines, cut
}
