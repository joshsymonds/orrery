package store

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"
)

// TestConversationSummaryHeadlineDueRows covers the title and conversation summary of the due rows: a due row carries its
// stored title and summary, and SetSessionHeadline writes the headline, the summary and the write time together, with a
// blank summary leaving the stored one.
func TestConversationSummaryHeadlineDueRows(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := headlineStore(t)
	t0 := engineNowAt().Unix()
	if err := s.SetSessionTitle(ctx, "e-due", "Due title"); err != nil {
		t.Fatalf("SetSessionTitle e-due: %v", err)
	}
	if err := s.SetSessionHeadline(ctx, "e-resumed", "Resumed", "Earlier summary", time.Unix(t0-200, 0)); err != nil {
		t.Fatalf("SetSessionHeadline e-resumed: %v", err)
	}

	got, err := s.HeadlineDueSessions(ctx)
	if err != nil {
		t.Fatalf("HeadlineDueSessions: %v", err)
	}
	want := []HeadlineDueSession{
		{ID: "e-due", Dir: "/work/due", Title: "Due title", FirstPrompt: "first prompt", TurnAt: t0 - 100},
		{
			ID: "e-resumed", Dir: "/work/resumed", FirstPrompt: "first prompt", ConversationSummary: "Earlier summary",
			TurnAt: t0 - 100, HeadlineAt: t0 - 200,
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("HeadlineDueSessions:\n got %+v\nwant %+v", got, want)
	}
	due, ok, err := s.HeadlineDueSession(ctx, "e-due")
	if err != nil || !ok || due != want[0] {
		t.Fatalf("HeadlineDueSession e-due = %+v, %t, %v; want %+v, true, nil", due, ok, err, want[0])
	}

	at := time.Unix(t0-50, 0)
	if err := s.SetSessionHeadline(ctx, "e-resumed", "Resumed again", "  Rewritten summary  ", at); err != nil {
		t.Fatalf("SetSessionHeadline rewrite: %v", err)
	}
	row, err := s.fixtureQueries().GetSession(ctx, "e-resumed")
	if err != nil {
		t.Fatalf("GetSession: %v", err)
	}
	if row.Headline != "Resumed again" || row.HeadlineAt != at.Unix() ||
		row.ConversationSummary != "Rewritten summary" {
		t.Fatalf("e-resumed after a write = %q at %d with summary %q; want the headline at %d and the trimmed summary",
			row.Headline, row.HeadlineAt, row.ConversationSummary, at.Unix())
	}

	blankAt := at.Add(10 * time.Second)
	if err := s.SetSessionHeadline(ctx, "e-resumed", "Resumed third", " ", blankAt); err != nil {
		t.Fatalf("SetSessionHeadline blank summary: %v", err)
	}
	row, err = s.fixtureQueries().GetSession(ctx, "e-resumed")
	if err != nil {
		t.Fatalf("GetSession after a blank summary: %v", err)
	}
	if row.Headline != "Resumed third" || row.HeadlineAt != blankAt.Unix() ||
		row.ConversationSummary != "Rewritten summary" {
		t.Fatalf("e-resumed after a blank summary = %q at %d with summary %q; want the headline and the kept summary",
			row.Headline, row.HeadlineAt, row.ConversationSummary)
	}
}

// TestConversationSummaryHeadlessSummaryIsCutTo240Runes covers the cut of a stored summary: a summary longer than 240
// runes is stored as its first 240 runes, counted in runes rather than bytes.
func TestConversationSummaryHeadlessSummaryIsCutTo240Runes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := headlineStore(t)
	long := strings.Repeat("é", 300)
	if err := s.SetSessionHeadline(ctx, "e-idle", "Idle work", long, time.Unix(engineNowAt().Unix(), 0)); err != nil {
		t.Fatalf("SetSessionHeadline: %v", err)
	}
	row, err := s.fixtureQueries().GetSession(ctx, "e-idle")
	if err != nil {
		t.Fatalf("GetSession: %v", err)
	}
	if want := strings.Repeat("é", 240); row.ConversationSummary != want {
		t.Fatalf("stored summary has %d runes, want its first 240", len([]rune(row.ConversationSummary)))
	}
}
