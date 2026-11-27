package failtext

import (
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
	if got, want := Normalize("load 3.12 on i-0abc1234def"), "load # on i-#"; got != want {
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
