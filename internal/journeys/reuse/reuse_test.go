package reuse_test

import (
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/joshsymonds/orrery/internal/journeys/reuse"
)

const (
	suitePkg = "github.com/joshsymonds/orrery/internal/journeys/suite"
	storePkg = "github.com/joshsymonds/orrery/internal/store"
	tailPkg  = "github.com/joshsymonds/orrery/internal/tmuxconf"
	reviewed = "0123456789abcdef0123456789abcdef01234567"
	other    = "fedcba9876543210fedcba9876543210fedcba98"
	// secret stands in for a credential a test printed. No error may repeat report output.
	secret = "sk-ant-api03-SYNTHETIC-not-a-real-key"
	// longLine exceeds bufio.Scanner's default token and any small fixed line buffer.
	longLine = 4 << 20
	parent   = "TestJourneys"
)

// event is one line of go test -json, as cmd/test2json writes it.
type event struct {
	Time    string `json:"Time,omitempty"`
	Action  string `json:"Action"`
	Package string `json:"Package,omitempty"`
	Test    string `json:"Test,omitempty"`
	Output  string `json:"Output,omitempty"`
}

// report accumulates the lines go test -json appends to ORRERY_GATE_REPORT during just check.
type report struct{ lines []string }

func (r *report) emit(t *testing.T, e event) {
	t.Helper()
	e.Time = "2026-12-18T10:00:00.000000Z"
	data, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	r.lines = append(r.lines, string(data))
}

func (r *report) raw(line string) { r.lines = append(r.lines, line) }

func (r *report) reader() io.Reader { return strings.NewReader(strings.Join(r.lines, "\n") + "\n") }

// unrelated appends a passing package from the same go test ./... run whose test printed one very long line.
func (r *report) unrelated(t *testing.T, pkg string) {
	t.Helper()
	r.emit(t, event{Action: "start", Package: pkg})
	r.emit(t, event{Action: "run", Package: pkg, Test: "TestBulk"})
	r.emit(t, event{Action: "output", Package: pkg, Test: "TestBulk", Output: "=== RUN   TestBulk\n"})
	r.emit(t, event{
		Action: "output", Package: pkg, Test: "TestBulk",
		Output: "    bulk_test.go:9: " + secret + " " + strings.Repeat("x", longLine) + "\n",
	})
	r.emit(t, event{Action: "output", Package: pkg, Test: "TestBulk", Output: "--- PASS: TestBulk (0.01s)\n"})
	r.emit(t, event{Action: "pass", Package: pkg, Test: "TestBulk"})
	r.emit(t, event{Action: "output", Package: pkg, Output: "PASS\n"})
	r.emit(t, event{Action: "output", Package: pkg, Output: "ok  \t" + pkg + "\t0.1s\n"})
	r.emit(t, event{Action: "pass", Package: pkg})
}

// suite appends a run of pkg's TestJourneys as internal/journeys/suite/suite_test.go emits it: the revision and
// selection log, then one parallel subtest per selected case. An empty revision omits the log. ends maps a case, or
// TestJourneys, to the action ending it; a case defaults to pass, and an empty action leaves it unended, as when the
// test binary dies. TestJourneys passes unless a case failed or never ended.
func (r *report) suite(t *testing.T, pkg, revision string, selected []string, ends map[string]string) {
	t.Helper()
	r.emit(t, event{Action: "start", Package: pkg})
	r.emit(t, event{Action: "run", Package: pkg, Test: "TestRuntimeSelection"})
	r.emit(t, event{Action: "pass", Package: pkg, Test: "TestRuntimeSelection"})
	r.emit(t, event{Action: "run", Package: pkg, Test: parent})
	r.emit(t, event{Action: "output", Package: pkg, Test: parent, Output: "=== RUN   TestJourneys\n"})
	r.emit(t, event{Action: "pause", Package: pkg, Test: parent})
	r.emit(t, event{Action: "cont", Package: pkg, Test: parent})
	if revision != "" {
		r.emit(t, event{
			Action: "output", Package: pkg, Test: parent,
			Output: "    suite_test.go:32: revision " + revision + ", selected " + strings.Join(selected, ",") + "\n",
		})
	}
	for _, name := range selected {
		sub := parent + "/" + name
		r.emit(t, event{Action: "run", Package: pkg, Test: sub})
		r.emit(t, event{Action: "output", Package: pkg, Test: sub, Output: "=== RUN   " + sub + "\n"})
		r.emit(t, event{Action: "pause", Package: pkg, Test: sub})
	}
	end := "pass"
	for _, name := range selected {
		sub := parent + "/" + name
		r.emit(t, event{Action: "cont", Package: pkg, Test: sub})
		r.emit(t, event{
			Action: "output", Package: pkg, Test: sub,
			Output: "    suite_test.go:50: " + name +
				" 1.5s setup=200ms work=1.1s teardown=200ms prompts=512B attempts=[] checks=3\n",
		})
		action, set := ends[name]
		if !set {
			action = "pass"
		}
		switch action {
		case "":
			end = ""
			continue
		case "fail":
			if end != "" {
				end = "fail"
			}
			r.emit(t, event{
				Action: "output", Package: pkg, Test: sub,
				Output: "    suite_test.go:74: " + secret + "\n",
			})
		}
		r.emit(t, event{
			Action: "output", Package: pkg, Test: sub,
			Output: "--- " + strings.ToUpper(action) + ": " + sub + " (1.50s)\n",
		})
		r.emit(t, event{Action: action, Package: pkg, Test: sub})
	}
	if action, set := ends[parent]; set {
		end = action
	}
	if end == "" {
		r.emit(t, event{Action: "output", Package: pkg, Output: "FAIL\t" + pkg + "\t480.0s\n"})
		r.emit(t, event{Action: "fail", Package: pkg})
		return
	}
	r.emit(t, event{
		Action: "output", Package: pkg, Test: parent,
		Output: "--- " + strings.ToUpper(end) + ": TestJourneys (2.00s)\n",
	})
	r.emit(t, event{Action: end, Package: pkg, Test: parent})
	if end == "pass" {
		r.emit(t, event{Action: "output", Package: pkg, Output: "PASS\n"})
		r.emit(t, event{Action: "output", Package: pkg, Output: "ok  \t" + pkg + "\t3.0s\n"})
		r.emit(t, event{Action: "pass", Package: pkg})
		return
	}
	r.emit(t, event{Action: "output", Package: pkg, Output: "FAIL\n"})
	r.emit(t, event{Action: "output", Package: pkg, Output: "FAIL\t" + pkg + "\t3.0s\n"})
	r.emit(t, event{Action: "fail", Package: pkg})
}

