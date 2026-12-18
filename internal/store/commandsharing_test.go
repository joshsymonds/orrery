package store

import (
	"testing"
	"time"
)

func TestCommandSharingLifecycle(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := openSyncStore(t)
	run := queuedCommandRun()
	run.Notify = true
	run.Action = "verified"
	submit := func(caller string) CommandReservation {
		t.Helper()
		run.Caller = caller
		r, err := st.ReserveCommand(ctx, run)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	a := submit("first")
	b := submit("second")
	if !a.Launch || b.Launch || a.Physical != b.Physical || a.ID == b.ID {
		t.Fatal(a, b)
	}
	at := run.Created.Add(time.Second)
	if stop, err := st.DetachCommand(ctx, a.ID, "left", at); err != nil || stop.Stop != 0 {
		t.Fatal(stop, err)
	}
	if err := st.AdmitCommand(ctx, b.Physical); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordCommandLaunch(ctx, b.Physical, "home", "grant", "holder", at); err != nil {
		t.Fatal(err)
	}
	if stop, err := st.DetachCommand(ctx, b.ID, "left", at); err != nil || stop.Stop != 0 {
		t.Fatal(stop, err)
	}
	c := submit("third")
	if c.Physical != a.Physical || c.Launch {
		t.Fatal(c)
	}
	if open, err := st.OpenStepCommands(
		ctx,
		"third",
	); err != nil || len(open) != 1 || open[0].Machine != "home" ||
		open[0].Producer != a.Physical {
		t.Fatal(open, err)
	}
	if err := st.RecordCommandEnd(
		ctx,
		a.Physical,
		CommandEnd{State: "exited", Exit: 3, Stdout: []byte("out"), Ended: at},
	); err != nil {
		t.Fatal(err)
	}
	for _, r := range []CommandReservation{a, b, c} {
		got, err := st.CommandRunByID(ctx, r.ID)
		if err != nil || got.State != CommandEnded {
			t.Fatal(got, err)
		}
		if r == c {
			if string(got.End.Stdout) != "out" || got.End.Exit != 3 {
				t.Fatal(got)
			}
		} else if got.End.State != "stopped" || len(got.End.Stdout) > 0 {
			t.Fatal(got)
		}
		work, err := st.OpenWork(ctx, got.Caller)
		if err != nil || len(work) != 1 || work[0].Ended.IsZero() {
			t.Fatal(work, err)
		}
	}
	d := submit("fourth")
	if !d.Launch || d.Physical == a.Physical {
		t.Fatal(d)
	}
	if stop, err := st.DetachCommand(ctx, d.ID, "left", at); err != nil || stop.Stop != d.Physical {
		t.Fatal(stop, err)
	}
	if err := st.AdmitCommand(ctx, d.Physical); err == nil {
		t.Fatal("fenced command admitted")
	}
	e := submit("fifth")
	if !e.Launch || e.Physical == d.Physical {
		t.Fatal(e)
	}
}

func TestCommandSharedStopOutput(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := openSyncStore(t)
	run := queuedCommandRun()
	run.Action = "verified"
	sub, err := st.ReserveCommand(ctx, run)
	if err != nil {
		t.Fatal(err)
	}
	end := CommandEnd{State: "stopped", Exit: -1, Stderr: []byte("partial"), Ended: run.Created}
	if err := st.RecordCommandEnd(ctx, sub.Physical, end); err != nil {
		t.Fatal(err)
	}
	got, err := st.CommandRunByID(ctx, sub.ID)
	if err != nil || string(got.End.Stderr) != "partial" {
		t.Fatal(got, err)
	}
	if err := st.RecordCommandEnd(ctx, sub.Physical, CommandEnd{State: "exited", Ended: run.Created}); err == nil {
		t.Fatal("late exit replaced stopped output")
	}
	if err := st.RecordCommandLaunch(ctx, sub.Physical, "home", "grant", "holder", run.Created); err == nil {
		t.Fatal("terminal work relaunched")
	}
}

func TestCommandSharingDemand(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := openSyncStore(t)
	run := queuedCommandRun()
	run.Action = "verified"
	a, err := st.ReserveCommand(ctx, run)
	if err != nil {
		t.Fatal(err)
	}
	run.Created = run.Created.Add(time.Minute)
	b, err := st.ReserveCommand(ctx, run)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DetachCommand(ctx, a.ID, "done", run.Created); err != nil {
		t.Fatal(err)
	}
	demands, err := st.CommandDemands(ctx, []int64{b.Physical, a.ID})
	d := demands[b.Physical]
	if err != nil || len(demands) != 1 || d.Subscribers != 1 || d.Since.UnixMilli() != run.Created.UnixMilli() {
		t.Fatal(demands, err)
	}
}
