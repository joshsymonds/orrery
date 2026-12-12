package planner

import (
	"fmt"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// otherLastLine is the last line of a question event or a park event, which names the tools that read and answer it.
const otherLastLine = "change_get with part question and question Q1 reads it whole; change_answer answers it, " +
	"and change_escalate takes it to the owner."

// otherLine is the line that offers the owner other, when the question offers it.
const otherLine = "  other: answer in your own words"

// TestOtherWhereReadOfferedLines checks that the owner's notice and the steerer's question event list the other line
// when the question they show offers other, and do not when it does not.
func TestOtherWhereReadOfferedLines(t *testing.T) {
	t.Parallel()
	for _, offers := range []bool{true, false} {
		t.Run(fmt.Sprintf("offers_other_%t", offers), func(t *testing.T) {
			t.Parallel()
			checkOtherLines(t, offers)
		})
	}
}

// linesOf joins the lines of each group, in order, with newlines.
func linesOf(groups ...[]string) string {
	var lines []string
	for _, group := range groups {
		lines = append(lines, group...)
	}
	return strings.Join(lines, "\n")
}

// checkOtherLines checks the notice and the question event of a planner question and of a park question, each offering
// other as offers says. Each keeps its choices and recommendation, so the other line is the one difference.
func checkOtherLines(t *testing.T, offers bool) {
	t.Helper()
	const (
		head   = "Q1 which-store: which store?"
		first  = "  first: Keep the plan in the epic tables."
		second = "  second: Write the plan to a file."
		rec    = "  recommended: first (high): The tables already hold the epic."
	)
	var other []string
	if offers {
		other = []string{otherLine}
	}
	entry := store.EpicAttention{Epic: "orrery-other/epic", Title: "Other offered"}
	choices := []store.EpicChoice{
		{ID: "first", Does: "Keep the plan in the epic tables."},
		{ID: "second", Does: "Write the plan to a file."},
	}
	question := store.EpicQuestion{
		Seq: 1, Turn: 1, Label: "which-store", Text: "which store?", State: store.QuestionOpen, Choices: choices,
		Recommended: "first", Why: "The tables already hold the epic.", Confidence: "high", OffersOther: offers,
	}

	questionEntry := entry
	questionEntry.Open = []store.EpicQuestion{question}
	wantNotice := linesOf([]string{head, first, second}, other, []string{rec})
	if got := bodyOf(needQuestions, questionEntry); got != wantNotice {
		t.Errorf("question notice = %q, want %q", got, wantNotice)
	}
	kind, event := questionEventOf(entry, question)
	wantEvent := linesOf(
		[]string{epicHeading(entry) + " asks a question.", head, first, second}, other, []string{rec, otherLastLine},
	)
	if kind != store.CallerKindQuestion || event != wantEvent {
		t.Errorf("question event = %q (kind %q), want %q (kind %q)",
			event, kind, wantEvent, store.CallerKindQuestion)
	}

	const parked = "parked: credit ran out"
	park := store.EpicQuestion{
		Seq: 1, Turn: 0, Text: "credit ran out", State: store.QuestionOpen, Label: store.ParkLabel, Choices: choices,
		Recommended: "first", Why: "The tables already hold the epic.", Confidence: "high", OffersOther: offers,
	}
	parkEntry := entry
	parkEntry.Parked = "credit ran out"
	parkEntry.Open = []store.EpicQuestion{park}
	wantParkNotice := linesOf([]string{"Q1 park:", first, second}, other, []string{rec, parked})
	if got := bodyOf(needPark, parkEntry); got != wantParkNotice {
		t.Errorf("park notice = %q, want %q", got, wantParkNotice)
	}
	parkKind, parkEvent := questionEventOf(parkEntry, park)
	wantParkEvent := linesOf(
		[]string{epicHeading(entry) + " is parked.", "Q1 park:", first, second}, other,
		[]string{rec, parked, otherLastLine},
	)
	if parkKind != store.CallerKindPark || parkEvent != wantParkEvent {
		t.Errorf("park event = %q (kind %q), want %q (kind %q)",
			parkEvent, parkKind, wantParkEvent, store.CallerKindPark)
	}
}
