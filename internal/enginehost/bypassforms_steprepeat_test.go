package enginehost

import (
	"fmt"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// requireBypassFormsGone fails the test when text names a form the step-repeat and cron texts named before the tool
// table: the step check command or a cron command. It also fails the test when text does not name each of tools both
// by its name and as `orrery tool` with that name.
func requireBypassFormsGone(t *testing.T, text string, tools ...string) {
	t.Helper()
	removed := []string{"orrery step check", "orrery cron list", "orrery cron delete"}
	for _, form := range removed {
		if strings.Contains(text, form) {
			t.Errorf("text %q names the removed form %q", text, form)
		}
	}
	for _, tool := range tools {
		if !strings.Contains(text, tool) {
			t.Errorf("text %q does not name the tool %q", text, tool)
		}
		if want := "`orrery tool " + tool + "`"; !strings.Contains(text, want) {
			t.Errorf("text %q does not name %q", text, want)
		}
	}
}

// TestBypassFormsGoneStepRepeatSendBackNamesStepCheck renders the send-back of a failed round whose check kept its
// output in a log, with invented data, and checks that it names step_check with its JSON arguments and no removed form.
func TestBypassFormsGoneStepRepeatSendBackNamesStepCheck(t *testing.T) {
	t.Parallel()
	const stepID, check, logPath = "synthetic-step", "synthetic-check", "/synthetic/logs/round-1.log"
	r := &stepRun{stepRunConfig: stepRunConfig{id: stepID}}
	logged := []store.StepCheck{{Round: 1, Name: check, Log: logPath}}
	text := r.sendBackText([]string{"synthetic failure line"}, false, "", logged)

	requireBypassFormsGone(t, text, "step_check")
	wantArgs := fmt.Sprintf(`{"id":%q,"check":%q,"round":1}`, stepID, check)
	if !strings.Contains(text, wantArgs) {
		t.Errorf("text %q does not name the arguments %s", text, wantArgs)
	}
	if !strings.Contains(text, `"before":N`) {
		t.Errorf("text %q does not name the before argument", text)
	}
}

// TestBypassFormsGoneCronCreateAnswerNamesTools renders the answer to a scheduled job with invented data, and checks
// that it names cron_delete with its JSON argument and no removed form.
func TestBypassFormsGoneCronCreateAnswerNamesTools(t *testing.T) {
	t.Parallel()
	job := store.CronJob{
		ID: "cron-synthetic", Session: cronTestSession, Cron: "*/5 * * * *", Prompt: "synthetic prompt",
		Created: cronTestNow(),
	}
	text := scheduledAnswer(job, cronTestZone())

	requireBypassFormsGone(t, text, "cron_delete")
	if want := `{"id":"cron-synthetic"}`; !strings.Contains(text, want) {
		t.Errorf("text %q does not name the arguments %s", text, want)
	}
}

// TestBypassFormsGoneCronRefusalNamesTools renders the refusal to a cancel of an unknown job, and checks that it names
// cron_list and no removed form.
func TestBypassFormsGoneCronRefusalNamesTools(t *testing.T) {
	t.Parallel()
	st, _ := openStore(t)
	answers := NewCronAnswers(CronAnswersConfig{Store: st, Now: cronTestNow})
	text := cronCall(t, answers, "CronDelete", "toolu_synthetic", `{"id":"cron-synthetic"}`)
	if !strings.HasPrefix(text, cronRefusalPrefix) {
		t.Fatalf("answer %q, want a refusal", text)
	}

	requireBypassFormsGone(t, text, "cron_list")
}
