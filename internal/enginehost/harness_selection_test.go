package enginehost

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/vada/internal/engine/session"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/holderhost"
	"github.com/joshsymonds/vada/internal/roles"
	"github.com/joshsymonds/vada/internal/store"
)

// selectionHost records the actual launch at the host boundary, before any binary starts.
type selectionHost struct {
	holderhost.Host
	spec holderhost.Spec
}

func (h *selectionHost) Launch(_ context.Context, spec holderhost.Spec) (*session.Attached, error) {
	h.spec = spec
	return nil, errors.New("end of launch probe")
}

func TestSessionHarnessSelection(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, harness, model, wantHarness, wantModel string
	}{
		{"Google", "antigravity", "gemini-4-neon-high", "antigravity", "gemini-4-neon-high"},
		{"Muse", "muse", "muse-ember-1.1", "muse", "muse-ember-1.1"},
		{"Codex", "codex", "gpt-6.3-astra", "codex", "gpt-6.3-astra"},
		{"Sol Daybreak", "codex", "gpt-6-sol+daybreak", "codex", "gpt-6-sol+daybreak"},
		{"Codex default", "codex", "", "codex", ""},
		{"Claude", "claude", "", "claude", ""},
		{"nothing named", "", "", "claude", ""},
		{"model alone", "", "other", "claude", "other"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			host := &selectionHost{}
			m := newLaunchManager(
				t,
				launchEnviron(t, t.TempDir()),
				newReplySink(),
				"a",
				map[string]holderhost.Host{"b": host},
			)
			id, err := m.Start(t.Context(), StartRequest{
				Dir: t.TempDir(), Prompt: "start", Host: "b", Model: tc.model, Harness: tc.harness,
			})
			if err != nil || id == "" {
				t.Fatalf("Start = %q, %v", id, err)
			}
			if got := host.spec; got.Harness != tc.wantHarness || got.Model != tc.wantModel ||
				got.AppendSystemPrompt != activityHint {
				t.Errorf("launch %+v, want %s / %q with the activity instruction", got, tc.wantHarness, tc.wantModel)
			}
			row, err := m.engineRow(t.Context(), id)
			if err != nil || row.Harness != tc.wantHarness || row.Model != tc.wantModel {
				t.Errorf(
					"stored harness %q model %q err %v, want %s / %q",
					row.Harness,
					row.Model,
					err,
					tc.wantHarness,
					tc.wantModel,
				)
			}
		})
	}
}

