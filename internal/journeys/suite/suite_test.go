// Package suite exercises cross-package behavior through the same binaries as
// the owner and nodes use. The default Go test entrypoint runs the smoke set.
package suite

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/journeys/reuse"

	"github.com/joshsymonds/orrery/internal/journeys/timeline"
)

// The four repair cases took up to 66 seconds together on Vermissian,
// against 46 seconds for the longest case alone. Allow contention with
// other packages under the eight-minute Go gate timeout. These are hang
// guards. The parent leaves time for bounded cleanup and the last report.
const (
	worldTimeout  = 4 * time.Minute
	reportTimeout = worldTimeout + 15*time.Second
)

func TestJourneys(t *testing.T) {
	t.Parallel()
	cases, err := selectCases(os.LookupEnv("ORRERY_JOURNEY_PROOF"))
	if err != nil {
		t.Fatalf("select journeys: %v", err)
	}
	if len(cases) == 0 {
		t.Fatal("no such journey selection")
	}
	runner := prepare(t)
	proof := os.Getenv("ORRERY_JOURNEY_PROOF")
	if proof == "remaining" {
		if err := checkSmoke(os.Getenv("ORRERY_JOURNEY_SMOKE_REPORT"), runner.revision); err != nil {
			t.Fatal(err)
		}
		reused, err := smokeNames()
		if err != nil {
			t.Fatal(err)
		}
		t.Logf(
			"reused smoke cases %s from the full check of reviewed %s",
			strings.Join(reused, ","),
			runner.revision,
		)
	}
	if proof == "runtime" || proof == "all" || proof == "sad" || proof == "remaining" {
		t.Run("controls", runner.controls)
		t.Run("startup", runner.startup)
	}
	names := make([]string, 0, len(cases))
	for _, sc := range cases {
		names = append(names, sc.Name)
	}
	t.Logf("revision %s, selected %s", runner.revision, strings.Join(names, ","))
	if dir := os.Getenv("ORRERY_JOURNEY_OUTPUT"); dir != "" {
		if err := os.WriteFile(
			filepath.Join(dir, "selected"),
			[]byte(strings.Join(names, "\n")+"\n"),
			0600,
		); err != nil {
			t.Fatal(err)
		}
	}
	for _, sc := range cases {
		t.Run(sc.Name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), reportTimeout)
			defer cancel()
			started := time.Now()
			res, runErr := runner.launch(ctx, sc.Name, "normal", nil)
			report, err := timeline.Report(sc, runner.revision, res, runErr, time.Since(started))
			t.Logf(
				"%s %v setup=%v work=%v teardown=%v prompts=%dB replies=%dB attempts=%v checks=%d",
				sc.Name,
				report.Elapsed,
				report.Time.Stages["setup"],
				report.Time.Stages["work"],
				report.Time.Stages["teardown"],
				report.Time.PromptBytes,
				report.Time.ReplyBytes,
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
					if ev.Role == "warden" && ev.Phase == "start" && len(ev.Data) > 0 {
						if reason := wardenDiagnostic(string(ev.Data)); reason != "" {
							t.Logf("Warden wake %s", reason)
						}
					}
					t.Logf("%v %s %s %s %s %s", ev.Elapsed, ev.Source, ev.Kind, ev.Name, ev.Phase, ev.Outcome)
				}
				t.Fatal(err)
			}
		})
	}
}

func TestRuntimeSelection(t *testing.T) {
	t.Parallel()
	actual, err := smokeNames()
	// The smoke set is exactly these cases in declaration order: a case added to or dropped from it changes what just
	// check runs and what CI's remaining selection reuses, so it must change here too.
	want := []string{"runtime-claude", "delivery-proposal", "conversation-happy"}
	if err != nil || !slices.Equal(actual, want) {
		t.Fatalf("Go smoke set %v (%v), want exactly %v", actual, err, want)
	}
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

// An unset ORRERY_JOURNEY_SMOKE_REPORT is refused before any file is opened, and the refusal names the variable, so
// CI's remaining selection points at its missing wiring rather than at whatever an empty path resolves to.
func TestRemainingNeedsTheReviewedSmokeReport(t *testing.T) {
	t.Parallel()
	err := checkSmoke("", strings.Repeat("a", 40))
	if err == nil {
		t.Fatal("missing smoke evidence was accepted")
	}
	if pathErr, opened := errors.AsType[*fs.PathError](err); opened {
		t.Errorf("an empty smoke report path was opened as %q: %v", pathErr.Path, err)
	}
	if !strings.Contains(err.Error(), "ORRERY_JOURNEY_SMOKE_REPORT") {
		t.Errorf("refusal %q does not name ORRERY_JOURNEY_SMOKE_REPORT", err)
	}
}

func smokeNames() ([]string, error) {
	cases, err := selectCases("", false)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(cases))
	for _, s := range cases {
		names = append(names, s.Name)
	}
	return names, nil
}

func checkSmoke(path, revision string) error {
	if path == "" {
		return errors.New("ORRERY_JOURNEY_SMOKE_REPORT is unset: remaining needs the full check's smoke report")
	}
	names, err := smokeNames()
	if err != nil {
		return err
	}
	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return err
	}
	return errors.Join(reuse.Verify(f, revision, names), f.Close())
}
