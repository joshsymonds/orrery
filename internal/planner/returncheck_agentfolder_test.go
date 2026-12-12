package planner

import (
	"context"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostexec/hostexectest"
	"github.com/joshsymonds/orrery/internal/store"
)

// observedResolver counts successful judge lookups separately from the writer profile lookup in the same file.
type observedResolver struct {
	EnvResolver
	judges int
}

func (r *observedResolver) Judge(ctx context.Context, epic store.ChangeRow, name string) error {
	r.judges++
	return r.EnvResolver.Judge(ctx, epic, name)
}

// A return reads a repeated judge once from the local role file. The only calls to the epic's host read the gate
// from the project file at the epic's base, whether the plan has one task or sixteen.
func TestReturnCheckReadsJudgeLocallyOncePerReturn(t *testing.T) {
	t.Parallel()
	epic, environ := hostEpic(t)
	recorder := hostexectest.NewRecorder(hostexec.NewLocal())
	resolve := &observedResolver{EnvResolver: NewResolver(environ, hostexec.Map{"remote": recorder})}
	check := returnCheck(t.Context(), epic, store.Review{}, resolve, false, nil)
	const project = ".orrery/project.toml"
	for _, n := range []int{1, 16} {
		resolve.judges = 0
		before := len(recorder.Calls())
		if got := check(t.Context(), returnOfTasks(n, "lint", "sonnet-high")); got != nil {
			t.Fatalf("refusals of the %d-task plan = %q, want none", n, got)
		}
		if resolve.judges != 1 {
			t.Errorf("the %d-task plan resolved its judge %d times, want 1", n, resolve.judges)
		}
		calls := recorder.Calls()[before:]
		if len(calls) != 2 {
			t.Fatalf("host calls of the %d-task plan = %+v, want only the gate's listing and read", n, calls)
		}
		for i, args := range [][]string{
			{"ls-tree", "--full-tree", epic.Base, "--", project},
			{"cat-file", "blob", epic.Base + ":" + project},
		} {
			if call := calls[i]; call.Op != "Git" || call.Path != epic.Repository || !slices.Equal(call.Args, args) {
				t.Errorf("host call %d = %+v, want git %q in %s", i, call, args, epic.Repository)
			}
		}
	}
}
