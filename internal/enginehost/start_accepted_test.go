package enginehost

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// A remote launch can take longer than the whole control request. The owner
// must be able to open the stored conversation while the host is still busy.
func TestStartAcceptsOpeningPromptBeforeHostReplies(t *testing.T) {
	t.Parallel()
	rig := newStepHostRig(t)
	entered, release := make(chan struct{}), make(chan struct{})
	rig.b.hold = func(string) {
		close(entered)
		<-release
	}
	open := sync.OnceFunc(func() { close(release) })
	defer open()
	req := StartRequest{ID: chosenID, Host: "b", Dir: t.TempDir(), Prompt: "hello"}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		id, err := rig.m.Start(ctx, req)
		if id != chosenID && err == nil {
			err = fmt.Errorf("got id %q, want %q", id, chosenID)
		}
		result <- err
	}()
	<-entered
	prompts, err := rig.st.HolderPrompts(t.Context(), chosenID)
	if err != nil || len(prompts) != 1 || prompts[0].Text != "hello" || prompts[0].WriteID == "" {
		t.Fatalf("opening prompt unavailable during launch: %+v, %v", prompts, err)
	}
	if err = <-result; err != nil {
		t.Fatal(err)
	}
	cancel()
	if id, retryErr := rig.m.Start(t.Context(), req); retryErr != nil || id != chosenID {
		t.Fatalf("retry during launch: %q, %v", id, retryErr)
	}
	open()
	history := waitHistory(t, engineOf(rig.m), rig.path, chosenID, "the first reply", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake reply 1")
	})
	if !slices.Equal(rig.b.launched(), []string{chosenID}) || countKind(history, store.EventEnginePrompt) != 1 ||
		fakeStdinUserLines(t, req.Dir) != 1 {
		t.Fatal("retry repeated the launch or the prompt")
	}
}

func TestStartAcceptedOpeningPromptOnLaunchFailure(t *testing.T) {
	t.Parallel()
	const reason = "host refused launch"
	m, path := newHolderManager(t, fakeSystemdRunPath(t), holderRoot(t), "FAKE_SYSTEMD_RUN_FAIL="+reason)
	id, err := m.Start(t.Context(), StartRequest{ID: chosenID, Dir: t.TempDir(), Prompt: "hello"})
	if err != nil || id != chosenID {
		t.Fatalf("Start: %q, %v", id, err)
	}
	history := waitHistory(
		t,
		engineOf(m),
		path,
		id,
		"the failed state",
		func(h store.EngineHistory) bool { return h.State == "failed" },
	)
	if countKind(history, store.EventEnginePrompt) != 1 || promptStateNow(t, path, id, "") != store.PromptDiscarded {
		t.Fatal("expected a single undelivered opener")
	}
	for _, fields := range changedFields(t, history) {
		if strings.Contains(fields["reason"], reason) {
			return
		}
	}
	t.Fatal("session did not explain the launch failure")
}
