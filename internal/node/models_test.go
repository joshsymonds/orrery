package node

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/vada/internal/exectest"
	fleet "github.com/joshsymonds/vada/internal/gen/vada/fleet/v1"
)

func TestConversationModels(t *testing.T) {
	rig := newAnswerRig(t, AgentConfig{})
	state := rig.agent.cfg.StateDir
	t.Setenv("PATH", state)
	for cli, body := range map[string]string{
		"agy":  `[ "$*" = models ] && printf 'gemini-3.1-pro-high\tHigh\ngemini-3.1-pro-low\tLow\n'`,
		"muse": "echo private-token; exit 1",
	} {
		if err := os.Mkdir(filepath.Join(state, cli+"-home"), 0700); err != nil {
			t.Fatal(err)
		}
		exectest.WriteFile(t, filepath.Join(state, cli), []byte("#!/bin/sh\n"+body+"\n"), 0700)
	}
	got := rig.answer(
		t,
		&fleet.Work{Kind: &fleet.Work_ConversationModels{ConversationModels: &fleet.ConversationModels{}}},
	)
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