func smoke() []string { return []string{"runtime-claude", "conversation-happy"} }

func TestVerifyAcceptsEachExpectedSmokeOnceAtTheReviewedRevision(t *testing.T) {
	t.Parallel()
	var r report
	r.unrelated(t, storePkg)
	r.suite(t, suitePkg, reviewed, smoke(), nil)
	r.unrelated(t, tailPkg)
	if err := reuse.Verify(r.reader(), reviewed, []string{"conversation-happy", "runtime-claude"}); err != nil {
		t.Fatalf("a passing smoke run at the reviewed revision was refused: %v", err)
	}
}

func TestVerifyRejectsUnprovenSmokeEvidence(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		build    func(*testing.T, *report)
		revision string
		expected []string
		// mention is a synthetic case name the error must give, so the failing step points at it.
		mention string
	}{
		{
			name:     "empty report",
			build:    func(t *testing.T, _ *report) { t.Helper() },
			revision: reviewed, expected: smoke(),
		},
		{
			name:     "no journeys suite in the report",
			build:    func(t *testing.T, r *report) { t.Helper(); r.unrelated(t, storePkg) },
			revision: reviewed, expected: smoke(),
		},
		{
			name:     "suite tested another revision",
			build:    func(t *testing.T, r *report) { t.Helper(); r.suite(t, suitePkg, other, smoke(), nil) },
			revision: reviewed, expected: smoke(),
		},
		{
			name:     "reviewed revision is only a prefix of the tested one",
			build:    func(t *testing.T, r *report) { t.Helper(); r.suite(t, suitePkg, reviewed, smoke(), nil) },
			revision: reviewed[:12], expected: smoke(),
		},
		{
			name:     "suite logged no revision",
			build:    func(t *testing.T, r *report) { t.Helper(); r.suite(t, suitePkg, "", smoke(), nil) },
			revision: reviewed, expected: smoke(),
		},
		{
			name: "expected case never ran",
			build: func(t *testing.T, r *report) {
				t.Helper()
				r.suite(t, suitePkg, reviewed, []string{"runtime-claude"}, nil)
			},
			revision: reviewed, expected: smoke(), mention: "conversation-happy",
		},
		{
			name: "an unexpected case ran instead",
			build: func(t *testing.T, r *report) {
				t.Helper()
				r.suite(t, suitePkg, reviewed, append(smoke(), "fleet-join"), nil)
			},
			revision: reviewed, expected: smoke(), mention: "fleet-join",
		},
		{
			name: "expected case failed",
			build: func(t *testing.T, r *report) {
				t.Helper()
				r.suite(t, suitePkg, reviewed, smoke(), map[string]string{"conversation-happy": "fail"})
			},
			revision: reviewed, expected: smoke(), mention: "conversation-happy",
		},
		{
			name: "expected case skipped",
			build: func(t *testing.T, r *report) {
				t.Helper()
				r.suite(t, suitePkg, reviewed, smoke(), map[string]string{"conversation-happy": "skip"})
			},
			revision: reviewed, expected: smoke(), mention: "conversation-happy",
		},
		{
			name: "expected case never ended",
			build: func(t *testing.T, r *report) {
				t.Helper()
				r.suite(t, suitePkg, reviewed, smoke(), map[string]string{"conversation-happy": ""})
			},
			revision: reviewed, expected: smoke(), mention: "conversation-happy",
		},
		{
			name: "suite failed around passing cases",
			build: func(t *testing.T, r *report) {
				t.Helper()
				r.suite(t, suitePkg, reviewed, smoke(), map[string]string{parent: "fail"})
			},
			revision: reviewed, expected: smoke(),
		},
		{
			name: "smoke cases ran twice",
			build: func(t *testing.T, r *report) {
				t.Helper()
				r.suite(t, suitePkg, reviewed, smoke(), nil)
				r.suite(t, suitePkg, reviewed, smoke(), nil)
			},
			revision: reviewed, expected: smoke(),
		},
		{
			name: "cases passed only in another package",
			build: func(t *testing.T, r *report) {
				t.Helper()
				r.suite(t, storePkg, reviewed, smoke(), nil)
			},
			revision: reviewed, expected: smoke(),
		},
		{
			name: "a line is not JSON",
			build: func(t *testing.T, r *report) {
				t.Helper()
				r.unrelated(t, storePkg)
				r.raw("panic: " + secret)
				r.suite(t, suitePkg, reviewed, smoke(), nil)
			},
			revision: reviewed, expected: smoke(),
		},
		{
			name: "report ends inside an event",
			build: func(t *testing.T, r *report) {
				t.Helper()
				r.suite(t, suitePkg, reviewed, smoke(), nil)
				r.raw(`{"Action":"output","Package":"` + suitePkg + `","Output":"` + secret)
			},
			revision: reviewed, expected: smoke(),
		},
		{
			name: "a line is JSON but not an event",
			build: func(t *testing.T, r *report) {
				t.Helper()
				r.raw(`["` + secret + `"]`)
				r.suite(t, suitePkg, reviewed, smoke(), nil)
			},
			revision: reviewed, expected: smoke(),
		},
		{
			name:     "no expected cases",
			build:    func(t *testing.T, r *report) { t.Helper(); r.suite(t, suitePkg, reviewed, smoke(), nil) },
			revision: reviewed, expected: []string{},
		},
		{
			name: "an expected case is repeated",
			build: func(t *testing.T, r *report) {
				t.Helper()
				r.suite(t, suitePkg, reviewed, []string{"runtime-claude"}, nil)
			},
			revision: reviewed, expected: []string{"runtime-claude", "runtime-claude"},
		},
		{
			name:     "no reviewed revision",
			build:    func(t *testing.T, r *report) { t.Helper(); r.suite(t, suitePkg, reviewed, smoke(), nil) },
			revision: "", expected: smoke(),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var r report
			tc.build(t, &r)
			err := reuse.Verify(r.reader(), tc.revision, tc.expected)
			if err == nil {
				t.Fatal("unproven smoke evidence accepted")
			}
			if strings.Contains(err.Error(), secret) {
				t.Errorf("error repeats report output: %.200s", err)
			}
			if tc.mention != "" && !strings.Contains(err.Error(), tc.mention) {
				t.Errorf("error %q does not name case %s", err, tc.mention)
			}
		})
	}
}

