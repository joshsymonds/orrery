package interpret

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/taskspec"
)

// TestTaskVersionReleaseIntegratorPointsToTheCurrentVersion: an accepted task at version 2 is listed by its title and
// composed commit alone, and the Tasks section points to change_get for its current spec version rather than carrying it:
// none of the lines taskspec.Lines gives it, nor its deliverable, is in the section.
func TestTaskVersionReleaseIntegratorPointsToTheCurrentVersion(t *testing.T) {
	t.Parallel()
	created := time.Date(2026, 11, 18, 9, 0, 0, 0, time.UTC)
	deliverable := "a cache that expires"
	task := store.ChangeTask{
		Seq: 1, Title: "add the cache", Deliverable: deliverable, Files: []string{"cache.go"}, Status: "done",
		Version: 2,
		Versions: []store.TaskVersion{{
			Version: 2, Source: store.SourceOrchestrator, Decision: "T1-request-1", Reason: "the cache must expire",
			State: store.VersionApplied, Deliverable: &deliverable, Created: created, Settled: created,
		}},
	}
	got := integratorTaskLines([]store.ChangeTask{task}, nil)
	want := []string{"- T1 add the cache, composed as None.", integratorTaskPointer}
	if !slices.Equal(got, want) {
		t.Errorf("integratorTaskLines = %q, want %q", got, want)
	}
	text := strings.Join(got, "\n")
	for _, line := range append(taskspec.Lines(task), deliverable) {
		if line = strings.TrimSpace(line); line != "" && strings.Contains(text, line) {
			t.Errorf("integratorTaskLines carry %q, want only the pointer to change_get", line)
		}
	}
}
