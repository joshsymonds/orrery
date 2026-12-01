package enginehost

import (
	"errors"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// commandProjectFile is a project file whose release gives two command steps: the first names every command key, with
// its check and run, its on and its limit, and the second names only its check and run, so both defaults apply.
const commandProjectFile = `[release]
then = "Synthetic release line."

[[release.steps]]
step = "Synthetic command step."
target = "Synthetic command target."
undo = "Synthetic command undo."
kind = "command"
check = ["synthetic-check", "{candidate}"]
run = ["synthetic-run", "{candidate}"]
on = "controller"
limit = 90

[[release.steps]]
step = "Synthetic default step."
undo = "Synthetic default undo."
kind = "command"
check = ["synthetic-check"]
run = ["synthetic-run"]
`

// commandStepMessage is the first step of commandProjectFile, as a contract names it.
func commandStepMessage() *v1.EpicReleaseStep {
	return &v1.EpicReleaseStep{
		Step: "Synthetic command step.", Target: "Synthetic command target.", Undo: "Synthetic command undo.",
		Kind: "command",
		Params: &v1.EpicReleaseParams{
			Check: []string{"synthetic-check", "{candidate}"}, Run: []string{"synthetic-run", "{candidate}"},
			On: "controller", Limit: 90,
		},
	}
}

// TestCommandStepKindProjectFileKeys: a project file's command step reads its check as an array of strings, its on as a
// string and its limit as an integer, and a step that names none of the last two leaves them unset.
func TestCommandStepKindProjectFileKeys(t *testing.T) {
	t.Parallel()
	steps, then, found, err := parseProjectRelease([]byte(commandProjectFile))
	if err != nil {
		t.Fatalf("parseProjectRelease error = %v, want nil", err)
	}
	if !found || then != "Synthetic release line." {
		t.Errorf("parseProjectRelease found = %t, then = %q, want the release and its then", found, then)
	}
	want := []*v1.EpicReleaseStep{
		commandStepMessage(),
		{
			Step: "Synthetic default step.", Undo: "Synthetic default undo.", Kind: "command",
			Params: &v1.EpicReleaseParams{Check: []string{"synthetic-check"}, Run: []string{"synthetic-run"}},
		},
	}
	if len(steps) != len(want) {
		t.Fatalf("got %d steps, want %d", len(steps), len(want))
	}
	for i := range want {
		if !proto.Equal(steps[i], want[i]) {
			t.Errorf("step %d = %v, want %v", i, steps[i], want[i])
		}
	}
}

// TestCommandStepKindUnknownKeysNamed: a command step with two keys it does not define is refused once, naming both in
// name order, before its other keys are read.
func TestCommandStepKindUnknownKeysNamed(t *testing.T) {
	t.Parallel()
	const text = "[release]\n[[release.steps]]\nstep = \"Synthetic.\"\nundo = \"Synthetic undo.\"\nkind = \"command\"\n" +
		"check = [\"synthetic-check\"]\nrun = [\"synthetic-run\"]\nzeta = 1\nalpha = 2\n"
	_, _, _, err := parseProjectRelease([]byte(text))
	var fieldErr *epicFieldError
	if !errors.As(err, &fieldErr) {
		t.Fatalf("parseProjectRelease error = %v, want *epicFieldError", err)
	}
	want := "release.steps[0].alpha, release.steps[0].zeta"
	if fieldErr.field != want || fieldErr.reason != reasonUnknownKey {
		t.Errorf("refused %q: %q, want %q: %q", fieldErr.field, fieldErr.reason, want, reasonUnknownKey)
	}
}

// TestCommandStepKindLimitIsAnInteger: a command step's limit must be a TOML integer, and one that is negative is
// refused as the step's limit, named by its key.
func TestCommandStepKindLimitIsAnInteger(t *testing.T) {
	t.Parallel()
	const head = "[release]\n[[release.steps]]\nstep = \"Synthetic.\"\nundo = \"Synthetic undo.\"\nkind = \"command\"\n" +
		"check = [\"synthetic-check\"]\nrun = [\"synthetic-run\"]\n"
	cases := []struct {
		name, text, field, reason string
	}{
		{name: "a string", text: head + "limit = \"90\"\n", field: "release.steps[0].limit", reason: reasonNotInteger},
		{name: "a float", text: head + "limit = 90.5\n", field: "release.steps[0].limit", reason: reasonNotInteger},
		{
			name: "negative", text: head + "limit = -1\n", field: "release.steps[0].limit",
			reason: "is negative",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, _, _, err := parseProjectRelease([]byte(tc.text))
			var fieldErr *epicFieldError
			if !errors.As(err, &fieldErr) {
				t.Fatalf("parseProjectRelease error = %v, want *epicFieldError", err)
			}
			if fieldErr.field != tc.field || fieldErr.reason != tc.reason {
				t.Errorf("refused %q: %q, want %q: %q", fieldErr.field, fieldErr.reason, tc.field, tc.reason)
			}
		})
	}
}

// TestCommandStepKindContractRoundTrip: a contract's command step passes CreateEpic, and GetEpic reads back the same
// check, on and limit it was created with.
func TestCommandStepKindContractRoundTrip(t *testing.T) {
	t.Parallel()
	st := epicTestStore(t)
	client := newEpicsClient(t, startEpicServer(t, st))
	repo := stepGitTestRepo(t)
	req := fullEpicRequest(repo, epicServiceID)
	req.Contract.ReleaseSteps = []*v1.EpicReleaseStep{commandStepMessage()}

	createEpicOK(t, st, client, req)

	want := &v1.EpicContract{
		ReleaseSteps: []*v1.EpicReleaseStep{commandStepMessage()},
		ReleaseThen:  req.Contract.GetReleaseThen(),
	}
	if got := releaseOf(getEpicOK(t, client).GetContract()); !proto.Equal(got, want) {
		t.Fatalf("GetEpic release = %v, want the contract's %v", got, want)
	}
}
