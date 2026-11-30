package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// ErrBadQuestion reports a planner question that CompleteTurn refuses. The error names the question and its first
// refusal, and the turn writes nothing.
var ErrBadQuestion = errors.New("bad planner question")

// The states a planner question moves through: open until it is answered, replaced by a later question, or overtaken
// when the epic moves on without its answer (overtakeQuestion).
const (
	QuestionOpen      = "open"
	QuestionAnswered  = "answered"
	QuestionReplaced  = "replaced"
	QuestionOvertaken = "overtaken"
)

// ChoiceOther is the choice of an answer in the owner's own words. A question offers it when it offers other
// (offersOther), and no question declares it.
const ChoiceOther = "other"

// ChoiceRetry is the choice a park question that is not final declares: ending the park and starting a turn on the
// waiting triggers. On a park question that a red run judged holding at base opens, it reruns the red run.
const ChoiceRetry = "retry"

// ChoiceDrop and ChoiceEnd are the choices a park question for a red run judged holding at base declares beside retry:
// dropping the Requirements the run found met, and ending the epic.
const (
	ChoiceDrop = "drop"
	ChoiceEnd  = "end"
)

// ParkLabel is the label of the questions orrery asks when it parks an epic. A planner question never takes it.
const ParkLabel = "park"

// GapsLabel is the label of the question orrery asks when an epic ends with gaps it cannot resolve. It is the label of
// the question EndEpicWithGaps opens.
const GapsLabel = "gaps"

// The choices a gaps question declares beside other: release the epic with its gaps, give the planner the owner's text
// as a correction, or close the epic as abandoned.
const (
	ChoiceRelease = "release"
	ChoiceCorrect = "correct"
	ChoiceClose   = "close"
)

// The advice a park question that is not final gives its retry choice: what retry does, why orrery recommends it, and
// how confident that recommendation is.
const (
	parkRetryDoes  = "end the park and start a turn on the waiting triggers, as orrery epic retry does"
	parkRetryWhy   = "no model judges a park; retry runs the epic again on its waiting triggers"
	parkConfidence = "low"
)

// The advice a park question for a red run judged holding at base gives: why orrery recommends retry, and how confident
// that recommendation is. A fresh judge is the check on a judgement that may have read the conclusion loosely.
const (
	metAtBaseWhy = "the judge read the conclusion as already holding at the base, " +
		"and a fresh judge checks that reading before anything is dropped"
	metAtBaseConfidence = "medium"
)

// EpicChoice is one declared choice of a question: its id, what choosing it does, and the ids of the confirmed ledger
// findings that choosing it settles with no code change. The closure round closes each finding the answered choice of
// a question closes, citing the answer, and starts no verifier for it. Waits is the wait spec choosing it holds the epic
// to, a JSON object written as a string and empty for none (ReadWaitSpec reads it). Releases is set on a choice that
// releases the epic, and its answer carries the release out (answerReleases).
type EpicChoice struct {
	ID       string   `json:"id"`
	Does     string   `json:"does"`
	Closes   []string `json:"closes,omitempty"`
	Waits    string   `json:"waits,omitempty"`
	Releases bool     `json:"releases,omitempty"`
}

// EpicQuestionInput is one question of a planner return: its label, its text, its declared choices, the choice it
// recommends with why and how confidently, and the question it replaces, "" or Q<n>.
type EpicQuestionInput struct {
	Label       string
	Text        string
	Choices     []EpicChoice
	Recommended string
	Why         string
	Confidence  string
	Replaces    string
	// OffersOther is whether the question offers other. The store sets it on each insert (offersOther); a caller leaves it
	// unset.
	OffersOther bool
}

// questionKind is the kind of question an epic opens, which decides whether the question offers other (offersOther).
type questionKind int

const (
	// kindPlanner is a question a planner turn asks, or the question of an orchestrator's ask. It offers other.
	kindPlanner questionKind = iota
	// kindGaps is the question of an epic that ends with gaps. It does not offer other.
	kindGaps
	// kindHeld is the question of a held epic. It does not offer other.
	kindHeld
	// kindPark is a park question, and the wait-deadline question (ReachWaitDeadline). It offers other only when the epic
	// has a running plan run or holds a planner park (parkOffersOther).
	kindPark
	// kindFinalPark is the park question of an epic in met_at_base. It declares no choice, so other is its one answer.
	kindFinalPark
	// kindMetAtBase is the park question of a Requirement an evidence run found met at the base. It offers other
	// whatever the epic holds: the rule of kindPark does not apply to it.
	kindMetAtBase
)