func TestConversationDefault(t *testing.T) {
	t.Parallel()
	config := t.TempDir()
	dir := filepath.Join(config, "vada")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(policy string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "routing.toml"), []byte(policy), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(`[conversation]
harness = "codex"
model = "gpt-6.3-astra"
effort = "high"
[models]
"chatgpt/astra" = "gpt-6.3-astra"`)
	host := &selectionHost{}
	m := newLaunchManager(t, launchEnviron(t, config), newReplySink(), "a", map[string]holderhost.Host{"b": host})
	// The web starter's Default and empty model must reach the host as a native launch.
	start := StartRequest{Dir: t.TempDir(), Prompt: "start", Host: "b"}
	id, err := m.Start(t.Context(), start)
	if err != nil {
		t.Fatal(err)
	}
	if got := host.spec; got.Harness != "codex" || got.Model != "gpt-6.3-astra" || got.Effort != "high" ||
		got.AppendSystemPrompt != activityHint {
		t.Fatalf("default launch = %+v", got)
	}
	row, err := m.engineRow(t.Context(), id)
	if err != nil || row.Harness != "codex" || row.Model != "gpt-6.3-astra" || row.Effort != "high" {
		t.Fatalf("stored default = %q %q %q, %v", row.Harness, row.Model, row.Effort, err)
	}
	for _, tc := range []struct{ harness, model, wantHarness, wantModel string }{
		{"claude", "", "claude", ""},
		{"codex", "", "codex", ""},
		{"muse", "", "muse", ""},
		{"antigravity", "gpt-other", "antigravity", "gpt-other"},
		{"", "sonnet", "claude", "sonnet"},
		{"", "gpt-other", "codex", "gpt-other"},
	} {
		sp, routeErr := m.sessionSpawn(tc.harness, tc.model)
		if routeErr != nil || sp.harness != tc.wantHarness || sp.model != tc.wantModel || sp.effort != "" {
			t.Errorf("override %q/%q = %+v, %v", tc.harness, tc.model, sp, routeErr)
		}
	}
	// A registry edit after the picker opened must not change an explicit pair.
	write("[models]\nsonnet = 'gpt-replacement'\ngpt-6-sol = 'gpt-replacement'")
	m.folders = PageFolders{Controller: start.Host, Home: start.Dir}
	svc := service{commands: m, threads: removedCheckout{}}
	// A stale Field client could send a native ID without selecting its provider.
	stale := &v1.StartRequest{GuardedDir: start.Dir, Host: start.Host, Prompt: start.Prompt, Model: "sonnet",
		ExpectedRepositoryId: "ordinary"}
	if _, failure := svc.Start(
		t.Context(),
		connect.NewRequest(stale),
	); connect.CodeOf(failure) != connect.CodeFailedPrecondition ||
		!strings.Contains(failure.Error(), "choose a harness") ||
		host.spec.Session != id {
		t.Errorf("stale native selection launched %q, %v, want refusal before launch", host.spec.Session, failure)
	}
	if sp, failure := m.sessionSpawn("", stale.Model); failure != nil || sp.model != "gpt-replacement" {
		t.Errorf("Inbox alias = %+v, %v", sp, failure)
	}
	stale.Id = id
	if got, failure := svc.Start(t.Context(), connect.NewRequest(stale)); failure != nil || got.Msg.Id != id {
		t.Errorf("accepted ID replay = %v, %v", got, failure)
	}
	for _, tc := range []struct{ harness, model string }{{"claude", "sonnet"}, {"codex", "gpt-6-sol"}} {
		request := &v1.StartRequest{
			GuardedDir: start.Dir, Host: start.Host, Prompt: start.Prompt, ExpectedRepositoryId: "ordinary",
			Harness: tc.harness, Model: tc.model, ExactModel: true,
		}
		res, failure := svc.Start(t.Context(), connect.NewRequest(request))
		if failure != nil {
			t.Fatal(failure)
		}
		saved, failure := m.engineRow(t.Context(), res.Msg.Id)
		if failure != nil || saved.Harness != tc.harness || saved.Model != tc.model ||
			host.spec.Harness != tc.harness || host.spec.Model != tc.model {
			t.Errorf("requested %v, stored %s/%s, launched %s/%s: %v", tc,
				saved.Harness, saved.Model, host.spec.Harness, host.spec.Model, failure)
		}
	}
	write("[conversation]\nharness = 'claude'\nmodel = 'sonnet'\neffort = 'medium'")
	sp, err := m.sessionSpawn("", "")
	if err != nil || sp.harness != "claude" || sp.model != "sonnet" || sp.effort != "medium" {
		t.Fatalf("reloaded default = %+v, %v", sp, err)
	}
	sp, err = m.readoptSpec(t.Context(), row)
	if err != nil || sp.harness != row.Harness || sp.model != row.Model || sp.effort != row.Effort {
		t.Fatalf("readoption changed saved selection: %+v, %v", sp, err)
	}
	for _, bad := range []string{"harness='typo'", "model='sonnet'", "harness='codex'\nmodel='--oops'", "harness='codex'\neffrot='high'"} {
		write("[conversation]\n" + bad)
		if _, startErr := m.Start(t.Context(), start); startErr == nil {
			t.Errorf("accepted invalid conversation default: %s", bad)
		}
	}
}

func TestUnknownHarnessRefusedBeforeStart(t *testing.T) {
	t.Parallel()
	if err := checkStart(
		StartRequest{Dir: "/", Prompt: "start", Harness: "other"},
	); !errors.Is(
		err,
		roles.ErrBadHarness,
	) {
		t.Fatalf("unknown harness: got %v, want ErrBadHarness", err)
	}
}

func TestCodexStepUsesNativeResultContract(t *testing.T) {
	t.Parallel()
	observer := newStepRoleObserver()
	live := &liveSession{step: true, agent: "writer", schema: true, observer: observer,
		sess: &session.Attached{Harness: roles.HarnessCodex}}
	observe(live, session.Started{SessionID: "thread"}, false, nil)
	if len(observer.exits) != 0 {
		t.Fatalf("native step refused: %s", <-observer.exits)
	}
}

