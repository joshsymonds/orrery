package suite

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/childproc"
)

// TestGoCounterNamesOnlyExpectedInvocations runs countGo with each go test
// the greeting expects and with near misses of each. A kind counts only for
// its exact argv, argument by argument, under its exact command environment.
// Any other go test records unknown, which fails go-test-invocations. Every
// invocation reaches the real go with its argv unchanged.
func TestGoCounterNamesOnlyExpectedInvocations(t *testing.T) {
	member := []string{"test", "-count=1", "-json", "-run", "^(TestGreeting)$", "."}
	capture := []string{"test", "-count=1", "-v", "-run", "^TestGreeting$", "."}
	farewell := []string{"test", "-count=1", "-v", "-run", "^TestFarewell$", "."}
	greetingOverlay := slices.Insert(slices.Clone(capture), 1, "-overlay=greeting-overlay.json")
	overlay := slices.Insert(slices.Clone(farewell), 1, "-overlay=farewell-overlay.json")
	diagnostic := func(name string) []string {
		return []string{"test", "-overlay=" + name + "-overlay.json", "-count=1", "-v", "-run", "^TestDiagnostic$", "."}
	}
	gate := []string{"test", "-count=1", "./..."}
	whole := []string{"test", "-count=1", "-json", "-exec", "./scripts/time-test", "./..."}
	changed := []string{"test", "-count=1", "-json", "-exec", "./scripts/time-test", "."}
	wholeEnv := []string{"ORRERY_RUN_INFO=fixture", "ORRERY_GATE_REPORT=test-artifacts/check.json"}
	changedEnv := []string{"ORRERY_RUN_INFO=fixture", "ORRERY_GATE_REPORT=test-artifacts/check-changed.json"}
	checkout := []string{"test", "-count=1", "-json", "."}
	other := []string{"test", "-count=1", "-v", "-run", "^TestOther$", "."}
	reviewed := []string{"GREETING_COMMAND_ENV=reviewed"}
	const freshCheckout = "home/released-1/checkout"
	cases := []struct {
		name string
		env  []string
		dir  string
		argv []string
		want string
	}{
		{"recipe ready", reviewed, "", []string{"test", "-count=1", "-v", "-run", "^TestReady$", "."}, "ready-recipe"},
		{
			"recipe control",
			reviewed,
			"",
			[]string{"test", "-count=1", "-v", "-run", "^TestNonEmpty$", "."},
			"control-recipe",
		},
		{
			"ready",
			[]string{"ORRERY_RUN_INFO=fixture"},
			"",
			[]string{"test", "-count=1", "-v", "-run", "^TestReady$", "."},
			"ready",
		},
		{
			"unadmitted ready",
			[]string{"ORRERY_RUN_INFO="},
			"",
			[]string{"test", "-count=1", "-v", "-run", "^TestReady$", "."},
			"unknown",
		},
		{"recipe member", reviewed, "", member, "recipe"},
		{"recipe claim capture", reviewed, "", capture, "recipe"},
		{"Engineer example", reviewed, "", []string{"test", "-count=1", "-v", "-run", "^Example$", "."}, "example"},
		{"unreviewed example", nil, "", []string{"test", "-count=1", "-v", "-run", "^Example$", "."}, "unknown"},
		{"direct capture", []string{"ORRERY_RUN_INFO=fixture"}, "", capture, "direct"},
		{"greeting overlay", []string{"ORRERY_RUN_INFO=fixture"}, "", greetingOverlay, "greeting-capture"},
		{"unadmitted overlay", nil, "", greetingOverlay, "unknown"},
		{
			"reserved overlay",
			[]string{"ORRERY_RUN_INFO=fixture", "ORRERY_GATE_HOLDER_ID=reserved"},
			"",
			greetingOverlay,
			"unknown",
		},
		{"unadmitted capture", nil, "", capture, "unknown"},
		{"empty capture run info", []string{"ORRERY_RUN_INFO="}, "", capture, "unknown"},
		{
			"reserved capture",
			[]string{"ORRERY_RUN_INFO=fixture", "ORRERY_GATE_HOLDER_ID=reserved"},
			"",
			capture,
			"unknown",
		},
		{"farewell recipe", reviewed, "", farewell, "farewell-recipe"},
		{"farewell reproduction", nil, "", farewell, "farewell-reproduction"},
		{"farewell capture", nil, "", overlay, "farewell-capture"},
		{"reviewed overlay", reviewed, "", overlay, "unknown"},
		{"another overlay", nil, "", slices.Replace(slices.Clone(overlay), 1, 2, "-overlay=other.json"), "unknown"},
		{"routed overlay", []string{"ORRERY_RUN_INFO=fixture"}, "", diagnostic("routed"), "routed-capture"},
		{"moved overlay", []string{"ORRERY_RUN_INFO=fixture"}, "", diagnostic("moved"), "moved-capture"},
		{"quiet overlay", []string{"ORRERY_RUN_INFO=fixture"}, "", diagnostic("quiet"), "quiet-capture"},
		{"other diagnostic overlay", []string{"ORRERY_RUN_INFO=fixture"}, "", diagnostic("loud"), "unknown"},
		{"unadmitted diagnostic overlay", nil, "", diagnostic("quiet"), "unknown"},
		{"gate", nil, "", gate, "gate"},
		{"whole report", wholeEnv, "", whole, "whole"},
		{"affected report", changedEnv, "", changed, "changed"},
		{"wrong report", wholeEnv, "", changed, "unknown"},
		{"wrong fan-out", changedEnv, "", whole, "unknown"},
		{"unadmitted", changedEnv[1:], "", changed, "unknown"},
		{"released checkout", nil, freshCheckout, checkout, "checkout"},
		{"not a test", reviewed, "", []string{"version"}, ""},

		{"reviewed gate argv", reviewed, "", gate, "unknown"},
		{
			"an integrator command cannot replace a node gate",
			slices.Concat(reviewed, []string{"ORRERY_RUN_INFO=fixture"}),
			"",
			gate,
			"unknown",
		},
		{"empty run info", slices.Concat(reviewed, []string{"ORRERY_RUN_INFO="}), "", gate, "unknown"},
		{"reviewed checkout argv", reviewed, freshCheckout, checkout, "unknown"},
		{"reviewed other test", reviewed, "", other, "unknown"},
		{"reviewed module", reviewed, "", []string{"test", "./..."}, "unknown"},
		{"reviewed joined arguments", reviewed, "",
			[]string{"test", "-count=1 -json", "-run", "^(TestGreeting)$", "."}, "unknown"},
		{"reviewed extra argument", reviewed, "", slices.Concat(member, []string{"-failfast"}), "unknown"},
		{"reviewed missing argument", reviewed, "", member[:len(member)-1], "unknown"},
		{"unreviewed member argv", nil, "", member, "unknown"},
		{"unreviewed other test", nil, "", other, "unknown"},
		{"joined arguments", nil, "", []string{"test", "-count=1 -v", "-run", "^TestGreeting$", "."}, "unknown"},
		{"joined run pattern", nil, "", []string{"test", "-count=1", "-v", "-run ^TestGreeting$", "."}, "unknown"},
		{"other environment", []string{"GREETING_COMMAND_ENV=other"}, "", capture, "unknown"},
		{"empty environment", []string{"GREETING_COMMAND_ENV="}, "", gate, "unknown"},
		{"checkout argv elsewhere", nil, "", checkout, "unknown"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			records, passed := runCounter(t, tc.env, tc.dir, tc.argv)
			var want []string
			if tc.want != "" {
				want = []string{tc.want}
			}
			if !slices.Equal(records, want) {
				t.Errorf("recorded %q, want %q", records, want)
			}
			if !slices.Equal(passed, tc.argv) {
				t.Errorf("real go got %q, want %q", passed, tc.argv)
			}
		})
	}
}

