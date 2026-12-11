package enginehost

import (
	"errors"
	"testing"
)

// TestPlaceRunnersRefusesClassNamedTwice: a project file whose two runners name one class in machines is refused, naming
// the second runner's machines field and the class.
func TestPlaceRunnersRefusesClassNamedTwice(t *testing.T) {
	t.Parallel()
	const argv = `argv = ["scripts/gate-remote.sh"]`
	const note = `note = "Use it for heavy tests."`
	text := runnerTable(`name = "box"`, argv, note, `machines = ["vermissian", "gnomon"]`) +
		runnerTable(`name = "mirror_two"`, argv, note, `machines = ["gnomon"]`)
	_, err := ParseProjectRunners([]byte(text))
	var fieldErr *epicFieldError
	if !errors.As(err, &fieldErr) {
		t.Fatalf("ParseProjectRunners error = %v, want *epicFieldError", err)
	}
	const field = "release.runners[1].machines"
	const reason = `duplicate class "gnomon"`
	if fieldErr.field != field || fieldErr.reason != reason {
		t.Errorf("refused %q: %q, want %q: %q", fieldErr.field, fieldErr.reason, field, reason)
	}
}

// TestPlaceRunnersFindsRunnerOfEachClass: the runner whose machines name a class is found for each class the file names,
// and no runner is found for a class none names.
func TestPlaceRunnersFindsRunnerOfEachClass(t *testing.T) {
	t.Parallel()
	const argv = `argv = ["scripts/gate-remote.sh"]`
	const note = `note = "Use it for heavy tests."`
	text := runnerTable(`name = "box"`, argv, note, `machines = ["vermissian"]`) +
		runnerTable(`name = "mirror_two"`, argv, note, `machines = ["gnomon", "orchard"]`)
	runners, err := ParseProjectRunners([]byte(text))
	if err != nil {
		t.Fatalf("ParseProjectRunners error = %v, want nil", err)
	}
	for class, want := range map[string]string{"vermissian": "box", "gnomon": "mirror_two", "orchard": "mirror_two"} {
		runner, found := runnerNamingClass(runners, class)
		if !found || runner.Name != want {
			t.Errorf("runnerNamingClass(%q) = %q, %t, want %q, true", class, runner.Name, found, want)
		}
	}
	if runner, found := runnerNamingClass(runners, "unnamed"); found {
		t.Errorf("runnerNamingClass(%q) = %q, true, want none", "unnamed", runner.Name)
	}
}
