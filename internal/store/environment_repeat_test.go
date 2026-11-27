package store

import "testing"

// TestEnvironmentRepeated: two checks repeat each other only when both exited EnvironmentExit without timing out, at the
// same revision, with the same stderr; any change between them is progress.
func TestEnvironmentRepeated(t *testing.T) {
	t.Parallel()
	exited := NodeCheck{State: NodeEnded, Revision: "rev-1", Exit: EnvironmentExit, Stderr: "no slot"}
	cases := []struct {
		name     string
		previous func(NodeCheck) NodeCheck
		want     bool
	}{
		{"the same exit, revision and stderr repeats", func(c NodeCheck) NodeCheck { return c }, true},
		{"another stderr is progress", func(c NodeCheck) NodeCheck { c.Stderr = "box gone"; return c }, false},
		{"another revision is progress", func(c NodeCheck) NodeCheck { c.Revision = "rev-2"; return c }, false},
		{"a previous run that exited 1 is not repeated", func(c NodeCheck) NodeCheck { c.Exit = 1; return c }, false},
		{"a previous run that timed out is not repeated",
			func(c NodeCheck) NodeCheck { c.TimedOut = true; return c }, false},
		{"a previous run lost at a restart is not repeated",
			func(c NodeCheck) NodeCheck { c.NotRun = LostAtRestart; return c }, false},
		{"a previous run still running is not repeated",
			func(c NodeCheck) NodeCheck { c.State = NodeRunning; return c }, false},
	}
	for _, tc := range cases {
		if got := EnvironmentRepeated(exited, tc.previous(exited)); got != tc.want {
			t.Errorf("%s: EnvironmentRepeated = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestEnvironmentRepeatedRun: two evidence runs repeat each other only when both exited EnvironmentExit without timing
// out, at the same revision, with stderr logs of the same hash, and the earlier one has ended.
func TestEnvironmentRepeatedRun(t *testing.T) {
	t.Parallel()
	exited := EvidenceRun{
		State: runEnded, Revision: "rev-1", Exit: EnvironmentExit, NotCaptured: NotCapturedEnvironment,
		StderrHash: "h1",
	}
	cases := []struct {
		name     string
		previous func(EvidenceRun) EvidenceRun
		want     bool
	}{
		{"the same exit, revision and stderr repeats", func(r EvidenceRun) EvidenceRun { return r }, true},
		{"another stderr is progress", func(r EvidenceRun) EvidenceRun { r.StderrHash = "h2"; return r }, false},
		{"another revision is progress", func(r EvidenceRun) EvidenceRun { r.Revision = "rev-2"; return r }, false},
		{"a previous run that exited 1 is not repeated",
			func(r EvidenceRun) EvidenceRun { r.Exit = 1; return r }, false},
		{"a previous run not ended is not repeated",
			func(r EvidenceRun) EvidenceRun { r.State = runJudging; return r }, false},
	}
	for _, tc := range cases {
		if got := EnvironmentRepeatedRun(exited, tc.previous(exited)); got != tc.want {
			t.Errorf("%s: EnvironmentRepeatedRun = %v, want %v", tc.name, got, tc.want)
		}
	}
}
