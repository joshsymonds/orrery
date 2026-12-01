package enginehost

import (
	"errors"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/reflect/protoreflect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// removedReleaseKinds returns the kinds the engine no longer carries out, which a project's command steps run instead.
func removedReleaseKinds() []string {
	return []string{"pin-flake", "update", "hosts"}
}

// removedKindLine is the refusal of a step that names kind, one the engine no longer carries out.
func removedKindLine(kind string) string {
	return `kind "` + kind + `" is no longer one of the engine's: kind command runs the project's own deploy commands`
}

// TestReleaseKindsGenericProjectFileRefusesRemovedKind: a project file whose release names a removed kind is refused at
// that step's kind, with the line that names the kind.
func TestReleaseKindsGenericProjectFileRefusesRemovedKind(t *testing.T) {
	t.Parallel()
	for _, kind := range removedReleaseKinds() {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			text := "[release]\n[[release.steps]]\nstep = \"publish\"\nundo = \"unpublish\"\nkind = \"" + kind + "\"\n"
			_, _, _, err := parseProjectRelease([]byte(text))
			var fieldErr *epicFieldError
			if !errors.As(err, &fieldErr) {
				t.Fatalf("parseProjectRelease error = %v, want *epicFieldError", err)
			}
			if fieldErr.field != "release.steps[0].kind" || fieldErr.reason != removedKindLine(kind) {
				t.Errorf("refused %q: %q, want release.steps[0].kind: %q", fieldErr.field, fieldErr.reason,
					removedKindLine(kind))
			}
		})
	}
}

// TestReleaseKindsGenericCreateEpicRefusesRemovedKind: CreateEpic refuses a removed kind named by a contract's release
// step, and by the project file an epic takes its release from, with the line that names the kind.
func TestReleaseKindsGenericCreateEpicRefusesRemovedKind(t *testing.T) {
	t.Parallel()
	for _, kind := range removedReleaseKinds() {
		t.Run(kind+" in a contract", func(t *testing.T) {
			t.Parallel()
			st := epicTestStore(t)
			client := newEpicsClient(t, startEpicServer(t, st))
			repo := stepGitTestRepo(t)
			req := fullEpicRequest(repo, epicServiceID)
			req.Contract.ReleaseSteps = []*v1.EpicReleaseStep{{Step: "Synthetic.", Undo: "Synthetic undo.", Kind: kind}}
			acceptEpicContract(t, st, req.Contract)

			_, err := client.CreateEpic(t.Context(), connect.NewRequest(req.request()))
			wantConnectError(t, err, connect.CodeInvalidArgument, "release_steps[0].kind: "+removedKindLine(kind))
			wantNoEpicStored(t, st)
		})
		t.Run(kind+" in the project file", func(t *testing.T) {
			t.Parallel()
			st := epicTestStore(t)
			client := newEpicsClient(t, startEpicServer(t, st))
			repo := stepGitTestRepo(t)
			stepGitTestCommit(t, repo, map[string]string{".orrery/project.toml": "[release]\n" +
				"[[release.steps]]\n" +
				"step = \"Synthetic.\"\n" +
				"target = \"Synthetic target.\"\n" +
				"undo = \"Synthetic undo.\"\n" +
				"kind = \"" + kind + "\"\n"})
			req := noReleaseEpicCreate(repo)
			acceptEpicContract(t, st, req.Contract)

			_, err := client.CreateEpic(t.Context(), connect.NewRequest(req.request()))
			wantConnectError(t, err, connect.CodeInvalidArgument,
				".orrery/project.toml: release.steps[0].kind: "+removedKindLine(kind))
			wantNoEpicStored(t, st)
		})
	}
}

// TestReleaseKindsGenericParamsReserved: the fields of EpicReleaseParams that the removed kinds read are reserved, by
// number and by name, so no later field can reuse them, and none of them is still a field.
func TestReleaseKindsGenericParamsReserved(t *testing.T) {
	t.Parallel()
	desc := (&v1.EpicReleaseParams{}).ProtoReflect().Descriptor()
	for _, number := range []protoreflect.FieldNumber{3, 4, 5, 7, 8, 9} {
		if !desc.ReservedRanges().Has(number) {
			t.Errorf("field number %d is not reserved", number)
		}
		if desc.Fields().ByNumber(number) != nil {
			t.Errorf("field number %d is still a field", number)
		}
	}
	for _, name := range []protoreflect.Name{"flake", "input", "url", "units", "package", "nix"} {
		if !desc.ReservedNames().Has(name) {
			t.Errorf("name %q is not reserved", name)
		}
		if desc.Fields().ByName(name) != nil {
			t.Errorf("name %q is still a field", name)
		}
	}
}
