package planner

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

func TestPlannerOmitsShippingHistoryFromNewNotes(t *testing.T) {
	t.Parallel()
	owner := store.Maker{By: store.MakerOwner}
	epic := store.ChangeRow{
		ID:    "epic-5",
		Turns: []store.EpicTurn{{Seq: 1, State: "failed", Seen: 1}, {Seq: 2, State: "running"}},
		Decisions: []store.EpicDecision{
			{Seq: 1, ID: "seed", Maker: owner, Text: "already seen"},
			{Seq: 2, ID: "shipping:2", Maker: owner, Text: `{"instruction":"ship alone"}`},
			{Seq: 3, ID: "shipping:3", Maker: owner, Text: `{"instruction":"ship together"}`},
			{Seq: 4, ID: "shipping:4", Maker: owner, Text: `{"instruction":""}`},
			{Seq: 5, ID: "note", Maker: owner, Text: "keep the schema"},
			{Seq: 6, ID: "shipping:6", Maker: owner, Text: `{"instruction":"wait","until":"2023-11-14T22:15:00Z"}`},
			{Seq: 7, ID: "shipping:7", Maker: owner, Text: `{"instruction":"expedite"}`},
		},
	}
	prompt := promptOf(t, epic, 2, nil)
	_, notes, _ := strings.Cut(prompt, "## New notes\n")
	notes, _, _ = strings.Cut(notes, "\n\n")
	if strings.Count(prompt, "keep the schema") != 1 {
		t.Error("the full new owner note must appear once")
	}
	if notes != "- note (by owner, see Decisions)" {
		t.Errorf("New notes = %q, want only the unseen owner note", notes)
	}
	if strings.Contains(prompt, "shipping:") || strings.Contains(prompt, `"instruction":`) {
		t.Error("planner prompt includes shipping history")
	}
}
