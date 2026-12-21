package enginehost

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/haikuprompt"
	"github.com/joshsymonds/orrery/internal/store"
)

// TestConversationSummaryHeadlessAsks covers the call's input and schema: the input holds the summary instruction, the
// session's title, its previous summary, its first prompt and its recent turns, in that order, and the schema requires
// both a headline and a summary.
func TestConversationSummaryHeadlessAsks(t *testing.T) {
	t.Parallel()
	start := headlineStart()
	st := newHeadlineFakeStore()
	st.addSession("e-asks", "fix the login redirect")
	st.setTitleAndSummary("e-asks", "Login work", "Earlier summary of the login work.")
	st.endTurn("e-asks", start,
		store.RecentTurn{Role: "user", Text: "fix the login redirect"},
		store.RecentTurn{Role: "assistant", Text: "Reading the redirect handler."},
	)
	haiku := &headlineFakeHaiku{reply: json.RawMessage(`{"headline":"Login fix","summary":"Fixing the redirect."}`)}
	startHeadlineLoop(t, st, haiku, start)
	if got := haiku.calls(); got != 1 {
		t.Fatalf("calls after the turn end = %d, want 1", got)
	}

	var schema struct {
		Required []string `json:"required"`
	}
	if err := json.Unmarshal([]byte(haiku.schemas[0]), &schema); err != nil {
		t.Fatalf("schema is not JSON: %v", err)
	}
	for _, field := range []string{"headline", "summary"} {
		if !slices.Contains(schema.Required, field) {
			t.Fatalf("schema requires %v, want %q among them", schema.Required, field)
		}
	}

	input := haiku.lastInput()
	if strings.Count(input, "fix the login redirect") != 1 {
		t.Fatal("the first request must appear once, with a reference in the recent turns")
	}
	parts := []string{
		"<title>\nLogin work\n</title>",
		"<previous_summary>\nEarlier summary of the login work.\n</previous_summary>",
		"<first_prompt>\nfix the login redirect\n</first_prompt>",
		"<recent_turns>\nuser: [same text as first_prompt]\nassistant: Reading the redirect handler.\n</recent_turns>",
		haikuprompt.ConversationSummaryInstruction,
	}
	last := -1
	for _, part := range parts {
		at := strings.Index(input, part)
		if at <= last {
			t.Fatalf("input = %q, want %q after the part before it", input, part)
		}
		last = at
	}
}

// TestConversationSummaryHeadlessStores covers the write: the trimmed headline and the trimmed summary of the reply are
// stored together.
func TestConversationSummaryHeadlessStores(t *testing.T) {
	t.Parallel()
	start := headlineStart()
	st := newHeadlineFakeStore()
	st.addSession("e-stores", "fix the login redirect")
	st.endTurn("e-stores", start, store.RecentTurn{Role: "assistant", Text: "Reading the redirect handler."})
	haiku := &headlineFakeHaiku{
		reply: json.RawMessage(`{"headline":"  Login redirect fix  ","summary":"  Fixing the login redirect.  "}`),
	}
	startHeadlineLoop(t, st, haiku, start)
	if got := st.headlineOf("e-stores"); got != "Login redirect fix" {
		t.Fatalf("headline = %q, want the trimmed reply", got)
	}
	if got := st.summaryOf("e-stores"); got != "Fixing the login redirect." {
		t.Fatalf("summary = %q, want the trimmed reply", got)
	}
}

// TestConversationSummaryHeadlessInterval covers the interval: a turn end within 5 minutes of the last write makes no
// call, and a turn end after the interval makes exactly one.
func TestConversationSummaryHeadlessInterval(t *testing.T) {
	t.Parallel()
	start := headlineStart()
	st := newHeadlineFakeStore()
	st.addSession("e-interval", "p")
	st.endTurn("e-interval", start, store.RecentTurn{Role: "assistant", Text: "first"})
	haiku := &headlineFakeHaiku{reply: json.RawMessage(`{"headline":"First headline","summary":"First summary"}`)}
	loop := startHeadlineLoop(t, st, haiku, start)
	if got := haiku.calls(); got != 1 {
		t.Fatalf("calls after the first turn end = %d, want 1", got)
	}

	st.endTurn("e-interval", start.Add(time.Minute), store.RecentTurn{Role: "assistant", Text: "second"})
	haiku.answer(json.RawMessage(`{"headline":"Second headline","summary":"Second summary"}`))
	loop.wakeAt(start.Add(time.Minute), "e-interval")
	if got := haiku.calls(); got != 1 {
		t.Fatalf("calls inside the interval = %d, want still 1", got)
	}
	if got := st.summaryOf("e-interval"); got != "First summary" {
		t.Fatalf("summary inside the interval = %q, want the first one", got)
	}

	st.endTurn("e-interval", start.Add(6*time.Minute), store.RecentTurn{Role: "assistant", Text: "third"})
	loop.wakeAt(start.Add(6*time.Minute), "e-interval")
	if got := haiku.calls(); got != 2 {
		t.Fatalf("calls after the interval = %d, want exactly one more", got)
	}
	if got := st.summaryOf("e-interval"); got != "Second summary" {
		t.Fatalf("summary after the interval = %q, want the second one", got)
	}
}

// TestConversationSummaryHeadlessBlankKeeps covers a blank reply summary: the headline is still written, and the stored
// summary is left as it was.
func TestConversationSummaryHeadlessBlankKeeps(t *testing.T) {
	t.Parallel()
	start := headlineStart()
	st := newHeadlineFakeStore()
	st.addSession("e-blank", "p")
	st.setTitleAndSummary("e-blank", "", "Earlier summary")
	st.endTurn("e-blank", start, store.RecentTurn{Role: "assistant", Text: "first"})
	haiku := &headlineFakeHaiku{reply: json.RawMessage(`{"headline":"Blank summary headline","summary":" \n "}`)}
	startHeadlineLoop(t, st, haiku, start)
	if got := st.headlineOf("e-blank"); got != "Blank summary headline" {
		t.Fatalf("headline = %q, want the reply's headline", got)
	}
	if got := st.summaryOf("e-blank"); got != "Earlier summary" {
		t.Fatalf("summary = %q, want the stored one kept", got)
	}
}
