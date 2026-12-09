package enginehost

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"

	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/telemetry"
)

// promptBytesFamily is the histogram of the bytes of each prompt orreryd sends, by role and section.
const promptBytesFamily = "orrery_prompt_bytes"

// promptBytesSeries is one series of promptBytesFamily in a scrape: its role and section labels, where a label the
// series does not carry reads as "", and its sample count and sum.
type promptBytesSeries struct {
	role, section string
	count         uint64
	sum           float64
}

// promptBytesOf returns every series of promptBytesFamily in the scrape of p.
func promptBytesOf(t *testing.T, p *telemetry.Provider) []promptBytesSeries {
	t.Helper()
	rec := httptest.NewRecorder()
	p.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/metrics", nil))
	parser := expfmt.NewTextParser(model.LegacyValidation)
	families, err := parser.TextToMetricFamilies(rec.Body)
	if err != nil {
		t.Fatalf("parse exposition: %v", err)
	}
	family, ok := families[promptBytesFamily]
	if !ok {
		return nil
	}
	if got := family.GetType(); got != dto.MetricType_HISTOGRAM {
		t.Fatalf("%s type = %v, want %v", promptBytesFamily, got, dto.MetricType_HISTOGRAM)
	}
	var out []promptBytesSeries
	for _, metric := range family.GetMetric() {
		series := promptBytesSeries{
			count: metric.GetHistogram().GetSampleCount(),
			sum:   metric.GetHistogram().GetSampleSum(),
		}
		for _, label := range metric.GetLabel() {
			switch label.GetName() {
			case "role":
				series.role = label.GetValue()
			case "section":
				series.section = label.GetValue()
			}
		}
		out = append(out, series)
	}
	return out
}

// checkPromptBytes fails t unless the scrape of p holds exactly one series of promptBytesFamily labelled role and
// section, and that series holds one prompt of bytes bytes.
func checkPromptBytes(t *testing.T, p *telemetry.Provider, role, section string, bytes int) {
	t.Helper()
	var found []promptBytesSeries
	for _, series := range promptBytesOf(t, p) {
		if series.role == role && series.section == section {
			found = append(found, series)
		}
	}
	if len(found) != 1 {
		t.Fatalf("%s{role=%q,section=%q} has %d series, want 1 (all series: %+v)",
			promptBytesFamily, role, section, len(found), promptBytesOf(t, p))
	}
	if found[0].count != 1 || found[0].sum != float64(bytes) {
		t.Fatalf("%s{role=%q,section=%q} count = %d sum = %v, want count 1 sum %d",
			promptBytesFamily, role, section, found[0].count, found[0].sum, bytes)
	}
}

// promptMetricRig is a manager whose sessions run fake claude and whose prompts are observed on a telemetry daemon,
// over a store and writer of its own. Its step agents resolve under the HOME its environ names.
type promptMetricRig struct {
	manager *Manager
	store   *store.Store
	writer  *Writer
	environ []string
}

// newPromptMetricRig returns a rig whose manager observes its prompts on d. Its manager is closed at cleanup.
func newPromptMetricRig(t *testing.T, d *telemetry.Daemon) promptMetricRig {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	s, _ := openStore(t)
	writer := NewWriter(WriterConfig{Applier: s})
	startRun(t, writer)
	home := t.TempDir()
	writeStepAgents(t, home)
	environ := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home}
	m := newHostedManager(t, Config{
		Shell:    sh,
		Claude:   fakeClaudePath(t),
		Environ:  environ,
		Writer:   writer,
		Now:      fixedClock,
		Notifier: &fakeSink{},
		Store:    s,
		Metrics:  d,
	})
	t.Cleanup(m.Close)
	return promptMetricRig{manager: m, store: s, writer: writer, environ: environ}
}

// steps returns a Steps that starts its steps on the rig's manager. It is closed at cleanup.
func (r promptMetricRig) steps(t *testing.T) *Steps {
	t.Helper()
	steps := NewSteps(StepsConfig{
		Sessions:     r.manager,
		Store:        r.store,
		Writer:       r.writer,
		Worktrees:    t.TempDir(),
		Environ:      r.environ,
		Logger:       slog.New(slog.DiscardHandler),
		GateStateDir: gateShortStateDir(t),
	})
	t.Cleanup(steps.Close)
	return steps
}

// promptMetricStepStart returns a read-only start of a repository whose prompt is prompt, under role. A role of ""
// is a step a session started.
func promptMetricStepStart(t *testing.T, role, prompt string) StepStart {
	t.Helper()
	start := stepStartReadOnly(stepGitTestRepo(t), "")
	start.Role = role
	start.Prompt = prompt
	return start
}

// TestPromptMetricStepStartObservesRoleAndLargestHeading starts a step under role planner whose prompt has two
// top-level headings. The prompt is observed under planner and Evidence, the heading that takes the most bytes.
func TestPromptMetricStepStartObservesRoleAndLargestHeading(t *testing.T) {
	t.Parallel()
	provider, daemon := newMetrics(t, fixedClock())
	steps := newPromptMetricRig(t, daemon).steps(t)
	prompt := "## Brief\nshort\n## Evidence\n" + strings.Repeat("finding\n", 200)

	if _, err := steps.Start(t.Context(), promptMetricStepStart(t, "planner", prompt)); err != nil {
		t.Fatalf("Start: %v", err)
	}
	checkPromptBytes(t, provider, "planner", "Evidence", len(prompt))
}

