package enginehost

import (
	"errors"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/runcost"
)

func TestRunCostSlowdownsFloorsFromProjectFile(t *testing.T) {
	t.Parallel()
	defaults := runcost.DefaultFloors

	t.Run("defaults with no table", func(t *testing.T) {
		t.Parallel()
		for _, text := range []string{"", "[release]\nthen = \"announce\"\n", "[run_cost]\n"} {
			floors, err := ParseProjectRunCost([]byte(text))
			if err != nil || floors != defaults {
				t.Errorf("ParseProjectRunCost(%q) = %+v, %v, want the defaults and no error", text, floors, err)
			}
		}
	})

	t.Run("each key replaces its floor", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			text string
			want runcost.Floors
		}{
			{"[run_cost]\ntest_floor = 9\n", runcost.Floors{Test: 9 * time.Second, Gate: defaults.Gate}},
			{"[run_cost]\ngate_floor = 120\n", runcost.Floors{Test: defaults.Test, Gate: 120 * time.Second}},
			{"[run_cost]\ntest_floor = 9\ngate_floor = 120\n", runcost.Floors{Test: 9 * time.Second, Gate: 120 * time.Second}},
		} {
			floors, err := ParseProjectRunCost([]byte(tc.text))
			if err != nil || floors != tc.want {
				t.Errorf("ParseProjectRunCost(%q) = %+v, %v, want %+v and no error", tc.text, floors, err, tc.want)
			}
		}
	})

	t.Run("refuses each malformed value", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct{ text, want string }{
			{"run_cost = 5\n", "run_cost: not a table"},
			{"[run_cost]\nother = 1\n", "run_cost.other: unknown key"},
			{"[run_cost]\ntest_floor = \"5\"\n", "run_cost.test_floor: not an integer"},
			{"[run_cost]\ngate_floor = 2.5\n", "run_cost.gate_floor: not an integer"},
			{"[run_cost]\ntest_floor = 0\n", "run_cost.test_floor: outside 1 to 9223372036 seconds"},
			{"[run_cost]\ngate_floor = -1\n", "run_cost.gate_floor: outside 1 to 9223372036 seconds"},
			{"[run_cost]\ngate_floor = 9223372037\n", "run_cost.gate_floor: outside 1 to 9223372036 seconds"},
		} {
			_, err := ParseProjectRunCost([]byte(tc.text))
			var fieldErr *epicFieldError
			if !errors.As(err, &fieldErr) || err.Error() != tc.want {
				t.Errorf("ParseProjectRunCost(%q) error = %v, want the field refusal %q", tc.text, err, tc.want)
			}
		}
	})

	t.Run("reads the floors at the commit", func(t *testing.T) {
		t.Parallel()
		repo := stepGitTestRepo(t)
		base := stepGitTestRun(t, repo, "rev-parse", "HEAD")
		withFile := stepGitTestCommit(t, repo, map[string]string{
			".orrery/project.toml": "[run_cost]\ntest_floor = 9\n",
		})
		stepGitTestWrite(t, repo, ".orrery/project.toml", "[run_cost]\ntest_floor = 3\n")

		floors, err := ReadProjectRunCost(t.Context(), hostexec.NewLocal(), repo, withFile)
		want := runcost.Floors{Test: 9 * time.Second, Gate: defaults.Gate}
		if err != nil || floors != want {
			t.Fatalf("ReadProjectRunCost at the commit with the file = %+v, %v, want %+v", floors, err, want)
		}
		none, err := ReadProjectRunCost(t.Context(), hostexec.NewLocal(), repo, base)
		if err != nil || none != defaults {
			t.Fatalf("ReadProjectRunCost at the commit without the file = %+v, %v, want the defaults", none, err)
		}
	})
}
