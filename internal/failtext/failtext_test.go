package failtext

import (
	"strconv"
	"strings"
	"testing"
)

// TestNormalizeReadsTheSameFailureTheSame: two runs of one failure, whose text differs only in timings, load figures,
// ids, hashes and scratch paths, normalize to the same text, and white space is collapsed.
func TestNormalizeReadsTheSameFailureTheSame(t *testing.T) {
	t.Parallel()
	cases := []struct{ name, a, b string }{
		{"a test's duration", "--- FAIL: TestRace (0.03s)", "--- FAIL: TestRace (12.40s)"},
		{"a wait", "no slot after 12s", "no slot after 1m2.5s"},
		{
			"a gate-remote load line",
			"gate-remote: load 3.12 2.80 2.11 nproc 64",
			"gate-remote: load 41.07 39.90 30.00 nproc 32",
		},
		{
			"a request id",
			"request 0f8e2c1a-77b4-4c2e-9a51-3d1e0b6f9a10 refused",
			"request 9A0B1C2D-3E4F-4A5B-8C6D-7E8F9A0B1C2D refused",
		},
		{"a commit hash", "at commit 3f3462f9b: not found", "at commit c5df311a2e0b: not found"},
		{"an id joined to a word", "req_7f3a9c2b1e failed", "req_00aa11bb22 failed"},
		{
			"a scratch path",
			"open /tmp/TestCapture3817/001/out.json: no such file",
			"open /tmp/TestCapture99/002/out.json: no such file",
		},
		{"spacing", "  box\tgone \n", "box gone"},
		{"an address", "goroutine 7 [running]: main.f(0xc0001a2b40)", "goroutine 112 [running]: main.f(0xc000ff0010)"},
		{"a host with its address", "lost orrery@ip-10-0-12-123 (exit 75)", "lost orrery@ip-172-31-5-9 (exit 75)"},
	}
	for _, tc := range cases {
		if a, b := Normalize(tc.a), Normalize(tc.b); a != b {
			t.Errorf("%s: Normalize(%q) = %q, Normalize(%q) = %q, want them equal", tc.name, tc.a, a, tc.b, b)
		}
	}
}

// TestNormalizeKeepsDifferentFailuresApart: failures that differ in their words still differ once normalized, and a
// short hex-looking word is not read as a hash.
func TestNormalizeKeepsDifferentFailuresApart(t *testing.T) {
	t.Parallel()
	cases := []struct{ name, a, b string }{
		{"another test", "--- FAIL: TestRace (0.03s)", "--- FAIL: TestOther (0.03s)"},
		{"another cause", "gate-remote: box-1 went away", "gate-remote: no slot on box-1"},
		{"a short word", "added a bad face", "added a cafe"},
	}
	for _, tc := range cases {
		if a, b := Normalize(tc.a), Normalize(tc.b); a == b {
			t.Errorf("%s: Normalize(%q) and Normalize(%q) are both %q, want them apart", tc.name, tc.a, tc.b, a)
		}
	}
	if got, want := Normalize(
		"load 3.12 on i-0abc1234def at 0xc0001a2b40 (deadbeefcafe)",
	), "load # on # at # (#)"; got != want {
		t.Errorf("Normalize = %q, want %q", got, want)
	}
}

// TestTail: Tail keeps the newest TailLines lines that are not blank, reads a carriage return as a line end, and cuts a
// long line to LineMax bytes.
func TestTail(t *testing.T) {
	t.Parallel()
	lines := make([]string, 0, 20)
	for range 20 {
		lines = append(lines, "old line")
	}
	long := strings.Repeat("é", LineMax)
	text := strings.Join(lines, "\n") + "\n\nprogress 10%\rprogress 100%\n" + long + "\nlast\n\n"
	got := strings.Split(Tail(text), "\n")
	if len(got) != TailLines || got[len(got)-1] != "last" || got[len(got)-3] != "progress 100%" {
		t.Fatalf("Tail = %q, want the newest %d lines ending at the last", got, TailLines)
	}
	if long := got[len(got)-2]; len(long) > LineMax+len(cutMark) || !strings.HasSuffix(long, cutMark) {
		t.Errorf("long line kept as %d bytes %q, want it cut to %d bytes and marked", len(long), long, LineMax)
	}
	if Tail(" \n\t\n") != "" {
		t.Errorf("Tail of blank lines = %q, want empty", Tail(" \n\t\n"))
	}
}

