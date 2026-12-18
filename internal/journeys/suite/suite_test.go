// Package suite exercises cross-package behavior through the same binaries as
// the owner and nodes use. The default Go test entrypoint runs the smoke set.
package suite

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/journeys"
)

func TestJourneys(t *testing.T) {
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
			res, err := runner.launch(ctx, sc.Name, "normal", nil)
			if err != nil {
				t.Fatalf("journey process: %v", err)
			}
			for _, ev := range res.Events {
				t.Logf("%v %s %s %s %s %s %d", ev.Elapsed, ev.Source, ev.Kind, ev.Name, ev.Phase, ev.Outcome, ev.Bytes)
			}
			if res.Version != 1 || res.Name != sc.Name || res.Revision != runner.revision || !res.Passed ||
				res.Failure != "" {
				t.Fatalf("incomplete journey %q: %s, checks %v", sc.Name, res.Failure, res.Checks)
			}
			if err := journeys.Verify(sc.Required, res.Checks); err != nil {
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
