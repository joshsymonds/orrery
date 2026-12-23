package fleethost_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/exectest"
	"github.com/joshsymonds/orrery/internal/fleethost"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/roles"
)

// The host launched the process but its first answer was lost. The controller gets only the duplicate's reply.
type redeliveredLaunch struct{ nodeLaunchKeeper }

func (k redeliveredLaunch) CallHost(ctx context.Context, name string, work *fleetv1.Work) (*fleetv1.Result, error) {
	first, err := k.nodeLaunchKeeper.CallHost(ctx, name, work)
	if err != nil || !first.GetOk() || work.GetLaunch() == nil {
		return first, err
	}
	second, err := k.nodeLaunchKeeper.CallHost(ctx, name, work)
	if err == nil && second.GetResultCode() != fleetv1.ResultCode_RESULT_CODE_HOLDER_LIVE {
		return nil, fmt.Errorf("duplicate did not report a live holder: %v", second)
	}
	return second, err
}

func TestCodexFleetSingleHandshakeOnRedelivery(t *testing.T) {
	f := newFixture(t)
	root := filepath.Dir(f.keeper.holders)
	script, err := filepath.Abs("../holderhost/testdata/codex.py")
	if err != nil {
		t.Fatal(err)
	}
	exectest.WriteFile(
		t,
		filepath.Join(root, "codex"),
		[]byte("#!/bin/sh\nexec python3 -I \""+script+"\" \"$@\"\n"),
		0o700,
	)
	t.Setenv("PATH", root+":"+os.Getenv("PATH"))
	home := t.TempDir()
	if err = os.Mkdir(filepath.Join(home, ".codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	exectest.WriteFile(
		t,
		filepath.Join(home, ".codex", "auth.json"),
		[]byte(`{"OPENAI_API_KEY":"example-secret"}`),
		0o600,
	)
	local := holderhost.NewLocal(
		holderhost.LocalConfig{
			StateDir: root,
			Environ:  []string{"HOME=" + home, "PATH=" + os.Getenv("PATH"), "XDG_RUNTIME_DIR=" + root},
		},
	)
	f.keeper.agent, err = node.NewAgent(node.AgentConfig{Holders: local, StateDir: root})
	if err != nil {
		t.Fatal(err)
	}
	host := fleethost.New(
		fleethost.Config{Name: hostName, Keeper: redeliveredLaunch{nodeLaunchKeeper{fakeKeeper: f.keeper}}},
	)
	spec := holderhost.Spec{
		Harness:            roles.HarnessCodex,
		Session:            "native",
		Dir:                t.TempDir(),
		Step:               true,
		ReadOnly:           true,
		Model:              "example-model",
		AppendSystemPrompt: "review",
		Resume:             "example-thread",
	}
	clearOnEnd(t, f, spec.Session)
	sess, err := host.Launch(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Detach()
	if sess.Harness != roles.HarnessCodex {
		t.Fatalf("got %q instead of Codex", sess.Harness)
	}
	data, err := os.ReadFile(filepath.Join(spec.Dir, "requests"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"initialize"`, `"initialized"`, `"thread/resume"`, `"example-thread"`, `"read-only"`, `"review"`} {
		if strings.Count(string(data), want) != 1 {
			t.Errorf("want %q once, got %s", want, data)
		}
	}
	launches, err := os.ReadFile(filepath.Join(spec.Dir, "launches"))
	if err != nil || strings.Count(string(launches), "\n") != 1 {
		t.Fatalf("duplicate process launch: %s, %v", launches, err)
	}
}

func TestCodexFleetLaunchRefusesClaudeOnlyNode(t *testing.T) {
	f := newFixture(t)
	f.keeper.reply = func(work *fleetv1.Work) (*fleetv1.Result, error) {
		launch := work.GetLaunch()
		if launch.GetLaunch() != nil {
			t.Fatalf("Claude-only node would execute a Codex launch: %v", launch)
		}
		native := launch.GetNative()
		if native.GetHarness() != roles.HarnessCodex || !native.GetReadOnly() || !native.GetStep() ||
			native.GetModel() != "example-model" ||
			native.GetEffort() != "high" ||
			native.GetResume() != "thread" ||
			native.GetAppendSystemPrompt() != "review" ||
			native.GetSchema() != `{"type":"object"}` {
			t.Fatalf("native launch lost policy: %v", launch)
		}
		return &fleetv1.Result{Detail: "node: launch names no spec"}, nil
	}
	spec := holderhost.Spec{
		Harness:            roles.HarnessCodex,
		ReadOnly:           true,
		Step:               true,
		Dir:                t.TempDir(),
		Session:            "native",
		Resume:             "thread",
		Model:              "example-model",
		Effort:             "high",
		AppendSystemPrompt: "review",
		Schema:             `{"type":"object"}`,
	}
	if _, err := f.host.Launch(t.Context(), spec); err == nil {
		t.Fatal("launch on a Claude-only node succeeded")
	}
	if got := f.keeper.kinds(); len(got) != 1 {
		t.Fatalf("unsupported launch retried or followed: %v", got)
	}
}
