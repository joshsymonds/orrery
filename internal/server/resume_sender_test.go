package server_test

import (
	"path/filepath"
	"testing"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// resumeText is the text of the prompt that resumes a session, as the engine stores it.
const resumeText = "Resume working."

// TestResumePromptIsEnginesStreamItemSenderIsEngine stores a resume prompt, with the engine as its sender, on a
// headless session, and checks that the session's conversation stream serves it as a prompt item whose sender is
// engine.
func TestResumePromptIsEnginesStreamItemSenderIsEngine(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openEventStore(t, path)
	addEngine(t, s)
	applyEngineOps(t, s, store.EnginePrompt{
		ID: eventEngine, Text: resumeText, PromptID: "p-resume", Sender: store.PromptSenderEngine,
	})
	client := sessionsWatchClient(t, sessionsHandler(t, store.NewReader(path), nil, nil, 0))
	want := []*orreryv1.ConversationItem{{
		Kind: "prompt", Time: eventAt, Text: resumeText, Sender: store.PromptSenderEngine, PromptId: "p-resume",
	}}

	reset := openSessionStream(t, client, sessionReq(eventEngine, 0, 30)).next(t)
	if !reset.GetReset_() || !sameItems(reset.GetItems(), want) {
		t.Fatalf("reset items = %v, want %v", reset.GetItems(), want)
	}
}