// gateRemoteLost is a remote gate's reason line for an exit of 75 on the box at host, after collect seconds.
func gateRemoteLost(host string, collect int) string {
	return "gate-remote: lost the connection to orrery@" + host + " after the command started and could not collect " +
		"the run within " + strconv.Itoa(collect) + "s; environment result, not a test failure, the run's log is " +
		"kept on the box under ~/gate/" + host + "/run.log for whoever looks at it later (exit 75)"
}

// TestSignatureReadsTheSameFailureTheSame: two runs of one failure share a signature although their numbers, hosts,
// addresses, order and repeats differ, and a long reason line whose numbers change its width is cut only after it is
// normalized.
func TestSignatureReadsTheSameFailureTheSame(t *testing.T) {
	t.Parallel()
	first := strings.Join([]string{
		"gate-remote: load 3.12 2.80 2.11 nproc 64",
		"=== RUN   TestA",
		gateRemoteLost("ip-10-0-12-123", 120),
	}, "\n")
	second := strings.Join([]string{
		"gate-remote: load 41.07 39.90 30.00 nproc 32",
		gateRemoteLost("ip-172-31-5-9", 9),
		"gate-remote: retrying in 16 s",
	}, "\n")
	if len(gateRemoteLost("ip-10-0-12-123", 120)) <= LineMax || len(gateRemoteLost("ip-172-31-5-9", 9)) <= LineMax {
		t.Fatal("the reason lines must be longer than LineMax for the case to test the cut")
	}
	cases := []struct{ name, a, b string }{
		{"a remote reason line on another box", first, second},
		{
			"goroutine dumps",
			"panic: runtime error: invalid memory address\ngoroutine 7 [running]:\nmain.f(0xc0001a2b40)\n" +
				"\t/tmp/go-build123/main.go:12 +0x1d\nFAIL\texample.test/pkg\t0.031s",
			"panic: runtime error: invalid memory address\ngoroutine 112 [running]:\nmain.f(0xc000ff0010)\n" +
				"\t/tmp/go-build998/main.go:12 +0x2f\nFAIL\texample.test/pkg\t1.204s",
		},
		{
			"shuffled and repeated packages",
			"FAIL\texample.test/a\t0.1s\nok \texample.test/b\nFAIL\texample.test/c\t2.0s",
			"ok \texample.test/b\nFAIL\texample.test/c\t0.4s\nFAIL\texample.test/a\t9.9s\nFAIL\texample.test/c\t0.4s",
		},
		{"no failure line at all", "orrery gate: no grant: pool busy", "something else entirely"},
	}
	for _, tc := range cases {
		if a, b := Signature(tc.a, 75), Signature(tc.b, 75); a != b {
			t.Errorf("%s: signatures differ:\n%q\n%q", tc.name, a, b)
		}
	}
}

// TestSignatureKeepsDifferentFailuresApart: a different reason, another failing package, and reason lines over
// failure lines keep runs apart, and a reason line counts only for the exit it names.
func TestSignatureKeepsDifferentFailuresApart(t *testing.T) {
	t.Parallel()
	cases := []struct{ name, a, b string }{
		{
			"another reason",
			gateRemoteLost("ip-10-0-12-123", 120),
			"gate-remote: the run on orrery@ip-10-0-12-123 ended without recording its exit (it was killed there); " +
				"environment result, not a test failure (exit 75)",
		},
		{"another package", "FAIL\texample.test/a\t0.1s", "FAIL\texample.test/b\t0.1s"},
		{
			"a reason line beside a failure line",
			"FAIL\texample.test/a\t0.1s",
			"FAIL\texample.test/a\t0.1s\nno slot (exit 75)",
		},
	}
	for _, tc := range cases {
		if a, b := Signature(tc.a, 75), Signature(tc.b, 75); a == b {
			t.Errorf("%s: both read %q, want them apart", tc.name, a)
		}
	}
	if got, want := Signature("FAIL\texample.test/a\nno slot (exit 75)", 1), "FAIL example.test/a"; got != want {
		t.Errorf("Signature for exit 1 = %q, want %q: a line naming exit 75 is no reason for exit 1", got, want)
	}
}