// A full check of a tree with uncommitted changes logs its revision as COMMIT-dirty (suite/parent_test.go). Those cases
// did not test any commit, so the refusal names the dirty revision the suite logged rather than reporting that it
// logged no revision.
func TestVerifyNamesADirtyTestedTree(t *testing.T) {
	t.Parallel()
	for _, tested := range []string{reviewed + "-dirty", other + "-dirty"} {
		t.Run(tested, func(t *testing.T) {
			t.Parallel()
			var r report
			r.suite(t, suitePkg, tested, smoke(), nil)
			err := reuse.Verify(r.reader(), reviewed, smoke())
			if err == nil {
				t.Fatal("smoke cases run on a dirty tree were accepted for the reviewed commit")
			}
			if !strings.Contains(err.Error(), tested) {
				t.Errorf("error %q does not name the dirty tested revision %s", err, tested)
			}
			if strings.Contains(err.Error(), "0 times") {
				t.Errorf("error %q says no revision was logged when a dirty one was", err)
			}
		})
	}
}

func TestVerifyReturnsTheReadError(t *testing.T) {
	t.Parallel()
	var r report
	r.suite(t, suitePkg, reviewed, smoke(), nil)
	cut := errors.New("report cut off")
	err := reuse.Verify(io.MultiReader(r.reader(), iotest.ErrReader(cut)), reviewed, smoke())
	if !errors.Is(err, cut) {
		t.Fatalf("a report that could not be read to its end gave %v, want the read error", err)
	}
}
