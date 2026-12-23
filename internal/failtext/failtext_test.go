package failtext

import "testing"

// TestNormalizeReadsTheSameFailureTheSame: two runs of one failure, whose text differs only in timings, load figures,
// ids, hashes and scratch paths, normalize to the same text, and white space is collapsed.
func TestNormalizeReadsTheSameFailureTheSame(t *testing.T) {
	t.Parallel()
	cases := []struct{ name, a, b string }{
		{"a test's duration", "--- FAIL: TestRace (0.03s)", "--- FAIL: TestRace (12.40s)"},
		{"a wait", "no slot after 12s", "no slot after 1m2.5s"},
		{
			"a runner load line",
			"runner: load 3.12 2.80 2.11 nproc 64",
			"runner: load 41.07 39.90 30.00 nproc 32",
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
		{"another cause", "runner: box-1 went away", "runner: no slot on box-1"},
		{"a short word", "added a bad face", "added a cafe"},
		{"another file at a position", "a.go:12:3: undefined: x", "b.go:12:3: undefined: x"},
		{"another subtest's parent", "--- FAIL: TestParse/case_2 (0.01s)", "--- FAIL: TestPrint/case_2 (0.01s)"},
		{"another module path", "FAIL\texample.com/a/v2\t0.1s", "FAIL\texample.com/b/v2\t0.1s"},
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
	if got, want := Normalize("  one_test.go:12: got 3, want 4 in example.com/x/v2 at 10:00:01"),
		"one_test.go:#: got #, want # in example.com/x/# at #:#:#"; got != want {
		t.Errorf(
			"Normalize = %q, want %q: a colon and a slash end a word, so the words beside a number stay",
			got,
			want,
		)
	}
}