// offersOther reports whether a question of kind that epic opens offers other. A question kind a rule does not name is
// an error, so no question is opened with an offer no rule gave it. A park question reads the park epic holds, so its
// caller asks before it sets the park.
func offersOther(ctx context.Context, queries *sqlcgen.Queries, epic string, kind questionKind) (bool, error) {
	switch kind {
	case kindPlanner, kindFinalPark, kindMetAtBase:
		return true, nil
	case kindGaps, kindHeld:
		return false, nil
	case kindPark:
		return parkOffersOther(ctx, queries, epic)
	}
	return false, fmt.Errorf("epic %s: question kind %d has no rule for other", epic, kind)
}

// parkOffersOther reports whether a park question of epic offers other: the epic has a running plan run, or it holds a
// planner park, one the planner answers. The owner's words then have a planner to reach, so a stall park opened for
// having no plan run offers none.
func parkOffersOther(ctx context.Context, queries *sqlcgen.Queries, epic string) (bool, error) {
	runs, err := queries.ListEpicNodeRuns(ctx, epic)
	if err != nil {
		return false, fmt.Errorf("list node runs of epic %s: %w", epic, err)
	}
	if slices.ContainsFunc(runs, runningPlanRun) {
		return true, nil
	}
	head, err := epicHead(ctx, queries, epic)
	if err != nil {
		return false, err
	}
	return plannerParked(head.Parked, head.ParkClass), nil
}

// runningPlanRun reports whether run is a plan run that is running, the run the stall check looks for (hasRunningPlan).
func runningPlanRun(run sqlcgen.EpicNodeRun) bool {
	return run.Kind == "plan" && run.State == NodeRunning
}

// parkKindOf returns the kind of park question an epic opens when its head row is head: a final park when the epic is
// met_at_base, and a park otherwise (parkQuestion).
func parkKindOf(head sqlcgen.Epic) questionKind {
	if head.Phase == phaseMetAtBase {
		return kindFinalPark
	}
	return kindPark
}

// parkQuestionKind returns the kind of park question a park of class opens on epic: the met-at-base park's own kind
// when class is ParkClassMetAtBase, and otherwise the kind parkKindOf gives the epic's head row.
func parkQuestionKind(
	ctx context.Context, queries *sqlcgen.Queries, epic string, class ParkClass,
) (questionKind, error) {
	if class == ParkClassMetAtBase {
		return kindMetAtBase, nil
	}
	head, err := epicHead(ctx, queries, epic)
	if err != nil {
		return 0, err
	}
	return parkKindOf(head), nil
}

// minChoices is the fewest choices a question declares.
const minChoices = 2

// kebabLabel matches a label: lowercase letters and digits in words joined by single hyphens.
var kebabLabel = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// QuestionRefusals returns the rules question breaks, one `field: reason` line per broken rule, in the order the rules
// are stated here, and none when question passes. A question passes when its label is kebab-case and not park, its text
// is not empty, it declares at least two choices, each with an id that is not empty, other or named twice, a does that
// is not empty, and closes that names no id empty or twice and each id in its does, it recommends one of its choices
// with a why that is not empty, its confidence is low, medium or high, and its replaces is "" or Q<n> with n >= 1. A
// choice that declares waits reads as a wait spec (ReadWaitSpec), and declares no releases beside them.
func QuestionRefusals(question EpicQuestionInput) []string {
	var refusals []string
	switch {
	case question.Label == "":
		refusals = append(refusals, "label: empty")
	case !kebabLabel.MatchString(question.Label):
		refusals = append(refusals, "label: not kebab-case")
	case question.Label == ParkLabel:
		refusals = append(refusals, "label: park is reserved for orrery")
	}
	if question.Text == "" {
		refusals = append(refusals, "text: empty")
	}
	if len(question.Choices) < minChoices {
		refusals = append(refusals, "choices: fewer than two choices")
	}
	refusals = append(refusals, choiceRefusals(question.Choices)...)
	recommends := question.Recommended != "" && slices.ContainsFunc(question.Choices, func(choice EpicChoice) bool {
		return choice.ID == question.Recommended
	})
	if !recommends {
		refusals = append(refusals, "recommended: names no declared choice")
	}
	if question.Why == "" {
		refusals = append(refusals, "why: empty")
	}
	if !slices.Contains([]string{"low", "medium", "high"}, question.Confidence) {
		refusals = append(refusals, "confidence: not low, medium or high")
	}
	if _, ok := replacesSeq(question.Replaces); !ok {
		refusals = append(refusals, "replaces: not empty or Q<n> with n >= 1")
	}
	return refusals
}

