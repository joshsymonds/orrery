package node

import (
	"context"
	"errors"
	"strings"
	"testing"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/roles"
)

var _ codexLauncher = launchRecorder{}

func (r launchRecorder) LaunchCodex(_ context.Context, spec holderhost.Spec) (*holder.Process, error) {
	r.specs <- spec
	return nil, errors.New("recorded launch")
}

func TestCodexNodeCarriesPolicyAndRejectsAmbiguousLaunch(t *testing.T) {
	local, state := nodeLocal(t)
	recorder := launchRecorder{Local: local, specs: make(chan holderhost.Spec, 1)}
	agent := newKeptAgent(t, recorder, state)
	work := holderLaunchWork("native", t.TempDir())
	launch := work.GetLaunch()
	launch.Native = &fleetv1.LaunchSpec{
		Harness:            roles.HarnessCodex,
		ReadOnly:           true,
		Dir:                t.TempDir(),
		Step:               true,
		Model:              "example-model",
		Effort:             "high",
		AppendSystemPrompt: "review",
		Resume:             "thread",
		Schema:             `{"type":"object"}`,
	}
	if res := call(t, agent, work); res.GetOk() || len(recorder.specs) != 0 {
		t.Fatalf("ambiguous launch reached a process: %v", res)
	}
	launch.Launch = nil
	if res := call(t, agent, work); !strings.Contains(res.GetDetail(), "recorded launch") {
		t.Fatalf("native launch did not reach holder: %v", res)
	}
	spec := <-recorder.specs
	if spec.Harness != roles.HarnessCodex || !spec.ReadOnly || !spec.Step || spec.Resume != "thread" ||
		spec.Model != "example-model" ||
		spec.Effort != "high" ||
		spec.AppendSystemPrompt != "review" ||
		spec.Schema != launch.Native.GetSchema() ||
		spec.Dir != launch.Native.GetDir() {
		t.Fatalf("native launch lost policy: %+v", spec)
	}
	launch.Native.Harness = ""
	if res := call(t, agent, work); res.GetOk() || len(recorder.specs) != 0 {
		t.Fatalf("native launch with no harness reached a process: %v", res)
	}
}
