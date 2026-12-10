package enginehost

import (
	"reflect"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// promptSizePrompt is the prompt the prompt size tests start steps with: a preface, then a `## ` heading Plan with a
// labeled list Steps under it, then a heading Rules. It is 76 bytes long.
const promptSizePrompt = "Review the change.\n## Plan\nSteps:\n1. build\n2. test\n\n## Rules\nKeep it small.\n"

// promptSizeSections returns promptSizePrompt's sections, largest first by bytes and then by name, as a step row stores
// them: the heading Plan with its list's bytes included, the list Plan / Steps, and the heading Rules.
func promptSizeSections() []store.PromptSection {
	return []store.PromptSection{
		{Name: "Plan", Bytes: 33},
		{Name: "Plan / Steps", Bytes: 24},
		{Name: "Rules", Bytes: 24},
	}
}

// TestPromptSizeStartStoresRoleBytesAndLargestSections starts a step with a role and promptSizePrompt, and checks that
// its row holds that role, the prompt's bytes and its largest sections by name and bytes.
func TestPromptSizeStartStoresRoleBytesAndLargestSections(t *testing.T) {
	t.Parallel()
	f := newStepStartFixture(t)
	start := stepStartReadOnly(stepGitTestRepo(t), "")
	start.Prompt = promptSizePrompt
	start.Role = "example-builder"

	id, err := f.steps.Start(t.Context(), start)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	row, err := f.store.Step(t.Context(), id)
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if row.Role != "example-builder" || row.PromptBytes != int64(len(promptSizePrompt)) ||
		!reflect.DeepEqual(row.PromptSections, promptSizeSections()) {
		t.Fatalf("prompt size: got role %q bytes %d sections %+v, want example-builder %d %+v",
			row.Role, row.PromptBytes, row.PromptSections, len(promptSizePrompt), promptSizeSections())
	}
}

// TestPromptSizeServiceStartStoresEmptyRoleWithBytesAndSections starts a step over the Steps service from a session,
// which names no role. Its row holds an empty role, and still the prompt's bytes and its largest sections.
func TestPromptSizeServiceStartStoresEmptyRoleWithBytesAndSections(t *testing.T) {
	t.Parallel()
	f := newStepStartFixture(t)
	const session = "session-prompt-size"
	engine := store.EngineAdd{ID: session, Dir: "/work", State: "idle"}
	if err := f.store.ApplyEngine(t.Context(), []store.EngineOp{engine}, stepCallerAt()); err != nil {
		t.Fatalf("ApplyEngine: %v", err)
	}
	svc := &stepService{steps: f.steps}
	req := connect.NewRequest(&v1.StartStepRequest{
		Agent:     "reviewer",
		Prompt:    promptSizePrompt,
		Schema:    stepLoopSchema,
		Workspace: stepGitTestRepo(t),
		ReadOnly:  true,
	})
	req.Header().Set(protocol.HeaderSession, session)

	started, err := svc.StartStep(t.Context(), req)
	if err != nil {
		t.Fatalf("StartStep: %v", err)
	}
	row, err := f.store.Step(t.Context(), started.Msg.GetId())
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if row.Role != "" || row.PromptBytes != int64(len(promptSizePrompt)) ||
		!reflect.DeepEqual(row.PromptSections, promptSizeSections()) {
		t.Fatalf("prompt size of a service start: got role %q bytes %d sections %+v, want empty role, %d and %+v",
			row.Role, row.PromptBytes, row.PromptSections, len(promptSizePrompt), promptSizeSections())
	}
}
