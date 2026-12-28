package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/protocol"
)

// A repository name can look exactly like a linked worktree. Check what the
// page gets back and where the holder on B actually receives the prompt.
func TestRemoteScheduleCheckout(t *testing.T) {
	t.Parallel()
	f := newRestartFixture(t)
	ctx := t.Context()
	main := filepath.Join(f.dir, "app")
	checkout := main + ".worktrees/demo"
	git := &hostexec.Local{Environ: f.env.environ}
	for _, dir := range []string{main, checkout} {
		if _, err := git.Git(ctx, hostexec.GitCall{Dir: f.dir, Args: []string{"init", "-q", dir}}); err != nil {
			t.Fatal(err)
		}
	}

	socket := protocol.SessionSocketPath(filepath.Join(f.root, "orreryd.sock"))
	client := orreryv1connect.NewSchedulesClient(cronWiringHTTP(t, socket), "http://orrery")
	const prompt = "Inspect the independent checkout"
	req := connect.NewRequest(&v1.SchedulesCreateRequest{
		Project: &v1.ScheduleProject{Host: routingHostB, Dir: checkout},
		Title:   "Inspect demo", Prompt: prompt, Timing: &v1.ScheduleTiming{After: "1d"},
	})
	req.Header().Set(protocol.HeaderPage, "1")
	made, err := client.Create(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	id := made.Msg.Schedule.Id
	got, err := client.Get(ctx, connect.NewRequest(&v1.SchedulesGetRequest{Id: id}))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []*v1.Schedule{made.Msg.Schedule, got.Msg.Schedule} {
		if s.Project.Host != routingHostB || s.Project.Dir != checkout || s.Effective.Host != routingHostB || s.Effective.Dir != checkout {
			t.Errorf("project %v, runs in %v, want %s on %s", s.Project, s.Effective, checkout, routingHostB)
		}
	}
	listed, err := client.List(ctx, connect.NewRequest(&v1.SchedulesListRequest{Project: &v1.ScheduleProject{Host: routingHostB, Dir: main}}))
	if err != nil || len(listed.Msg.Schedules) != 0 {
		t.Errorf("other repository sees demo: %v, %v", listed, err)
	}
	started, err := client.RunNow(ctx, connect.NewRequest(&v1.SchedulesRunNowRequest{Id: id}))
	if err != nil {
		t.Fatal(err)
	}
	run := started.Msg.Run.Session
	f.awaitDone(t, run)
	row, err := f.store.EngineSession(ctx, run)
	if err != nil {
		t.Fatal(err)
	}
	log, err := os.ReadFile(filepath.Join(row.Dir, "fakeclaude.stdin"))
	if err != nil || bytes.Count(log, []byte(prompt)) != 1 || row.Host != routingHostB || row.Dir != checkout || f.launches(run) != 1 {
		t.Errorf("run %s launched %d times on B, stored %s:%s, prompt occurrences %d, err %v", run, f.launches(run), row.Host, row.Dir, bytes.Count(log, []byte(prompt)), err)
	}
}
