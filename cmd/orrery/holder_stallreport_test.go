package main

import (
	"strings"
	"testing"
	"time"
)

// TestStallReportPulseHolderParsesStallPointFlags parses the holder's command line with --stall-point and
// --stall-point-runs beside --gate-limit. The point is read in microseconds, and the run count as a count.
func TestStallReportPulseHolderParsesStallPointFlags(t *testing.T) {
	parsed, err := parseHolder([]string{
		"--session", "s1", "--gate-limit", "30", "--stall-point", "2000000", "--stall-point-runs", "3", "--",
		"/bin/true",
	})
	if err != nil {
		t.Fatalf("parseHolder: %v", err)
	}
	if want := 2 * time.Second; parsed.stallPoint != want {
		t.Errorf("stall point = %v, want %v", parsed.stallPoint, want)
	}
	if parsed.stallPointRuns != 3 {
		t.Errorf("stall point runs = %d, want 3", parsed.stallPointRuns)
	}
}

// TestStallReportPulseHolderRefusesStallPointFlagsWithoutGateLimit gives each stall point flag without --gate-limit.
// Each is a usage error that names the flag it needs, and nothing is started.
func TestStallReportPulseHolderRefusesStallPointFlagsWithoutGateLimit(t *testing.T) {
	cases := []struct {
		name string
		flag []string
		want string
	}{
		{name: "stall point", flag: []string{"--stall-point", "2000000"}, want: "--stall-point needs --gate-limit"},
		{
			name: "stall point runs",
			flag: []string{"--stall-point-runs", "3"},
			want: "--stall-point-runs needs --gate-limit",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			work := chdirTemp(t)
			root := shortStateDir(t)
			args := append([]string{"holder", "--state-dir", root, "--session", "s1"}, tc.flag...)
			args = append(args, "--")
			args = append(args, shellChild(t, "touch started")...)
			res := awaitHolderRefusal(t, work, root, args)
			if !strings.Contains(res.stderr, tc.want) {
				t.Errorf("stderr %q, want it to say %q", res.stderr, tc.want)
			}
		})
	}
}

// TestStallReportPulseHolderRefusesStallPointFlagsNotPositive gives each stall point flag a value that is not a
// positive whole number in its range, with a gate limit. Each is a usage error.
func TestStallReportPulseHolderRefusesStallPointFlagsNotPositive(t *testing.T) {
	cases := []struct {
		flag  string
		value string
	}{
		{flag: "--stall-point", value: "0"},
		{flag: "--stall-point", value: "-1"},
		{flag: "--stall-point", value: "x"},
		{flag: "--stall-point", value: "1.5"},
		{flag: "--stall-point", value: "9223372036854775807"},
		{flag: "--stall-point-runs", value: "0"},
		{flag: "--stall-point-runs", value: "-1"},
		{flag: "--stall-point-runs", value: "x"},
	}
	for _, tc := range cases {
		t.Run(tc.flag+" "+tc.value, func(t *testing.T) {
			_, err := parseHolder([]string{
				"--session", "s1", "--gate-limit", "30", tc.flag, tc.value, "--", "/bin/true",
			})
			if err == nil {
				t.Errorf("parseHolder with %s %s succeeded, want a usage error", tc.flag, tc.value)
			}
		})
	}
}