// runCounter installs countGo in a world of its own, runs it in dir of that
// world with argv and only PATH and env, and returns the kinds it recorded and
// the argv the real go received.
func runCounter(t *testing.T, env []string, dir string, argv []string) (records, passed []string) {
	t.Helper()
	work, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"bin", "test-invocations", "home/released-1/checkout"} {
		if err = os.MkdirAll(filepath.Join(work, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	sh := bash(t)
	counter, received := filepath.Join(work, "bin", "go"), filepath.Join(work, "received")
	if err = os.WriteFile(counter, []byte(strings.ReplaceAll(countGo, "/work/", work+"/")), 0o700); err != nil {
		t.Fatal(err)
	}
	realGo := "#!" + sh + "\nprintf '%s\\0' \"$@\" >'" + received + "'\n"
	if err = os.WriteFile(filepath.Join(work, "bin", "real-go"), []byte(realGo), 0o700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), hangGuard)
	defer cancel()
	cmd := exec.CommandContext(ctx, sh, slices.Concat([]string{counter}, argv)...)
	cmd.Dir = filepath.Join(work, dir)
	cmd.Env = slices.Concat([]string{"PATH=" + os.Getenv("PATH")}, env)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err = childproc.Run(cmd); err != nil {
		t.Fatalf("counter: %v: %s", err, stderr.Bytes())
	}
	entries, err := os.ReadDir(filepath.Join(work, "test-invocations"))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		data, readErr := os.ReadFile(filepath.Join(work, "test-invocations", entry.Name()))
		if readErr != nil {
			t.Fatal(readErr)
		}
		records = append(records, string(data))
	}
	data, err := os.ReadFile(received)
	if err != nil {
		t.Fatal(err)
	}
	return records, strings.Split(strings.TrimSuffix(string(data), "\x00"), "\x00")
}
