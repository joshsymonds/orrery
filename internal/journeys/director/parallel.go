package director

import (
	"context"
	"time"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

const envCommand = "/usr/bin/env"
const testRunFlag = "-run"

// ParallelPrompt keeps the greeting behavior fixed while changing test scheduling.
const ParallelPrompt = "Run both independent TestGreeting cases in parallel. Preserve hello and both assertions."

// ParallelConclusion is the target of the direct before and after measurement.
const ParallelConclusion = "TestGreeting passes and its measured count is parallel_cases=2"

// ParallelCapture measures actual Go scheduling events in the private project.
func ParallelCapture() []string {
	return []string{envCommand, "scripts/measure", testRunFlag, "^TestGreeting$"}
}

// ProposeParallel binds the same measurement to the agreement and Change.
func ProposeParallel(ctx context.Context, call Call, repo, host string, when time.Time) error {
	return propose(ctx, call, repo, host, when, func(id, repo string) *enginev1.EpicContract {
		c := specification(id, repo)
		c.Title, c.Intent = "Run greeting cases concurrently", ParallelPrompt
		c.Approach = "Compare the number of TestGreeting subtests paused by Go before and after adding t.Parallel. Both commands should pass. Review the diff and retained captures before publishing."
		c.Exclusions = []string{"Only edit greeting_test.go. Keep the measurement command unchanged."}
		r := c.Requirements[0]
		r.Text = ParallelPrompt
		r.Item.Artifacts = []string{"measurement.txt"}
		r.Item.Capture, r.Item.Conclusion = ParallelCapture(), ParallelConclusion
		return c
	})
}
