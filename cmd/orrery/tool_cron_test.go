package main

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// toolCronEnv is the environment of a session orrery started, the session the cron jobs of these tests belong to.
func toolCronEnv() func(string) string {
	return envFrom(map[string]string{protocol.EnvSession: cronStoreSession})
}

// TestToolCronListListsTheSessionsJobs stores two jobs of the session and one of session-9, runs
// `orrery tool cron_list`, and checks that it exits 0 and names the session's two ids and not session-9's.
func TestToolCronListListsTheSessionsJobs(t *testing.T) {
	t.Parallel()
	st := openCronStore(t)
	socket := serveCronAnswers(t, st)
	first := cronMCPToolsJob("cron-00000001", cronStoreSession)
	second := cronMCPToolsJob("cron-00000002", cronStoreSession)
	other := cronMCPToolsJob("cron-00000003", "session-9")
	for _, job := range []store.CronJob{first, second, other} {
		cronMCPToolsStore(t, st, job)
	}

	got := runToolCommand(t, toolCronEnv(), socket, "", "cron_list")
	if got.code != exitOK || got.stderr != "" {
		t.Fatalf("orrery tool cron_list = exit %d stderr %q, want exit %d and no stderr", got.code, got.stderr, exitOK)
	}
	for _, job := range []store.CronJob{first, second} {
		if !strings.Contains(got.stdout, job.ID) {
			t.Errorf("stdout %q does not list job %s", got.stdout, job.ID)
		}
	}
	if strings.Contains(got.stdout, other.ID) {
		t.Errorf("stdout %q lists job %s of another session", got.stdout, other.ID)
	}
}

// TestToolCronDeleteCancelsTheSessionsJob stores two jobs of the session, runs `orrery tool cron_delete` on one of
// them, and checks that it exits 0 and says the job was canceled, and that the next cron_list lacks that id and still
// lists the other.
func TestToolCronDeleteCancelsTheSessionsJob(t *testing.T) {
	t.Parallel()
	st := openCronStore(t)
	socket := serveCronAnswers(t, st)
	canceled := cronMCPToolsJob("cron-00000001", cronStoreSession)
	kept := cronMCPToolsJob("cron-00000002", cronStoreSession)
	cronMCPToolsStore(t, st, canceled)
	cronMCPToolsStore(t, st, kept)

	got := runToolCommand(t, toolCronEnv(), socket, `{"id":"`+canceled.ID+`"}`, "cron_delete")
	if got.code != exitOK || got.stderr != "" {
		t.Fatalf("orrery tool cron_delete = exit %d stderr %q, want exit %d and no stderr",
			got.code, got.stderr, exitOK)
	}
	if want := "orrery canceled job " + canceled.ID; !strings.Contains(got.stdout, want) {
		t.Fatalf("stdout = %q, want it to say %q", got.stdout, want)
	}

	relisted := runToolCommand(t, toolCronEnv(), socket, "", "cron_list")
	if relisted.code != exitOK {
		t.Fatalf("orrery tool cron_list exit = %d, want %d; stderr %q", relisted.code, exitOK, relisted.stderr)
	}
	if strings.Contains(relisted.stdout, canceled.ID) {
		t.Errorf("cron_list %q still lists canceled job %s", relisted.stdout, canceled.ID)
	}
	if !strings.Contains(relisted.stdout, kept.ID) {
		t.Errorf("cron_list %q does not list job %s", relisted.stdout, kept.ID)
	}
}

// TestToolCronDeleteRefusesAnotherSessionsJob makes `orrery tool cron_delete` delete a job that session-9 stores. It
// checks that the command exits 1 with a refusal on stderr that names the id, and that the job is still stored.
func TestToolCronDeleteRefusesAnotherSessionsJob(t *testing.T) {
	t.Parallel()
	st := openCronStore(t)
	socket := serveCronAnswers(t, st)
	other := cronMCPToolsJob("cron-00000001", "session-9")
	cronMCPToolsStore(t, st, other)

	got := runToolCommand(t, toolCronEnv(), socket, `{"id":"`+other.ID+`"}`, "cron_delete")
	if got.code != exitFailure || got.stdout != "" {
		t.Fatalf("orrery tool cron_delete = exit %d stdout %q, want exit %d and no stdout",
			got.code, got.stdout, exitFailure)
	}
	if !strings.HasPrefix(got.stderr, "orrery refused this call") || !strings.Contains(got.stderr, other.ID) {
		t.Fatalf("stderr = %q, want a refusal that names job %s", got.stderr, other.ID)
	}
	if jobs := cronStoreJobs(t, st, "session-9"); len(jobs) != 1 || jobs[0].ID != other.ID {
		t.Fatalf("session-9 has %d jobs after the refused delete, want job %s", len(jobs), other.ID)
	}
}

// TestToolCronDeleteRefusesAnUnknownJob makes `orrery tool cron_delete` delete an id that no session stores. It checks
// that the command exits 1 with a refusal on stderr that names the id.
func TestToolCronDeleteRefusesAnUnknownJob(t *testing.T) {
	t.Parallel()
	st := openCronStore(t)
	socket := serveCronAnswers(t, st)
	const id = "cron-00000000"

	got := runToolCommand(t, toolCronEnv(), socket, `{"id":"`+id+`"}`, "cron_delete")
	if got.code != exitFailure || got.stdout != "" {
		t.Fatalf("orrery tool cron_delete = exit %d stdout %q, want exit %d and no stdout",
			got.code, got.stdout, exitFailure)
	}
	if !strings.HasPrefix(got.stderr, "orrery refused this call") || !strings.Contains(got.stderr, id) {
		t.Fatalf("stderr = %q, want a refusal that names job %s", got.stderr, id)
	}
}
