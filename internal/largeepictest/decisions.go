// Package largeepictest builds the large epic the prompt tests of several packages share, and checks what their prompts
// give of it. Its data is invented.
package largeepictest

import (
	"fmt"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// The shape of the epic Epic builds: its decisions, its turns, the tasks orreryd's task records are about, the
// latest turn that recorded decisions, which is the turn before the running last one, and how many decisions each of
// those turns recorded.
const (
	DecisionCount   = 300
	TurnCount       = 40
	TaskCount       = 12
	LatestDeciding  = TurnCount - 1
	decisionsByTurn = 3
)

// The ids and texts of decisions Epic holds: the owner's, a conversation's and the one with no maker, the seq of
// orreryd's first record, and how many kinds of record orreryd's cycle through.
const (
	ConversationSession = "sess-7"
	ownerID             = "D1"
	conversationID      = "D2"
	ownerText           = "Keep the store on sqlite. The owner chose it over a second database."
	conversationText    = "Ship it behind the flag. The conversation settled the rollout."
	unknownID           = "old-6"
	recordKinds         = 3
	answered            = "answered"
)

// The questions the answers among Epic's decisions answer: Q1 answered with keep, Q2 with no choice, Q3 with split.
const (
	keepQuestion int64 = iota + 1
	countQuestion
	splitQuestion
)

// recordTail is what follows the first sentence of each of orreryd's records and each turn's decision, so a whole one
// is told from its first sentence.
const recordTail = " The record goes on with what orreryd read when it decided: the step it ran, the tree it ran at, " +
	"the gate's output it quoted and the reason it gave, which a step that needs it reads whole with the epic's read " +
	"command."

// Epic returns an epic of id with DecisionCount decisions and TurnCount turns. Its decisions are, in order: D1 by the
// owner; D2 by conversation ConversationSession; ans-3 answering Q1 with keep, by the owner; ans-4 answering Q2, which
// was answered with no choice, by the conversation; ans-5 answering Q3 with split, by orreryd; old-6 with no maker;
// then orreryd's own records, cycling through task rulings `T<n>-run-<i>`, task requests `T<n>-request-<i>` for tasks
// 1 to TaskCount, and planner action records `action-<i>-1-refused`. Every decision but the answers holds more than
// one sentence. Turns 1 to LatestDeciding are succeeded and each recorded three decisions of two sentences, and has
// seen every decision; turn TurnCount runs and has recorded none.
func Epic(id string) store.ChangeRow {
	owner := store.Maker{By: store.MakerOwner}
	conversation := store.Maker{By: store.MakerConversation, Session: ConversationSession}
	orreryd := store.Maker{By: store.MakerOrreryd}
	decisions := []store.EpicDecision{
		{ID: ownerID, Text: ownerText, Maker: owner},
		{ID: conversationID, Text: conversationText, Maker: conversation},
		{ID: "ans-3", Text: "Keep the flag on. It guards the rollout.", Question: keepQuestion, Maker: owner},
		{ID: "ans-4", Text: "Plan two tasks. One per package.", Question: countQuestion, Maker: conversation},
		{ID: "ans-5", Text: "Split the task. The planner asked for it.", Question: splitQuestion, Maker: orreryd},
		{ID: unknownID, Text: "Stored before makers were kept." + recordTail},
	}
	for i := range decisions {
		decisions[i].Seq = int64(i) + 1
	}
	for seq := int64(len(decisions)) + 1; seq <= DecisionCount; seq++ {
		decisions = append(decisions, store.EpicDecision{
			Seq: seq, ID: recordID(seq), Text: fmt.Sprintf("Record %d of orreryd.", seq) + recordTail, Maker: orreryd,
		})
	}
	turns := make([]store.EpicTurn, 0, TurnCount)
	for seq := int64(1); seq <= LatestDeciding; seq++ {
		turn := store.EpicTurn{Epic: id, Seq: seq, State: "succeeded", Seen: DecisionCount, Outline: "plan"}
		for n := 1; n <= decisionsByTurn; n++ {
			turn.Decisions = append(turn.Decisions, turnDecision(seq, n))
		}
		turns = append(turns, turn)
	}
	turns = append(turns, store.EpicTurn{Epic: id, Seq: TurnCount, State: "running", Seen: DecisionCount})
	return store.ChangeRow{
		ID:        id,
		Decisions: decisions,
		Questions: []store.EpicQuestion{
			{Seq: keepQuestion, Turn: keepQuestion, Text: "Keep the flag?", State: answered, Choice: "keep"},
			{Seq: countQuestion, Turn: countQuestion, Text: "How many tasks?", State: answered},
			{Seq: splitQuestion, Turn: splitQuestion, Text: "Split the task?", State: answered, Choice: "split"},
		},
		Turns: turns,
	}
}

// recordID returns the id of orreryd's record seq: a task ruling, a task request or a planner action record in turn,
// each task ruling and request about one of tasks 1 to TaskCount.
func recordID(seq int64) string {
	task := 1 + seq%TaskCount
	switch seq % recordKinds {
	case 0:
		return fmt.Sprintf("T%d-run-%d", task, seq)
	case 1:
		return fmt.Sprintf("T%d-request-%d", task, seq)
	default:
		return fmt.Sprintf("action-%d-1-refused", seq)
	}
}

// turnDecision returns decision n of turn seq, of two sentences.
func turnDecision(seq int64, n int) string {
	return fmt.Sprintf("Turn %d decision %d.", seq, n) + recordTail
}

// Summary says what a prompt's decisions of Epic(ID) are to hold: whether they list the latest deciding turn, and the
// label of the task whose decisions are whole, "" for none.
type Summary struct {
	ID    string
	Task  string
	Turns bool
}

// CheckDecisions fails tb unless prompt gives the decisions of Epic(want.ID) as want says: the owner's and the
// conversation's decisions and every answer whole; the decisions whose id begins with want.Task and a hyphen whole and
// every other task's record cut to its first sentence; orreryd's other records and the decision with no maker cut to
// their first sentence; when want.Turns, the latest deciding turn's decisions whole and each older turn's cut, and
// otherwise no turn line at all; the count of cut lines; and each read command once.
func CheckDecisions(tb testing.TB, prompt string, want Summary) {
	tb.Helper()
	epic := Epic(want.ID)
	lines := make(map[string]bool)
	for line := range strings.SplitSeq(prompt, "\n") {
		lines[line] = true
	}
	choices := map[int64]string{keepQuestion: "keep", splitQuestion: "split"}
	cut := 0
	for _, decision := range epic.Decisions {
		by := decision.Maker.By
		whole := by == store.MakerOwner || by == store.MakerConversation || decision.Question != 0 ||
			(want.Task != "" && strings.HasPrefix(decision.ID, want.Task+"-"))
		head := decisionHead(decision, choices[decision.Question]) + ": "
		if !whole {
			cut++
			checkCut(tb, prompt, lines, head, decision.Text)
			continue
		}
		if !lines[head+decision.Text] {
			tb.Errorf("prompt lacks decision %s whole: %q", decision.ID, head+decision.Text)
		}
	}
	if want.Turns {
		cut += checkTurns(tb, prompt, lines, epic.Turns)
	} else {
		for line := range lines {
			if strings.HasPrefix(line, "- turn ") {
				tb.Errorf("prompt lists a turn's decision, want none: %q", line)
			}
		}
	}
	if line := fmt.Sprintf("Lines cut to their first sentence: %d.", cut); !strings.Contains(prompt, line) {
		tb.Errorf("prompt lacks the count of cut lines %q", line)
	}
	for _, command := range []string{
		`change_get with {"id":"` + want.ID + `","part":"decision","decision":"<id>"}`,
		`change_get with {"id":"` + want.ID + `","part":"turn","turn":"<n>"}`,
	} {
		if n := strings.Count(prompt, command); n != 1 {
			tb.Errorf("prompt names %s %d times, want once", command, n)
		}
	}
}

// checkTurns fails tb unless prompt lists the decisions of turn LatestDeciding whole and each older turn's cut to its
// first sentence, each as `- turn n: `, and returns how many it cut.
func checkTurns(tb testing.TB, prompt string, lines map[string]bool, turns []store.EpicTurn) int {
	tb.Helper()
	cut := 0
	for _, turn := range turns {
		head := fmt.Sprintf("- turn %d: ", turn.Seq)
		for _, text := range turn.Decisions {
			if turn.Seq != LatestDeciding {
				cut++
				checkCut(tb, prompt, lines, head, text)
				continue
			}
			if !lines[head+text] {
				tb.Errorf("prompt lacks the latest deciding turn's decision whole: %q", head+text)
			}
		}
	}
	return cut
}

// checkCut fails tb unless lines hold head and the first sentence of text, and prompt does not hold text whole.
func checkCut(tb testing.TB, prompt string, lines map[string]bool, head, text string) {
	tb.Helper()
	first, _, _ := strings.Cut(text, " The record goes on")
	if !lines[head+first] {
		tb.Errorf("prompt lacks the line cut to its first sentence: %q", head+first)
	}
	if strings.Contains(prompt, text) {
		tb.Errorf("prompt holds whole a line it should cut: %q", head+text)
	}
}

// decisionHead returns the head of decision's line, up to its text: `- id (by maker)`, or `- id (answers Qn with
// choice, by maker)` for an answer, with no ` with choice` when the question was answered with none.
func decisionHead(decision store.EpicDecision, choice string) string {
	maker := decision.Maker.By
	switch maker {
	case "":
		maker = "unknown"
	case store.MakerConversation:
		maker += " " + decision.Maker.Session
	}
	switch {
	case decision.Question == 0:
		return fmt.Sprintf("- %s (by %s)", decision.ID, maker)
	case choice == "":
		return fmt.Sprintf("- %s (answers Q%d, by %s)", decision.ID, decision.Question, maker)
	default:
		return fmt.Sprintf("- %s (answers Q%d with %s, by %s)", decision.ID, decision.Question, choice, maker)
	}
}
