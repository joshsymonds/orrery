package node

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/vada/internal/exectest"
	fleet "github.com/joshsymonds/vada/internal/gen/vada/fleet/v1"
)

func TestConversationModels(t *testing.T) {
	for name, muse := range map[string]string{
		"failed":       "echo private-token; exit 1",
		"invalid name": `printf 'valid-id\tCaf\351\n'`,
		"invalid ID":   `printf 'bad-\351\tName\n'`,
	} {
		t.Run(name, func(t *testing.T) {
			checkPartialModels(t, muse)
		})
	}
}

func checkPartialModels(t *testing.T, muse string) {
	t.Helper()
	rig := modelRig(t, `[ "$*" = models ] && printf 'gemini-3.1-pro-high\tHigh\ngemini-3.1-pro-low\tLow\n'`, muse)
	state := rig.agent.cfg.StateDir
	got := rig.answer(
		t,
		&fleet.Work{Kind: &fleet.Work_ConversationModels{ConversationModels: &fleet.ConversationModels{}}},
	)
	if _, err := proto.Marshal(got); err != nil {
		t.Fatalf("marshal fleet result: %v", err)
	}
	g := got.GetConversationModels().GetGroups()
	if !got.Ok || len(g) != 2 || strings.Contains(got.String(), state) ||
		strings.Contains(got.String(), "private-token") {
		t.Fatal(got)
	}
	if g[0].Harness != "antigravity" || g[0].Unavailable || len(g[0].Models) != 2 ||
		g[0].Models[0].Name != "High" || g[0].Models[0].Preset || g[0].Models[1].Id != "gemini-3.1-pro-low" ||
		g[1].Harness != "muse" || !g[1].Unavailable || len(g[1].Models) != 0 {
		t.Fatal(g)
	}
}

func modelRig(t *testing.T, agy, muse string) answerRig {
	t.Helper()
	rig := newAnswerRig(t, AgentConfig{})
	state := rig.agent.cfg.StateDir
	t.Setenv("PATH", state)
	for cli, body := range map[string]string{
		"agy":  agy,
		"muse": muse,
	} {
		if err := os.Mkdir(filepath.Join(state, cli+"-home"), 0700); err != nil {
			t.Fatal(err)
		}
		exectest.WriteFile(t, filepath.Join(state, cli), []byte("#!/bin/sh\n"+body+"\n"), 0700)
	}
	return rig
}

// Signal when the caller enters its cancellation select so the test can
// release the providers only after all callers are waiting.
type modelWaitContext struct {
	context.Context
	waiting chan struct{}
	once    sync.Once
}

func withModelWait(ctx context.Context, waiting chan struct{}) context.Context {
	return &modelWaitContext{Context: ctx, waiting: waiting}
}

func (c *modelWaitContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.waiting) })
	return c.Context.Done()
}

func TestConversationModelsOverlap(t *testing.T) {
	const script = `
echo run >> "$HOME/runs"
while [ ! -f "$HOME/../ready" ]; do sleep 0.01; done
read -r model < "$HOME/../ready"
echo "$model"`
	path := os.Getenv("PATH")
	rig := modelRig(t, script, script)
	t.Setenv("PATH", rig.agent.cfg.StateDir+string(os.PathListSeparator)+path)
	state := rig.agent.cfg.StateDir
	work := &fleet.Work{Kind: &fleet.Work_ConversationModels{ConversationModels: &fleet.ConversationModels{}}}
	start := func(ctx context.Context) <-chan *fleet.Result {
		waiting := make(chan struct{})
		c := withModelWait(ctx, waiting)
		result := make(chan *fleet.Result, 1)
		go func(waiter context.Context) { result <- rig.agent.Answer(waiter, work) }(c)
		select {
		case <-waiting:
		case <-time.After(time.Second):
			t.Fatal("caller did not start waiting")
		}
		return result
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	first := start(ctx)
	second := start(t.Context())
	third := start(t.Context())
	cancel()
	select {
	case got := <-first:
		if got.Ok {
			t.Fatal("canceled lookup succeeded")
		}
	case <-time.After(time.Second):
		t.Fatal("canceled caller still waiting")
	}
	ready := filepath.Join(state, "ready")
	exectest.WriteFile(t, ready, []byte("current\n"), 0600)
	check := func(got *fleet.Result, id string) {
		t.Helper()
		groups := got.GetConversationModels().GetGroups()
		if !got.Ok || len(groups) != 2 {
			t.Fatal(got)
		}
		for _, group := range groups {
			if group.Unavailable || len(group.Models) != 1 || group.Models[0].Id != id {
				t.Fatal(got)
			}
		}
	}
	got := <-second
	check(got, "current")
	got.GetConversationModels().Groups[0].Models[0].Id = "changed"
	check(<-third, "current")
	exectest.WriteFile(t, ready, []byte("fresh\n"), 0600)
	check(rig.agent.Answer(t.Context(), work), "fresh")
	for _, cli := range []string{"agy", "muse"} {
		runs, err := os.ReadFile(filepath.Join(state, cli+"-home", "runs"))
		if err != nil || string(runs) != "run\nrun\n" {
			t.Fatalf("%s runs %q, err %v", cli, runs, err)
		}
	}
}