// choiceRefusals returns the refusals of the declared choices, each named by its position: an id that is empty, other
// or named twice, an empty does, then the refusals of its closes (closesRefusals) and of its waits and releases
// (waitsRefusals).
func choiceRefusals(choices []EpicChoice) []string {
	var refusals []string
	ids := make(map[string]bool, len(choices))
	for i, choice := range choices {
		switch {
		case choice.ID == "":
			refusals = append(refusals, fmt.Sprintf("choices[%d].id: empty", i))
		case choice.ID == ChoiceOther:
			refusals = append(refusals, fmt.Sprintf("choices[%d].id: other is offered by orrery", i))
		case ids[choice.ID]:
			refusals = append(refusals, fmt.Sprintf("choices[%d].id: named twice", i))
		}
		ids[choice.ID] = true
		if choice.Does == "" {
			refusals = append(refusals, fmt.Sprintf("choices[%d].does: empty", i))
		}
		refusals = append(refusals, closesRefusals(i, choice)...)
		refusals = append(refusals, waitsRefusals(i, choice)...)
	}
	return refusals
}

// waitsRefusals returns the refusals of the waits and releases of choice, the choice at position i: one line when its
// waits do not read with ReadWaitSpec, which refuses a condition that lacks a field too, and one line when it declares
// both waits and releases. A choice that declares no waits reads none.
func waitsRefusals(i int, choice EpicChoice) []string {
	if choice.Waits == "" {
		return nil
	}
	var refusals []string
	if _, lines := ReadWaitSpec(choice.Waits); len(lines) != 0 {
		refusals = append(refusals, fmt.Sprintf("choices[%d].waits: does not read: %s", i, lines[0]))
	}
	if choice.Releases {
		refusals = append(refusals, fmt.Sprintf(
			"choices[%d]: declares both waits and releases; a choice holds the epic to a wait or releases it, "+
				"not both", i))
	}
	return refusals
}

// closesRefusals returns the refusals of the closes of choice, the choice at position i, each named by its position in
// closes: an id that is empty, one named twice, and one its does does not name. A choice that closes a finding says so
// in its does, so an owner who reads only does sees every finding that choosing it closes.
func closesRefusals(i int, choice EpicChoice) []string {
	var refusals []string
	named := make(map[string]bool, len(choice.Closes))
	for j, finding := range choice.Closes {
		switch {
		case finding == "":
			refusals = append(refusals, fmt.Sprintf("choices[%d].closes[%d]: empty", i, j))
		case named[finding]:
			refusals = append(refusals, fmt.Sprintf("choices[%d].closes[%d]: named twice", i, j))
		case !strings.Contains(choice.Does, finding):
			refusals = append(refusals, fmt.Sprintf("choices[%d].closes[%d]: %s is not named in does", i, j, finding))
		}
		named[finding] = true
	}
	return refusals
}

// checkQuestions returns ErrBadQuestion for the first question that breaks a rule of QuestionRefusals. The error names
// the question by its position and label, and gives its first refusal.
func checkQuestions(questions []EpicQuestionInput) error {
	for i, question := range questions {
		if refusals := QuestionRefusals(question); len(refusals) != 0 {
			return fmt.Errorf("%w: question %d %q: %s", ErrBadQuestion, i+1, question.Label, refusals[0])
		}
	}
	return nil
}

// replacesRef matches a replaces value that names a question: Q<n> with n >= 1 and no leading zero.
var replacesRef = regexp.MustCompile(`^Q[1-9][0-9]*$`)

// replacesSeq returns the seq a replaces value names: 0 for "", and n for Q<n>. ok is false for any other value, and
// for a seq that does not fit an int64.
func replacesSeq(replaces string) (int64, bool) {
	if replaces == "" {
		return 0, true
	}
	if !replacesRef.MatchString(replaces) {
		return 0, false
	}
	seq, err := strconv.ParseInt(replaces[1:], 10, 64)
	return seq, err == nil
}

