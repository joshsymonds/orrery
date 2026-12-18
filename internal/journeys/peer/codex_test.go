package peer

import (
	"reflect"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/engine/codex"
	"github.com/joshsymonds/orrery/internal/engine/session"
)

// The production Codex driver completes the app-server handshake with the peer, starts or resumes a thread under the
// launch's sandbox, and runs a conversation: each prompt reaches the backend once with the thread's identity and the
// app-server argv, and the reply returns as the final answer with usage.
func TestCodexPeerServesProductionDriver(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		cfg     codex.Config
		sandbox string
	}{
		"fresh reviewer": {cfg: codex.Config{Model: "fixture-codex", ReadOnly: true}, sandbox: "readOnly"},
		"resumed writer": {cfg: codex.Config{Model: "fixture-codex", Resume: "fixture-thread"}, sandbox: "dangerFullAccess"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cfg := tc.cfg
			cfg.Dir = t.TempDir()
			cfg.Instructions = "fixture instructions"
			args := codexLaunch()
			rec := &recorder{reply: Reply{Text: fixtureAnswer}}
			c := openCodex(t, cfg, args, rec.turn)

			if err := c.prompt("p1", fixturePrompt); err != nil {
				t.Fatal(err)
			}
			first := turnEvents(t, c.lines)
			started := only[session.Started](t, first)
			if started.SessionID == "" || cfg.Resume != "" && started.SessionID != cfg.Resume ||
				started.Model != "fixture-codex" || started.PermissionMode != tc.sandbox {
				t.Fatalf("started: %+v", started)
			}
			ended := only[session.TurnEnded](t, first)
			if ended.IsError || ended.Subtype != "completed" || ended.Result != fixtureAnswer ||
				!slices.Equal(ended.Answered, []string{"p1"}) || ended.Unanswered != 0 {
				t.Fatalf("turn end: %+v", ended)
			}
			if !slices.Equal(assistantTexts(first), []string{fixtureAnswer}) {
				t.Fatalf("assistant text: %q", assistantTexts(first))
			}
			if states := lifecycleOf(first, "p1"); !slices.Equal(
				states,
				[]session.LifecycleState{session.LifecycleStarted, session.LifecycleCompleted},
			) {
				t.Fatalf("prompt lifecycle: %v", states)
			}
			usage := usageOf(t, first)
			if usage.ThreadID != started.SessionID || usage.TurnID == "" || usage.Model != "fixture-codex" {
				t.Fatalf("usage: %+v", usage)
			}

			if err := c.prompt("p2", "fixture follow-up"); err != nil {
				t.Fatal(err)
			}
			second := turnEvents(t, c.lines)
			if end := only[session.TurnEnded](t, second); !slices.Equal(end.Answered, []string{"p2"}) ||
				end.Result != fixtureAnswer {
				t.Fatalf("second turn end: %+v", end)
			}
			if next := usageOf(t, second); next.TurnID == usage.TurnID {
				t.Fatal("second turn reused the first turn's id")
			}

			want := []Request{
				{
					Harness: "codex",
					Model:   "fixture-codex",
					Prompt:  fixturePrompt,
					Session: started.SessionID,
					Args:    args,
				},
				{
					Harness: "codex",
					Model:   "fixture-codex",
					Prompt:  "fixture follow-up",
					Session: started.SessionID,
					Args:    args,
				},
			}
			if got := rec.requests(); !reflect.DeepEqual(got, want) {
				t.Fatalf("backend requests:\n got %+v\nwant %+v", got, want)
			}
			awaitCleanExit(t, c)
		})
	}
}

// usageOf returns the last usage report of a turn, requiring at least one.
func usageOf(t *testing.T, events []session.Event) session.Usage {
	t.Helper()
	var reports []session.Usage
	for _, event := range events {
		if got, ok := event.(session.Usage); ok {
			reports = append(reports, got)
		}
	}
	if len(reports) == 0 {
		t.Fatal("turn reported no usage")
	}
	return reports[len(reports)-1]
}
