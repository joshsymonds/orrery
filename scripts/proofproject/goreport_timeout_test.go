package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

const (
	timeoutHeader = "panic: test timed out after 8m0s"
	timeoutRuns   = `{"Action":"start","Package":"` + hostPath + `"}
{"Action":"run","Package":"` + hostPath + `","Test":"TestHostSeam"}
{"Action":"run","Package":"` + hostPath + `","Test":"TestHostSeam/child"}
`
	timeoutPanic = `{"Action":"output","Package":"` + hostPath + `","Test":"TestHostSeam/child","Output":"` + timeoutHeader + `\n"}
`
	timeoutFail = `{"Action":"fail","Package":"` + hostPath + `"}
`
)

func TestGoTimeoutReport(t *testing.T) {
	fx := newBatchFixture(t, selectedRecipe, selectedRace, selectedBudget, selectedSockets)
	fx.fail = true
	fx.events = timeoutRuns + timeoutPanic + timeoutFail
	obs := fx.run(t)
	race := wantGo(t, obs, selectedRace, goFailed)
	if obs.Truncated || obs.Integrity != goMixed || obs.GetExitCode() == 0 || race.Outputs[0].Integrity != goOK {
		t.Fatal("completed failure misclassified", obs)
	}
	raw, err := os.ReadFile(filepath.Join(fx.req.Artifacts, race.Outputs[0].Name))
	if err != nil || string(raw) != fx.events {
		t.Fatalf("lost raw report: %q %v", raw, err)
	}
	for _, id := range []string{selectedRace, selectedBudget, selectedSockets} {
		m := wantGo(t, obs, id, goFailed)
		for _, part := range []string{hostPath, timeoutHeader, "2 unfinished", "TestHostSeam/child"} {
			if !strings.Contains(m.Reason, part) {
				t.Errorf("%s lacks %q: %s", id, part, m.Reason)
			}
		}
		if !slices.Contains(obs.Coverage.Gaps, id+": "+m.Reason) || slices.Contains(obs.Coverage.Members, id) {
			t.Errorf("lost gap for %s: %v", id, obs.Coverage)
		}
	}
	if m := wantGo(t, obs, "package:"+hostPath, goFailed); !strings.Contains(m.Reason, timeoutHeader) {
		t.Fatal(m)
	}
	for _, id := range []string{"test:" + hostPath + "/TestHostSeam", "test:" + hostPath + "/TestHostSeam/child", hostScan} {
		m := wantGo(t, obs, id, goMissing)
		if !strings.Contains(m.Reason, timeoutHeader) {
			t.Errorf("%s lacks timeout: %s", id, m.Reason)
		}
	}
}