func TestCodexReadoptKeepsOriginalSelection(t *testing.T) {
	t.Parallel()
	m := newLaunchManager(t, launchEnviron(t, t.TempDir()), newReplySink(), "", nil)
	row := store.EngineRow{ID: "original", Harness: roles.HarnessCodex, Model: "gpt-6.3-astra", Effort: "high"}
	sp, err := m.readoptSpec(t.Context(), row)
	if err != nil || sp.harness != row.Harness || sp.model != row.Model || sp.effort != row.Effort {
		t.Fatalf("readopt = %+v, %v; want saved Codex selection", sp, err)
	}
}

func TestSolDaybreakRequiresExplicitChoice(t *testing.T) {
	t.Parallel()
	const selector = "gpt-6-sol+daybreak"
	dir := t.TempDir()
	path := filepath.Join(dir, "role-definitions.toml")
	if err := os.WriteFile(filepath.Join(dir, "routing.toml"), []byte(`[conversation]
harness = "codex"
model = "gpt-6-sol+daybreak"
[models]
alias = "gpt-6-sol+daybreak"
`), 0600); err != nil {
		t.Fatal(err)
	}
	load := func() (roles.Routing, error) { return roles.ReadRouting(path) }
	for _, tc := range [][2]string{{"", ""}, {"codex", "alias"}, {"", selector}, {"claude", selector}} {
		if _, err := sessionSpawnBy(tc[0], tc[1], load); !errors.Is(err, ErrBadModel) {
			t.Errorf("accepted implicit selector %q: %v", tc, err)
		}
	}
}

func TestSolDaybreakEventRefusalIsFinal(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, _ := openStore(t)
	const selector = "gpt-6-sol+daybreak"
	row := store.EngineRow{ID: stepA, Harness: "codex", Model: selector}
	ops := []store.EngineOp{
		store.EngineAdd{ID: stepA, Dir: t.TempDir(), State: "working", Harness: row.Harness, Model: row.Model},
		store.EnginePrompt{
			ID:       stepA,
			WriteID:  "p1",
			PromptID: "step:child",
			Sender:   store.PromptSenderEvent,
			Text:     "step end",
		},
		store.EnginePrompt{
			ID:       stepA,
			WriteID:  "p2",
			PromptID: "owner",
			Sender:   store.PromptSenderOwner,
			Text:     "owner text",
		},
	}
	if err := s.ApplyEngine(ctx, ops, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkCallerEvent(ctx, "step:child", stepA, time.Now()); err != nil {
		t.Fatal(err)
	}
	rec := savedRecorder(row)
	for _, key := range []string{"p1", "p2"} {
		if err := s.ApplyEngine(
			ctx,
			rec.ops(session.Lifecycle{CommandUUID: key, State: session.LifecycleDiscarded}),
			time.Now(),
		); err != nil {
			t.Fatal(err)
		}
	}
	if marked, err := s.CallerEventMarked(ctx, "step:child", stepA); err != nil || !marked {
		t.Errorf("event owed again: %v", err)
	}
	if sent, err := s.EnginePromptSent(ctx, stepA, "step:child"); err != nil || !sent {
		t.Errorf("duplicate event possible: %v", err)
	}
	if states, err := s.PromptStates(
		ctx,
		stepA,
	); err != nil || len(states) != 2 ||
		states[1].State != store.PromptDiscarded {
		t.Errorf("owner refusal: %+v, %v", states, err)
	}
}

func TestSolDaybreakFailedResumeHoldsEvents(t *testing.T) {
	t.Parallel()
	m := &Manager{}
	row := store.EngineRow{ID: stepA, State: stateFailed, Harness: "codex", Model: "gpt-6-sol+daybreak"}
	if err := m.admitEvent(row); !errors.Is(err, ErrCallerFailed) {
		t.Errorf("automatic resume allowed: %v", err)
	}
	row.Model = "gpt-6-sol"
	if err := m.admitEvent(row); err != nil {
		t.Errorf("changed plain Sol: %v", err)
	}
}
