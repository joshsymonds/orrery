package build

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestEngineerOwnsCorrection(t *testing.T) {
	t.Parallel()
	task := store.ChangeTask{Seq: 1, Build: store.TaskBuild{Base: "agreed", Attempt: 2}}
	epic := store.ChangeRow{ID: "change", Base: "agreed", StoredBase: "rejected", Phase: "correcting"}
	brief := OrdinaryBrief(epic, task, gates.Gate{}, nil, "wrong punctuation", PreviousAttempt{})
	for _, want := range []string{"responsible Engineer", "step_start", "rejected", "wrong punctuation", "agreed"} {
		if !strings.Contains(brief, want) {
			t.Errorf("missing %q", want)
		}
	}
}