func TestGoTimeoutBoundaries(t *testing.T) {
	timeout := timeoutRuns + timeoutPanic + timeoutFail
	pkgPanic := strings.Replace(timeoutPanic, `"Test":"TestHostSeam/child",`, "", 1)
	pkgPass := strings.Replace(timeoutFail, "fail", "pass", 1)
	completedTests := strings.TrimSuffix(passedHost, pkgPass) + pkgPanic
	for _, tc := range []struct {
		name, stream, required string
		exitOK, truncated      bool
		state                  v1.ProofRecord_Outcome
		reason                 string
	}{
		{"package output", timeoutRuns + pkgPanic + timeoutFail, "", false, false, goFailed, timeoutHeader},
		{"all children finished", completedTests + timeoutFail, "", false, false, goFailed, timeoutHeader},
		{"unexpected success", timeout, "", true, false, goConflict, timeoutHeader},
		{"passing package", completedTests + pkgPass, "", true, false, goConflict, timeoutHeader},
		{"required unfinished", timeout, "TestHostSeam", false, false, goMissing, timeoutHeader},
		{"required absent", timeout, "TestAbsent", false, false, goMissing, "TestAbsent"},
		{"missing package terminal", timeoutRuns + timeoutPanic, "", false, true, goMissing, "1 package terminals missing"},
		{"ordinary failure with unfinished tests", timeoutRuns + timeoutFail, "", false, true, goMissing, "2 test terminals missing"},
		{"invalid duration", strings.Replace(timeout, "8m0s", "a while", 1), "", false, true, goMissing, "2 test terminals missing"},
		{"quoted panic", strings.Replace(timeout, "panic:", "example: panic:", 1), "", false, true, goMissing, "2 test terminals missing"},
		{"malformed", timeout + "{", "", false, true, goMissing, "unexpected end of JSON input"},
		{"mixed", timeout + `{"Action":"run","Package":"other","Test":"TestOther"}` + "\n", "", false, true, goMissing, "1 test terminals missing"},
		{"other failed package", timeout + `{"Action":"run","Package":"other","Test":"TestOther"}
{"Action":"fail","Package":"other"}
`, "", false, true, goMissing, "1 test terminals missing"},
		{"unknown event", timeoutRuns + `{"Action":"unknown","Package":"other"}` + "\n" + timeoutPanic + timeoutFail, "", false, true, goMissing, "unknown Go action"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := newBatchFixture(t, selectedRecipe, selectedRace)
			fx.events, fx.fail = tc.stream, !tc.exitOK
			if tc.required != "" {
				fx.req.Expected[0].Tests = []string{tc.required}
			}
			obs := fx.run(t)
			m := wantGo(t, obs, selectedRace, tc.state)
			if strings.Contains(tc.stream, timeoutPanic) && !strings.Contains(m.Reason, timeoutHeader) {
				t.Errorf("timeout missing from %q", m.Reason)
			}
			if obs.Truncated != tc.truncated || (m.Outputs[0].Integrity == goMixed) != tc.truncated ||
				!strings.Contains(m.Reason, tc.reason) || obs.GetExitCode() == 0 || len(obs.Coverage.Gaps) == 0 {
				t.Fatalf(
					"truncated=%t, integrity=%s, gaps=%v",
					obs.Truncated,
					m.Outputs[0].Integrity,
					obs.Coverage.Gaps,
				)
			}
			if slices.Contains(obs.Coverage.Members, hostScan) || slices.Contains(obs.Coverage.Members, selectedRace) {
				t.Fatalf("gave credit: %v", obs.Coverage)
			}
		})
	}
}

func TestGoFailureDiagnosis(t *testing.T) {
	fx := newBatchFixture(t, selectedRecipe, selectedRace)
	fx.fail = true
	fx.events = strings.ReplaceAll(passedHost, "pass", "fail")
	m := wantGo(t, fx.run(t), selectedRace, goFailed)
	if !strings.Contains(m.Reason, hostPath+"/TestHostSeam") {
		t.Fatalf("failed test missing from %q", m.Reason)
	}
	var runs strings.Builder
	for i := range 1000 {
		fmt.Fprintf(&runs, `{"Action":"run","Package":"%s","Test":"TestN%d"}`+"\n", hostPath, i)
	}
	fx.events = timeoutRuns + runs.String() + timeoutPanic + timeoutFail
	m = wantGo(t, fx.run(t), selectedRace, goFailed)
	if !strings.Contains(m.Reason, "1002 unfinished") || strings.Contains(m.Reason, "TestN999") ||
		!strings.Contains(m.Reason, "TestHostSeam") {
		t.Fatalf("unexpected timeout summary: %s", m.Reason)
	}
}

func TestGoTimeoutClaims(t *testing.T) {
	fx := newBatchFixture(t, selectedRecipe, selectedRace, selectedBudget, selectedSockets)
	fx.events = timeoutRuns + timeoutPanic + `{"Action":"fail","Package":"` + hostPath + `","Test":"TestHostSeam"}
` + timeoutFail
	fx.fail = true
	fx.req.Expected[0].Tests = []string{"TestHostSeam"}
	fx.req.Expected[1].Tests = []string{"TestAbsent"}
	fx.req.Expected[2].Tests = []string{"TestHostSeam"}
	obs := fx.run(t)
	for _, m := range []*v1.ProofRecord_Member{
		wantGo(t, obs, selectedRace, goFailed),
		wantGo(t, obs, selectedBudget, goMissing),
		wantGo(t, obs, selectedSockets, goFailed),
		wantGo(t, obs, hostScan, goFailed),
	} {
		if !strings.Contains(m.Reason, timeoutHeader) ||
			(m.State == goMissing && !strings.Contains(m.Reason, "TestAbsent")) {
			t.Errorf("lost claim or timeout for %s: %s", m.Name, m.Reason)
		}
	}
}
