package server

import (
	"github.com/joshsymonds/orrery/internal/store/pgtest"

	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

const (
	headlessAlphaID = "0123456789abcdef0123456789abcdef"
	headlessBetaID  = "fedcba9876543210fedcba9876543210"
	headlessStepID  = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	headlessOldID   = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

// openHeadlessStore opens the writer for the store at path. The test closes it before reading.
func openHeadlessStore(t *testing.T, path string) *store.Store {
	t.Helper()
	storetest.Seed(t, path)
	s, err := store.Open(t.Context(), path, storetest.NoSync())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	return s
}

// optionalString returns a pointer to value, for an EngineChanges field.
func optionalString(value string) *string {
	return &value
}

// applyHeadless applies ops to s in one write stamped at at.
func applyHeadless(t *testing.T, s *store.Store, at time.Time, ops ...store.EngineOp) {
	t.Helper()
	if err := s.ApplyEngine(t.Context(), ops, at); err != nil {
		t.Fatalf("ApplyEngine: %v", err)
	}
}

// listHeadlessClient returns the Sessions client over the store at path.
func listHeadlessClient(t *testing.T, path string) orreryv1connect.SessionsClient {
	t.Helper()
	return sessionsClient(t, store.NewReader(path))
}

// expectHeadlessCode calls ListHeadless and fails the test unless the call fails with want.
func expectHeadlessCode(t *testing.T, client orreryv1connect.SessionsClient, want connect.Code) {
	t.Helper()
	_, err := client.ListHeadless(t.Context(), connect.NewRequest(&orreryv1.ListHeadlessRequest{}))
	if err == nil {
		t.Fatalf("ListHeadless succeeded, want code %v", want)
	}
	if got := connect.CodeOf(err); got != want {
		t.Fatalf("ListHeadless code: got %v (%v), want %v", got, err, want)
	}
}

// stamp is the unix seconds of at as the store and the proto carry it.
func stamp(at time.Time) string {
	return strconv.FormatInt(at.Unix(), 10)
}

func TestListHeadlessAnswersRecentEngineRows(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openHeadlessStore(t, path)
	now := time.Now()

	// alpha is waiting on a question, and its newest reply is older than the question.
	applyHeadless(t, s, now.Add(-3*time.Hour), store.EngineAdd{
		ID: headlessAlphaID, Dir: "/work/alpha", State: "idle", Harness: "codex", Model: "gpt-5",
	})
	applyHeadless(t, s, now.Add(-2*time.Hour), store.EngineBlock{
		ID: headlessAlphaID, Kind: "text", Role: "assistant", MessageID: "m-1", Text: "Working on it.",
	})
	applyHeadless(t, s, now.Add(-time.Hour), store.EngineSet{ID: headlessAlphaID, Changes: store.EngineChanges{
		State:    optionalString("waiting"),
		Seen:     optionalString(stamp(now.Add(-30 * time.Minute))),
		Question: optionalString("Run tests?"),
	}})

	// beta is working, and its summary is its newest reply.
	applyHeadless(t, s, now.Add(-4*time.Hour), store.EngineAdd{ID: headlessBetaID, Dir: "/work/beta", State: "working"})
	applyHeadless(t, s, now.Add(-3*time.Hour), store.EngineBlock{
		ID: headlessBetaID, Kind: "text", Role: "assistant", MessageID: "m-2", Text: "Earlier.",
	})
	applyHeadless(t, s, now.Add(-10*time.Minute), store.EngineBlock{
		ID: headlessBetaID, Kind: "text", Role: "assistant", MessageID: "m-3", Text: "All done.",
	})

	// The step row has an event in the window, and the old row's only event is past the retention window.
	applyHeadless(t, s, now, store.StepAdd{
		ID: headlessStepID, Agent: "implementer", Prompt: "p", Schema: "{}", Workspace: "/w", Revision: "r",
		Worktree: "/w", DoneValue: "done",
	})
	applyHeadless(t, s, now.Add(-15*24*time.Hour), store.EngineAdd{ID: headlessOldID, Dir: "/work/old", State: "idle"})
	applyHeadless(t, s, now.Add(-15*24*time.Hour), store.EngineBlock{
		ID: headlessOldID, Kind: "text", Role: "assistant", MessageID: "m-4", Text: "Stale.",
	})
	insertStepEvent(t, path, headlessStepID, now)
	if err := s.Close(); err != nil {
		t.Fatalf("Close store: %v", err)
	}

	got, err := listHeadlessClient(t, path).ListHeadless(
		t.Context(),
		connect.NewRequest(&orreryv1.ListHeadlessRequest{}),
	)
	if err != nil {
		t.Fatalf("ListHeadless: %v", err)
	}
	want := &orreryv1.ListHeadlessResponse{
		Sessions: []*orreryv1.HeadlessSession{
			{
				Id:          headlessAlphaID,
				Harness:     "codex",
				Model:       "gpt-5",
				Dir:         "/work/alpha",
				Label:       "alpha",
				State:       "waiting",
				Changed:     now.Add(-time.Hour).Unix(),
				Seen:        now.Add(-30 * time.Minute).Unix(),
				Summary:     "Run tests?",
				Question:    "Run tests?",
				NewestReply: now.Add(-2 * time.Hour).Unix(),
				Started:     now.Add(-3 * time.Hour).Unix(),
			},
			{
				Id:          headlessBetaID,
				Dir:         "/work/beta",
				Label:       "beta",
				State:       "working",
				Changed:     now.Add(-4 * time.Hour).Unix(),
				Seen:        0,
				Summary:     "All done.",
				Question:    "",
				NewestReply: now.Add(-10 * time.Minute).Unix(),
				Started:     now.Add(-4 * time.Hour).Unix(),
			},
		},
	}
	if !proto.Equal(got.Msg, want) {
		t.Fatalf("ListHeadless: got %v, want %v", got.Msg, want)
	}
}

// insertStepEvent appends one engine event to the session id through a second connection, so a step row has an
// event in the retention window.
func insertStepEvent(t *testing.T, path, id string, at time.Time) {
	t.Helper()
	db, err := pgtest.Open(t, path)
	if err != nil {
		t.Fatalf("open store for step event: %v", err)
	}
	_, execErr := pgtest.ExecContext(
		t.Context(), db,
		"INSERT INTO events (session_id, kind, at, payload) VALUES ($1, 'engine_block', $2, '{}')",
		id, at.Unix(),
	)
	if closeErr := db.Close(); closeErr != nil {
		t.Fatalf("close store after step event: %v", closeErr)
	}
	if execErr != nil {
		t.Fatalf("insert step event: %v", execErr)
	}
}

func TestListHeadlessSummaryFollowsStateAndCutsToRunes(t *testing.T) {
	t.Parallel()
	type row struct {
		state, question, reason, reply, want string
	}
	cases := []row{
		{state: "waiting", question: "Run the migration?", reply: "Looking now.", want: "Run the migration?"},
		{state: "waiting", reply: "Still looking.", want: "Still looking."},
		{state: "failed", reason: "rate limited", reply: "Trying.", want: "rate limited"},
		{state: "interrupted", reason: "daemon restarted", reply: "Halfway.", want: "daemon restarted"},
		{state: "failed", reply: "Gave up.", want: "Gave up."},
		{state: "working", reason: "stale reason", reply: "Going.", want: "Going."},
		{state: "working", reply: strings.Repeat("r", 400), want: strings.Repeat("r", 300)},
		{state: "working", reply: strings.Repeat("é", 400), want: strings.Repeat("é", 300)},
	}

	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openHeadlessStore(t, path)
	now := time.Now()
	ids := make([]string, len(cases))
	for i, c := range cases {
		ids[i] = fmt.Sprintf("%032x", i+1)
		applyHeadless(t, s, now.Add(-2*time.Hour), store.EngineAdd{ID: ids[i], Dir: "/work/case", State: c.state})
		if c.reply != "" {
			applyHeadless(t, s, now.Add(-time.Hour), store.EngineBlock{
				ID: ids[i], Kind: "text", Role: "assistant", MessageID: "m", Text: c.reply,
			})
		}
		applyHeadless(t, s, now, store.EngineSet{ID: ids[i], Changes: store.EngineChanges{
			Question: optionalString(c.question), Reason: optionalString(c.reason),
		}})
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close store: %v", err)
	}

	got, err := listHeadlessClient(t, path).ListHeadless(
		t.Context(),
		connect.NewRequest(&orreryv1.ListHeadlessRequest{}),
	)
	if err != nil {
		t.Fatalf("ListHeadless: %v", err)
	}
	if len(got.Msg.GetSessions()) != len(cases) {
		t.Fatalf("ListHeadless: got %d sessions, want %d", len(got.Msg.GetSessions()), len(cases))
	}
	for i, session := range got.Msg.GetSessions() {
		if session.GetId() != ids[i] {
			t.Fatalf("session %d: id %q, want %q", i, session.GetId(), ids[i])
		}
		if session.GetSummary() != cases[i].want {
			t.Fatalf("session %d (%s): summary %q, want %q", i, cases[i].state, session.GetSummary(), cases[i].want)
		}
	}
}

func TestListHeadlessReturnsUnavailableWhenReaderIsNil(t *testing.T) {
	t.Parallel()
	expectHeadlessCode(t, sessionsClient(t, nil), connect.CodeUnavailable)
}

func TestListHeadlessReturnsUnavailableWhenStoreIsMissing(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "absent", "orrery.db")
	expectHeadlessCode(t, listHeadlessClient(t, path), connect.CodeUnavailable)
}

func TestListHeadlessReturnsInternalWhenStampDoesNotParse(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openHeadlessStore(t, path)
	applyHeadless(t, s, time.Now(), store.EngineAdd{ID: headlessAlphaID, Dir: "/work/alpha", State: "idle"})
	if err := s.Close(); err != nil {
		t.Fatalf("Close store: %v", err)
	}
	db, err := pgtest.Open(t, path)
	if err != nil {
		t.Fatalf("open store to corrupt changed: %v", err)
	}
	_, execErr := pgtest.ExecContext(
		t.Context(), db,
		"UPDATE sessions SET changed = 'not-a-number' WHERE id = $1",
		headlessAlphaID,
	)
	if closeErr := db.Close(); closeErr != nil {
		t.Fatalf("close store after corrupt changed: %v", closeErr)
	}
	if execErr != nil {
		t.Fatalf("corrupt changed: %v", execErr)
	}

	_, err = listHeadlessClient(t, path).ListHeadless(
		t.Context(),
		connect.NewRequest(&orreryv1.ListHeadlessRequest{}),
	)
	if got := connect.CodeOf(err); got != connect.CodeInternal {
		t.Fatalf("ListHeadless code: got %v (%v), want %v", got, err, connect.CodeInternal)
	}
	if strings.Contains(err.Error(), "invalid syntax") {
		t.Fatalf("ListHeadless echoed parse detail: %v", err)
	}
}

func TestListHeadlessReturnsInternalWithoutStoreDetail(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
	if err := os.WriteFile(path, []byte("this file is not a sqlite database and has no header"), 0o600); err != nil {
		t.Fatalf("write garbage store: %v", err)
	}

	_, err := listHeadlessClient(t, path).ListHeadless(
		t.Context(),
		connect.NewRequest(&orreryv1.ListHeadlessRequest{}),
	)
	if got := connect.CodeOf(err); got != connect.CodeInternal {
		t.Fatalf("ListHeadless code: got %v (%v), want %v", got, err, connect.CodeInternal)
	}
	if strings.Contains(err.Error(), "database") {
		t.Fatalf("ListHeadless echoed store detail: %v", err)
	}
}

// labelPrompt is a first prompt whose words run over a line break and whose label cut falls inside a word.
const labelPrompt = "Refactor the billing module so\n every invoice lines up with the ledger, then add tests for the rounding edge cases"

// listedSessions lists the headless sessions of the store at path through a server whose clock is now, and returns each
// session by id.
func listedSessions(t *testing.T, path string, now time.Time) map[string]*orreryv1.HeadlessSession {
	t.Helper()
	client := sessionsClientAt(t, store.NewReader(path), func() time.Time { return now })
	got, err := client.ListHeadless(
		t.Context(),
		connect.NewRequest(&orreryv1.ListHeadlessRequest{}),
	)
	if err != nil {
		t.Fatalf("ListHeadless: %v", err)
	}
	sessions := make(map[string]*orreryv1.HeadlessSession, len(got.Msg.GetSessions()))
	for _, session := range got.Msg.GetSessions() {
		sessions[session.GetId()] = session
	}
	return sessions
}

// listedLabels returns the label of each session that listedSessions lists for the store at path and clock now.
func listedLabels(t *testing.T, path string, now time.Time) map[string]string {
	t.Helper()
	labels := map[string]string{}
	for id, session := range listedSessions(t, path, now) {
		labels[id] = session.GetLabel()
	}
	return labels
}

// TestSessionTitleLabelIsTheStoredTitle covers R3: once a title is stored, the listed label is that title, and a second
// write leaves the first title in place.
func TestSessionTitleLabelIsTheStoredTitle(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openHeadlessStore(t, path)
	now := time.Date(2026, time.March, 1, 12, 0, 0, 0, time.UTC)
	applyHeadless(t, s, now.Add(-time.Hour), store.EngineAdd{ID: headlessAlphaID, Dir: "/work/gamma", State: "idle"})
	applyHeadless(t, s, now.Add(-time.Hour), store.EnginePrompt{ID: headlessAlphaID, Text: labelPrompt})
	if err := s.SetSessionTitle(t.Context(), headlessAlphaID, "Billing rounding"); err != nil {
		t.Fatalf("SetSessionTitle: %v", err)
	}
	if err := s.SetSessionTitle(t.Context(), headlessAlphaID, "Something else"); err != nil {
		t.Fatalf("SetSessionTitle again: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close store: %v", err)
	}

	if got := listedLabels(t, path, now)[headlessAlphaID]; got != "Billing rounding" {
		t.Fatalf("label with a stored title = %q, want the title", got)
	}
}

// TestSessionTitleLabelBeforeATitleIsDirAndFirstWords covers R3: until a title is stored, the label is the base name of
// the directory, then the first words of the first prompt cut to labelPromptRunes runes, and a session with no prompt is
// labeled by its directory alone. No label holds the session id.
func TestSessionTitleLabelBeforeATitleIsDirAndFirstWords(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openHeadlessStore(t, path)
	now := time.Date(2026, time.March, 1, 12, 0, 0, 0, time.UTC)
	applyHeadless(t, s, now.Add(-time.Hour), store.EngineAdd{ID: headlessAlphaID, Dir: "/work/gamma", State: "idle"})
	applyHeadless(t, s, now.Add(-time.Hour), store.EnginePrompt{ID: headlessAlphaID, Text: labelPrompt})
	applyHeadless(t, s, now.Add(-time.Hour), store.EngineAdd{ID: headlessBetaID, Dir: "/work/delta", State: "idle"})
	if err := s.Close(); err != nil {
		t.Fatalf("Close store: %v", err)
	}

	labels := listedLabels(t, path, now)
	if want := "gamma · Refactor the billing module so every inv"; labels[headlessAlphaID] != want {
		t.Fatalf("label with a prompt = %q, want %q", labels[headlessAlphaID], want)
	}
	if want := "delta"; labels[headlessBetaID] != want {
		t.Fatalf("label with no prompt = %q, want %q", labels[headlessBetaID], want)
	}
	for id, label := range labels {
		if strings.Contains(label, id) || strings.Contains(label, id[:8]) {
			t.Fatalf("label %q of session %s holds its id", label, id)
		}
	}
}

// TestSessionHeadlineListHeadlessCarriesTheStoredHeadlineElseTitleElseFirstWords covers the headline of each listed
// row: the trimmed stored headline once one is written, else the trimmed title, else the first words of the first
// prompt cut to labelPromptRunes runes, else empty. A headline never holds the directory, and the label is unchanged.
func TestSessionHeadlineListHeadlessCarriesTheStoredHeadlineElseTitleElseFirstWords(t *testing.T) {
	t.Parallel()
	// promptOnlyID has a blank headline, no title and a prompt, so its headline is the prompt's first words. emptyID has
	// no headline, title or prompt, so its headline is empty.
	const (
		promptOnlyID = "cccccccccccccccccccccccccccccccc"
		emptyID      = "dddddddddddddddddddddddddddddddd"
	)
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openHeadlessStore(t, path)
	now := time.Date(2026, time.March, 1, 12, 0, 0, 0, time.UTC)
	applyHeadless(t, s, now.Add(-time.Hour), store.EngineAdd{ID: headlessAlphaID, Dir: "/work/gamma", State: "idle"})
	applyHeadless(t, s, now.Add(-time.Hour), store.EnginePrompt{ID: headlessAlphaID, Text: labelPrompt})
	applyHeadless(t, s, now.Add(-time.Hour), store.EngineAdd{ID: headlessBetaID, Dir: "/work/delta", State: "idle"})
	applyHeadless(t, s, now.Add(-time.Hour), store.EnginePrompt{ID: headlessBetaID, Text: labelPrompt})
	applyHeadless(t, s, now.Add(-time.Hour), store.EngineAdd{ID: promptOnlyID, Dir: "/work/epsilon", State: "idle"})
	applyHeadless(t, s, now.Add(-time.Hour), store.EnginePrompt{ID: promptOnlyID, Text: labelPrompt})
	applyHeadless(t, s, now.Add(-time.Hour), store.EngineAdd{ID: emptyID, Dir: "/work/zeta", State: "idle"})
	ctx := t.Context()
	for _, step := range []struct {
		id       string
		title    string
		headline string
	}{
		{id: headlessAlphaID, title: "Billing title", headline: "  Billing rounding plan  "},
		{id: headlessBetaID, title: " Gamma work "},
		{id: promptOnlyID, headline: "   "},
	} {
		if step.title != "" {
			if err := s.SetSessionTitle(ctx, step.id, step.title); err != nil {
				t.Fatalf("SetSessionTitle %s: %v", step.id, err)
			}
		}
		if step.headline != "" {
			if err := s.SetSessionHeadline(ctx, step.id, step.headline, "", now); err != nil {
				t.Fatalf("SetSessionHeadline %s: %v", step.id, err)
			}
		}
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close store: %v", err)
	}

	sessions := listedSessions(t, path, now)
	wantHeadlines := map[string]string{
		headlessAlphaID: "Billing rounding plan",
		headlessBetaID:  "Gamma work",
		promptOnlyID:    "Refactor the billing module so every inv",
		emptyID:         "",
	}
	for id, want := range wantHeadlines {
		session, ok := sessions[id]
		if !ok {
			t.Fatalf("ListHeadless does not list session %s", id)
		}
		if got := session.GetHeadline(); got != want {
			t.Fatalf("headline of %s = %q, want %q", id, got, want)
		}
	}
	wantLabels := map[string]string{
		headlessAlphaID: "Billing title",
		headlessBetaID:  "Gamma work",
		promptOnlyID:    "epsilon · Refactor the billing module so every inv",
		emptyID:         "zeta",
	}
	for id, want := range wantLabels {
		if got := sessions[id].GetLabel(); got != want {
			t.Fatalf("label of %s = %q, want %q", id, got, want)
		}
	}
}