// TestPromptMetricSessionStartedStepHasNoRoleOrSection starts a step a session started, which has no role, with a
// prompt that has a top-level heading. The prompt is observed under an empty role and an empty section.
func TestPromptMetricSessionStartedStepHasNoRoleOrSection(t *testing.T) {
	t.Parallel()
	provider, daemon := newMetrics(t, fixedClock())
	steps := newPromptMetricRig(t, daemon).steps(t)
	prompt := "## Plan\n" + strings.Repeat("do the work\n", 50)

	if _, err := steps.Start(t.Context(), promptMetricStepStart(t, "", prompt)); err != nil {
		t.Fatalf("Start: %v", err)
	}
	checkPromptBytes(t, provider, "", "", len(prompt))
}

// TestPromptMetricEmbeddedColonLinesAddNoSection starts a step under role planner whose prompt opens with a labeled
// list, Inputs:, that takes more bytes than its only heading, Brief. The prompt is observed under the heading alone,
// not under the list's label.
func TestPromptMetricEmbeddedColonLinesAddNoSection(t *testing.T) {
	t.Parallel()
	provider, daemon := newMetrics(t, fixedClock())
	steps := newPromptMetricRig(t, daemon).steps(t)
	prompt := "Inputs:\n" + strings.Repeat("- an input line\n", 100) + "## Brief\nshort\n"

	if _, err := steps.Start(t.Context(), promptMetricStepStart(t, "planner", prompt)); err != nil {
		t.Fatalf("Start: %v", err)
	}
	checkPromptBytes(t, provider, "planner", "Brief", len(prompt))
	for _, series := range promptBytesOf(t, provider) {
		if strings.Contains(series.section, "Inputs") {
			t.Fatalf("%s has a section label %q from a line ending in a colon, want none",
				promptBytesFamily, series.section)
		}
	}
}

// TestPromptMetricHeadingDigitRunsAreFolded starts a step under role planner whose largest heading holds digit runs.
// The section label folds each run to one #.
func TestPromptMetricHeadingDigitRunsAreFolded(t *testing.T) {
	t.Parallel()
	provider, daemon := newMetrics(t, fixedClock())
	steps := newPromptMetricRig(t, daemon).steps(t)
	prompt := "## Attempt 12: review 3\n" + strings.Repeat("review line\n", 80)

	if _, err := steps.Start(t.Context(), promptMetricStepStart(t, "planner", prompt)); err != nil {
		t.Fatalf("Start: %v", err)
	}
	checkPromptBytes(t, provider, "planner", "Attempt #: review #", len(prompt))
}

// TestPromptMetricContinueObservesRoleContinue hands a step its turn end and continues it. The continuation is
// observed under role continue with an empty section.
func TestPromptMetricContinueObservesRoleContinue(t *testing.T) {
	t.Parallel()
	provider, daemon := newMetrics(t, fixedClock())
	m := newPromptMetricRig(t, daemon).manager
	obs := &stepObserver{}
	if err := m.StartStep(t.Context(), StepSession{Files: hostexec.NewLocal(),
		ID: stepA, Dir: t.TempDir(), Prompt: "hi", Agent: "reviewer", Observer: obs,
	}); err != nil {
		t.Fatalf("StartStep: %v", err)
	}
	waitReturns(t, engineOf(m), obs, 1)

	if err := m.Continue(t.Context(), stepA, StepPrompt{Text: "again"}); err != nil {
		t.Fatalf("Continue: %v", err)
	}
	checkPromptBytes(t, provider, promptRoleContinue, "", len("again"))
}

// TestPromptMetricConversationPromptObservesRoleConversation starts a conversation whose first prompt is observed
// under role conversation with an empty section.
func TestPromptMetricConversationPromptObservesRoleConversation(t *testing.T) {
	t.Parallel()
	provider, daemon := newMetrics(t, fixedClock())
	m := newPromptMetricRig(t, daemon).manager

	if _, err := m.Start(t.Context(), StartRequest{Dir: t.TempDir(), Prompt: "hi there"}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	checkPromptBytes(t, provider, promptRoleConversation, "", len("hi there"))
}

// TestPromptMetricOneShotCallObservesRoleOneshot makes one Haiku call whose input is observed under role oneshot with
// an empty section, since a one-shot call has no section.
func TestPromptMetricOneShotCallObservesRoleOneshot(t *testing.T) {
	t.Parallel()
	provider, daemon := newMetrics(t, fixedClock())
	dir := haikuDir(t)
	claude := haikuWriteFake(t, dir, haikuFake{stdout: haikuSuccessLine, status: 0})
	h := NewHaiku(HaikuConfig{Claude: claude, Environ: haikuEnviron(), Metrics: daemon})
	const input = "first line\nsecond line"

	if _, err := h.Call(t.Context(), haikuSchema, input); err != nil {
		t.Fatalf("Call: %v", err)
	}
	checkPromptBytes(t, provider, promptRoleOneshot, "", len(input))
}
