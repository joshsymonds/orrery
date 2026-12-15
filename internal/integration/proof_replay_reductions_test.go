//go:build proofreplay

package integration_test

import (
	"strings"
	"testing"
)

func TestProofReplayReductions(t *testing.T) {
	side := newReplaySide(t)
	cases := replayManifest(t)
	const ids = "Warden S5 S7 S11-a S11-b S11 S12 host-seam unique-lint merge-compile compile-fixed merge-lint lint-fixed T11-absent T11-moved Android-base Android-overlay1 Android-overlay2 Android-overlay3 Android-later partial retry coordinated"
	var got []string
	for _, c := range cases {
		got = append(got, c.ID)
	}
	if strings.Join(got, " ") != ids {
		t.Fatalf("incomplete manifest %v", got)
	}
	t.Log(
		"Cutover pairs, full/changed. Agreement run IDs are historical observations. Inputs and S11 failure causes are synthetic reductions.",
	)
	for _, input := range cases {
		t.Run(input.ID, func(t *testing.T) {
			c := prepareReplay(t, input)
			oracle := newReplayOracle(c)
			if c.ID == "S5" {
				copyCase := prepareReplay(t, input)
				if c.Base != copyCase.Base || c.Candidate != copyCase.Candidate || c.Repository == copyCase.Repository {
					t.Fatal("unmatched private inputs")
				}
				traceCheck(t, side.Warm(t.Context(), copyCase))
				replayWrite(t, copyCase.Repository, "core/value.go", "package core")
				if _, err := side.RunBaseline(t.Context(), copyCase); err == nil {
					t.Fatal("credited dirty checkout")
				}
			}
			start := len(side.Journal)
			o, err := side.RunBaseline(t.Context(), c)
			traceCheck(t, err)
			journal := side.Journal[start:]
			for _, a := range journal {
				if a.ExitCode != 0 {
					t.Logf("failing %s pid=%s %s", a.WorkID, a.ProcessID, a.Output)
				}
			}

			oracle.Observe(o.Mode, journal)
			r, err := oracle.Reduce(c, o)
			if err != nil {
				t.Fatalf("%v: %+v", err, o)
			}
			t.Logf(
				"Cutover %s %s pass=%v failures=%v uncovered=%v starts=%d",
				c.ID,
				c.Input.Source,
				o.Witnesses,
				o.Findings,
				o.Uncovered,
				r.Launches,
			)
			if c.ID == "T11-absent" {
				o.Witnesses = o.Uncovered
				o.Uncovered = nil
				if _, err := oracle.Reduce(c, o); err == nil {
					t.Fatal("credited absent witness")
				}
				t.Log("failing T11 witness control: rejected false credit despite green command")
			}
			if c.Input.Pair && (r.Overhead != 2 || r.Launches != 7 || r.DuplicateStarts != int64(len(c.Obligations))) {
				t.Fatalf("lost scan or pair: %+v", r)
			}
			if len(o.Findings) > 0 && r.Failures == 0 {
				t.Fatal("failure cost omitted")
			}
			if c.Input.Repair {
				t.Logf("repaired %s passing control", strings.Join(o.Witnesses, ","))
			}
		})
	}
}
