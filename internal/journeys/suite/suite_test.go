// Package suite exercises cross-package behavior through the same binaries as
// the owner and nodes use. The default Go test entrypoint runs the smoke set.
package suite

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/journeys/timeline"
)

func TestJourneys(t *testing.T) {
	t.Parallel()
	cases, err := selectCases(os.LookupEnv("ORRERY_JOURNEY_PROOF"))
	if err != nil || len(cases) == 0 {
		t.Fatal("no such journey selection")
	}
	runner := prepare(t)
	if os.Getenv("ORRERY_JOURNEY_PROOF") == "runtime" {
		t.Run("controls", runner.controls)
	}
	t.Logf("revision %s, selected %d", runner.revision, len(cases))
	for _, sc := range cases {
		t.Run(sc.Name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
			defer cancel()
			started := time.Now()
			res, runErr := runner.launch(ctx, sc.Name, "normal", nil)
			report, err := timeline.Report(sc, runner.revision, res, runErr, time.Since(started))
			t.Logf(
				"%s %v setup=%v work=%v teardown=%v prompts=%dB attempts=%v checks=%d",
				sc.Name,
				report.Elapsed,
				report.Time.Stages["setup"],
				report.Time.Stages["work"],
				report.Time.Stages["teardown"],
				report.Time.PromptBytes,
				report.Time.Attempts,
				len(report.Checks),
			)
			if dir := os.Getenv("ORRERY_JOURNEY_OUTPUT"); dir != "" {
				data, encodeErr := json.Marshal(report)
				if encodeErr != nil {
					t.Fatal(encodeErr)
				}
				if writeErr := os.WriteFile(filepath.Join(dir, sc.Name+".json"), data, 0600); writeErr != nil {
					t.Fatal(writeErr)
				}
			}
			if err != nil {
				for _, ev := range res.Events {
					t.Logf("%v %s %s %s %s %s", ev.Elapsed, ev.Source, ev.Kind, ev.Name, ev.Phase, ev.Outcome)
				}
				t.Fatal(err)
			}
		})
	}
}

func TestRuntimeSelection(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{"", "runtime-unknown", "runtime,"} {
		if _, err := selectCases(bad, true); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	cases, err := selectCases("runtime", true)
	if err != nil || len(cases) != 2 || cases[0].Name != "runtime-claude" || cases[1].Name != "runtime-codex" {
		t.Fatalf("incomplete runtime group: %v", err)
	}
}
