package enginehost

import (
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/store"
)

// requireResumePromptEngine checks that the stored history of session id holds exactly one prompt of resumePrompt, and
// that the prompt's sender is the engine, not the owner.
func requireResumePromptEngine(t *testing.T, path, id string) {
	t.Helper()
	var senders []string
	for _, prompt := range enginePromptsOf(t, historyOf(t, path, id)) {
		if prompt.Text == resumePrompt {
			senders = append(senders, prompt.Sender)
		}
	}
	if want := []string{store.PromptSenderEngine}; !slices.Equal(senders, want) {
		t.Fatalf("senders of the resume prompts of session %s = %q, want %q", id, senders, want)
	}
}

// TestResumePromptIsEngines checks that the prompt that resumes a session is stored with the engine as its sender on
// each of the three resume paths: the owner's Resume, a restart's resume of a working row, and a loss's resume.
func TestResumePromptIsEngines(t *testing.T) {
	t.Parallel()
	t.Run("owner Resume sender is engine", func(t *testing.T) {
		t.Parallel()
		s, path := openStore(t)
		dir := t.TempDir()
		seedClaudeRow(t, s, "interrupted", dir, "interrupted", store.KindEngine)
		stallNextPrompt(t, dir)
		writer := NewWriter(WriterConfig{Applier: s})
		startRun(t, writer)
		m := newReconcileManager(t, s, writer, &fakeSink{})

		if err := m.Resume(t.Context(), "interrupted"); err != nil {
			t.Fatalf("Resume: %v", err)
		}
		requireResumePromptEngine(t, path, "interrupted")
	})

	t.Run("restart sender is engine", func(t *testing.T) {
		t.Parallel()
		s, path := openStore(t)
		dir := t.TempDir()
		seedClaudeRow(t, s, "working", dir, "working", store.KindEngine)
		stallNextPrompt(t, dir)
		writer := NewWriter(WriterConfig{Applier: s})
		startRun(t, writer)
		m := newReconcileManager(t, s, writer, &fakeSink{})

		if err := m.Reconcile(t.Context()); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		requireResumePromptEngine(t, path, "working")
	})

	t.Run("loss sender is engine", func(t *testing.T) {
		t.Parallel()
		rig := newLostRig(t)
		dir := t.TempDir()
		addLostRow(t, rig, hostBackHome, dir)
		live := readoptLive(t, &fakeProcess{})
		live.dir = dir
		// The pump is open until the test has seen the loss stored, so the resume that follows it starts from the lost row.
		live.done = make(chan struct{})

		loseWith(t, rig.manager, live, &holder.NoExitRecordError{Host: hostBackHome}, "")
		waitEnded(t, rig.noExit(), stateLost, lostHomeReason)
		close(live.done)

		waitApplied(t, rig.applier, "the resume prompt", isPromptOf(resumePrompt))
		requireResumePromptEngine(t, rig.path, chosenID)
	})
}