// replaceQuestion closes the question replaces of epic when it is open: it becomes replaced, with replacedBy set to the
// seq of the question that replaces it. An answered or replaced question closes nothing. A question epic does not hold
// is ErrBadQuestion.
func replaceQuestion(ctx context.Context, queries *sqlcgen.Queries, epic string, replaces, replacedBy int64) error {
	stored, err := queries.GetEpicQuestion(ctx, sqlcgen.GetEpicQuestionParams{Epic: epic, Seq: replaces})
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: replaces Q%d: no such question", ErrBadQuestion, replaces)
	}
	if err != nil {
		return fmt.Errorf("read question %d of epic %s: %w", replaces, epic, err)
	}
	if stored.State != QuestionOpen {
		return nil
	}
	if _, err = queries.SetEpicQuestionReplaced(ctx, sqlcgen.SetEpicQuestionReplacedParams{
		ReplacedBy: replacedBy, Epic: epic, Seq: replaces,
	}); err != nil {
		return fmt.Errorf("replace question %d of epic %s: %w", replaces, epic, err)
	}
	return nil
}

// parkQuestion returns the question a park with reason asks. A park that is not final declares retry and recommends it.
// A final park declares no choice and recommends none, so only other is offered.
func parkQuestion(reason string, final bool) EpicQuestionInput {
	question := EpicQuestionInput{Label: ParkLabel, Text: reason, Choices: []EpicChoice{}}
	if !final {
		question.Choices = []EpicChoice{{ID: ChoiceRetry, Does: parkRetryDoes}}
		question.Recommended, question.Why, question.Confidence = ChoiceRetry, parkRetryWhy, parkConfidence
	}
	return question
}

// metAtBaseQuestion returns the question the park of an evidence run that judged the Requirements in met holding at base
// asks. It offers retry, which reruns the run, drop, which marks the Requirements dropped as met, and end, which ends the
// epic, and it recommends retry.
func metAtBaseQuestion(reason string, met []string) EpicQuestionInput {
	ids := strings.Join(met, ", ")
	return EpicQuestionInput{
		Label: ParkLabel,
		Text:  reason,
		Choices: []EpicChoice{
			{ID: ChoiceRetry, Does: "run the red check of " + ids + " again with a fresh judge"},
			{ID: ChoiceDrop, Does: "drop " + ids + " as already met, recorded as your decision, " +
				"and go on without their red"},
			{ID: ChoiceEnd, Does: "end the epic"},
		},
		Recommended: ChoiceRetry,
		Why:         metAtBaseWhy,
		Confidence:  metAtBaseConfidence,
	}
}

// insertParkQuestion opens question, a park question, for epic in the caller's write, as the next question seq of epic,
// and returns that seq. An open park question of epic is replaced by it, as a planner question replaces the question it
// names. A park leaves at most one park question open, so one park replaces at most one.
func insertParkQuestion(
	ctx context.Context,
	queries *sqlcgen.Queries,
	epic string,
	question EpicQuestionInput,
) (int64, error) {
	open, err := queries.ListOpenEpicParkQuestions(ctx, epic)
	if err != nil {
		return 0, fmt.Errorf("read open park questions of epic %s: %w", epic, err)
	}
	highest, err := queries.MaxEpicQuestionSeq(ctx, epic)
	if err != nil {
		return 0, fmt.Errorf("read question count of epic %s: %w", epic, err)
	}
	seq := highest + 1
	var replaces int64
	for _, stored := range open {
		if _, err = queries.SetEpicQuestionReplaced(ctx, sqlcgen.SetEpicQuestionReplacedParams{
			ReplacedBy: seq, Epic: epic, Seq: stored.Seq,
		}); err != nil {
			return 0, fmt.Errorf("replace park question %d of epic %s: %w", stored.Seq, epic, err)
		}
		replaces = stored.Seq
	}
	choices, err := json.Marshal(question.Choices)
	if err != nil {
		return 0, fmt.Errorf("choices of park question %d of epic %s: %w", seq, epic, err)
	}
	if err = queries.InsertEpicQuestion(withEpicEvent(ctx), sqlcgen.InsertEpicQuestionParams{
		Epic: epic, Seq: seq, Turn: 0, Text: question.Text, Label: question.Label, Choices: string(choices),
		Recommended: question.Recommended, Why: question.Why, Confidence: question.Confidence, Replaces: replaces,
		OffersOther: boolInt(question.OffersOther),
	}); err != nil {
		return 0, fmt.Errorf("insert park question %d of epic %s: %w", seq, epic, err)
	}
	return seq, nil
}

// choicesOf decodes the JSON array of choices a question stores.
func choicesOf(stored string) ([]EpicChoice, error) {
	var choices []EpicChoice
	if err := json.Unmarshal([]byte(stored), &choices); err != nil {
		return nil, fmt.Errorf("decode choices: %w", err)
	}
	return choices, nil
}
