package failtext

import (
	"slices"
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

// TestNormalizeKeepingExits: the exits a text states are kept, so two exits are two texts, while every other word
// that holds a digit is masked as Normalize masks it.
func TestNormalizeKeepingExits(t *testing.T) {
	t.Parallel()
	cases := []struct{ text, want string }{
		{"gate exited 137 after 12s", "gate exited 137 after #"},
		{"  gate  exited -1 ", "gate exited -1"},
		{"lost orrery@ip-10-0-12-123 (exit 75) at /tmp/x1/y", "lost # (exit 75) at #"},
		{"exited 1; exit 2 on box-3", "exited 1; exit 2 on #"},
		{"exit137 and exited 1s", "# and exited #"},
	}
	for _, tc := range cases {
		if got := NormalizeKeepingExits(tc.text); got != tc.want {
			t.Errorf("NormalizeKeepingExits(%q) = %q, want %q", tc.text, got, tc.want)
		}
	}
	if NormalizeKeepingExits("gate exited 1") == NormalizeKeepingExits("gate exited 137") {
		t.Error("two exits normalize alike, want them apart")
	}
}

// TestFailureLines: the failure lines of a text are those keylines.Failure finds, with terminal escapes taken out, a
// carriage return ending a line, each trimmed and nothing masked, in the order they came.
func TestFailureLines(t *testing.T) {
	t.Parallel()
	text := "ok  \texample.test/a\t0.1s\n\x1b[31m--- FAIL: TestB (0.20s)\x1b[0m\n" +
		"progress 10%\r    b_test.go:7: got 1\nFAIL\texample.test/b\t0.3s\n--- FAIL: TestB (0.20s)\n"
	want := []string{
		"--- FAIL: TestB (0.20s)", "b_test.go:7: got 1", "FAIL\texample.test/b\t0.3s", "--- FAIL: TestB (0.20s)",
	}
	if got := FailureLines(text); !slices.Equal(got, want) {
		t.Errorf("FailureLines = %q, want %q", got, want)
	}
	if got := FailureLines("ok\nall good\n"); got != nil {
		t.Errorf("FailureLines of a text with no failure line = %q, want none", got)
	}
}

// TestFailureSet: the failure lines of two runs of one failure, printed in another order, with repeats and other
// numbers, read as one set, sorted and each once, with the names they give; another failing test reads apart, and so
// do names that differ only in their digits; a long line is cut only once it is normalized.
func TestFailureSet(t *testing.T) {
	t.Parallel()
	first := "--- FAIL: TestOne (0.01s)\n    one_test.go:12: got 3, want 4\n--- FAIL: TestTwo (1.50s)\n" +
		"FAIL\texample.test/b\t2.345s\nok  \texample.test/a\t0.12s\n"
	second := "--- FAIL: TestTwo (1.71s)\nok  \texample.test/a\t0.15s\n--- FAIL: TestOne (0.02s)\n" +
		"    one_test.go:12: got 3, want 4\nFAIL\texample.test/b\t2.9s\n--- FAIL: TestTwo (1.71s)\n"
	want := []string{
		"--- FAIL: TestOne (#)", "--- FAIL: TestTwo (#)", "FAIL example.test/b #",
		NamePrefix + "TestOne", NamePrefix + "TestTwo", NamePrefix + "example.test/b", "one_test.go:#: got #, want #",
	}
	if got := FailureSet(first); !slices.Equal(got, want) {
		t.Errorf("FailureSet = %q, want %q", got, want)
	}
	if a, b := FailureSet(first), FailureSet(second); !slices.Equal(a, b) {
		t.Errorf("two runs of one failure read %q and %q, want one set", a, b)
	}
	if a, b := FailureSet(first), FailureSet(strings.ReplaceAll(first, "TestTwo", "TestThree")); slices.Equal(a, b) {
		t.Errorf("another failing test reads %q as the first did, want it apart", b)
	}
	for _, pair := range [][2]string{
		{"--- FAIL: TestParse2 (0.01s)", "--- FAIL: TestParse3 (0.01s)"},
		{"--- FAIL: TestParse/case_2 (0.01s)", "--- FAIL: TestParse/case_3 (0.01s)"},
		{"migrations/00144_x.sql:1:1: syntax error", "migrations/00155_y.sql:1:1: syntax error"},
	} {
		if a, b := FailureSet(pair[0]), FailureSet(pair[1]); slices.Equal(a, b) {
			t.Errorf("failures that name %q and %q read as one set %q, want the names with digits apart", pair[0],
				pair[1], a)
		}
	}
	long := func(n int) string {
		return "--- FAIL: TestLong (" + strconv.Itoa(n) + "s) " + strings.Repeat("x", LineMax)
	}
	if a, b := FailureSet(long(1)), FailureSet(long(123456)); !slices.Equal(a, b) {
		t.Errorf("a long line whose number changes its width reads %q and %q, want one set", a, b)
	}
}

// TestFailingNames: the tests, packages, files and Gradle tasks the failure lines name, sorted and each once, with
// nothing masked in a relative name; a failure message and a line that is no failure line name nothing; an absolute
// path has the directories a run makes for itself masked, so one failure under two runs' directories reads the same.
func TestFailingNames(t *testing.T) {
	t.Parallel()
	text := strings.Join([]string{
		"=== RUN   TestParse/case_2",
		"    --- FAIL:   TestParse/case_2 (0.01s)",
		"        x_test.go:12: got 3, want 4",
		"FAIL\texample.com/x/v2\t0.4s",
		"pkg/a.go:3:7: undefined: y",
		"> Task :app:test FAILED",
		"Execution failed for task ':app:test'.",
		"--- FAIL: TestParse/case_2 (0.02s)",
		"ok  \texample.com/x/other\t0.1s",
	}, "\n")
	want := []string{":app:test", "TestParse/case_2", "example.com/x/v2", "pkg/a.go"}
	if got := FailingNames(text); !slices.Equal(got, want) {
		t.Errorf("FailingNames = %q, want %q", got, want)
	}
	if got := FailingNames("ok\n    x_test.go:12: got 3"); got != nil {
		t.Errorf("FailingNames of lines that name nothing = %q, want none", got)
	}
	remote := func(run string) string {
		return "/home/ubuntu/gate/ip-10-0-1-2/" + run + "/internal/a/b.go:3:7: undefined: y\n" +
			"/tmp/go-build" + run + "/c.go:1:1: bad"
	}
	first, again := FailingNames(remote("run-17")), FailingNames(remote("run-9a3f"))
	if want := []string{"#", "/home/ubuntu/gate/#/#/internal/a/b.go"}; !slices.Equal(first, want) {
		t.Errorf("FailingNames of absolute paths = %q, want %q: a run's own directories masked", first, want)
	}
	if !slices.Equal(first, again) {
		t.Errorf("one failure under two runs' directories names %q and %q, want one set", first, again)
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
	if got, want := Signature("FAIL\texample.test/a\nno slot (exit 75)", 1),
		"FAIL example.test/a\n"+NamePrefix+"example.test/a"; got != want {
		t.Errorf("Signature for exit 1 = %q, want %q: a line naming exit 75 is no reason for exit 1", got, want)
	}
}
