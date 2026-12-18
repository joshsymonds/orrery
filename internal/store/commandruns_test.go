package store

import (
	"errors"
	"reflect"
	"testing"
	"time"
)

// queuedCommandRun returns a command run queued in the orrery repository from caller's directory, asked of host, with
// every field a queued run has set. Its argv is bash's, so its JSON form has quotes and a pipe to keep.
func queuedCommandRun() CommandRun {
	return CommandRun{
		Caller: "caller-a", Host: "host-1", Dir: "/work/orrery", Repository: "orrery",
		Argv:  []string{"bash", "-c", "make check | tee out.log"},
		Run:   []string{"PATH=/usr/bin", "bash", "-c", "make check"},
		Limit: 90 * time.Second, State: CommandQueued, Created: time.UnixMilli(1700000000123),
	}
}

// TestCommandRunStartRecordsAndReadsBack: AddCommandRun returns the id of the run it records, and CommandRunByID reads
// the row back whole, with every field the queued run had and the run's id.
func TestCommandRunStartRecordsAndReadsBack(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openSyncStore(t)
	run := queuedCommandRun()
	id, err := s.AddCommandRun(ctx, run)
	if err != nil {
		t.Fatalf("AddCommandRun: %v", err)
	}
	if id <= 0 {
		t.Fatalf("AddCommandRun id = %d, want a row id", id)
	}
	got, err := s.CommandRunByID(ctx, id)
	if err != nil {
		t.Fatalf("CommandRunByID %d: %v", id, err)
	}
	want := run
	want.ID = id
	if !reflect.DeepEqual(got, want) {
		t.Errorf("CommandRunByID %d = %+v, want %+v", id, got, want)
	}
}

// TestCommandRunStartUnknownIDNotFound: CommandRunByID answers ErrCommandRunNotFound for an id no run has.
func TestCommandRunStartUnknownIDNotFound(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openSyncStore(t)
	if _, err := s.AddCommandRun(ctx, queuedCommandRun()); err != nil {
		t.Fatalf("AddCommandRun: %v", err)
	}
	if _, err := s.CommandRunByID(ctx, 999); !errors.Is(err, ErrCommandRunNotFound) {
		t.Errorf("CommandRunByID 999 error = %v, want ErrCommandRunNotFound", err)
	}
}

// TestCommandRunEndLaunchAndEnd: a run is launched, which records its machine, grant, holder and launch time and marks it
// running, and then ends, which records its end and marks it ended; each reads back whole. An ended run is absent from
// the open runs, which keep the runs not ended, oldest first.
func TestCommandRunEndLaunchAndEnd(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openSyncStore(t)
	first := queuedCommandRun()
	firstID, err := s.AddCommandRun(ctx, first)
	if err != nil {
		t.Fatalf("AddCommandRun first: %v", err)
	}
	later := queuedCommandRun()
	later.Created = time.UnixMilli(1700000009000)
	laterID, err := s.AddCommandRun(ctx, later)
	if err != nil {
		t.Fatalf("AddCommandRun later: %v", err)
	}
	earlier := queuedCommandRun()
	earlier.Created = time.UnixMilli(1700000001000)
	earlierID, err := s.AddCommandRun(ctx, earlier)
	if err != nil {
		t.Fatalf("AddCommandRun earlier: %v", err)
	}

	launched := time.UnixMilli(1700000002500)
	if err = s.RecordCommandLaunch(ctx, firstID, "vermissian", "grant-7", "holder-3", launched); err != nil {
		t.Fatalf("RecordCommandLaunch %d: %v", firstID, err)
	}
	gotLaunched, err := s.CommandRunByID(ctx, firstID)
	if err != nil {
		t.Fatalf("CommandRunByID %d after launch: %v", firstID, err)
	}
	wantLaunched := first
	wantLaunched.ID, wantLaunched.State = firstID, CommandRunning
	wantLaunched.Machine, wantLaunched.Grant, wantLaunched.Holder, wantLaunched.Launched = "vermissian", "grant-7", "holder-3", launched
	if !reflect.DeepEqual(gotLaunched, wantLaunched) {
		t.Errorf("CommandRunByID %d after launch = %+v, want %+v", firstID, gotLaunched, wantLaunched)
	}

	end := CommandEnd{
		State: "exited", Exit: 2, Reason: "exited with status 2", Stdout: []byte("tests: 3 failed\n"),
		Stderr: []byte("make: *** [check] Error 2\n"), StdoutFrom: 4096, StderrFrom: 128,
		Ended: time.UnixMilli(1700000007777),
	}
	if err = s.RecordCommandEnd(ctx, firstID, end); err != nil {
		t.Fatalf("RecordCommandEnd %d: %v", firstID, err)
	}
	gotEnded, err := s.CommandRunByID(ctx, firstID)
	if err != nil {
		t.Fatalf("CommandRunByID %d after end: %v", firstID, err)
	}
	wantEnded := wantLaunched
	wantEnded.State, wantEnded.End = CommandEnded, end
	if !reflect.DeepEqual(gotEnded, wantEnded) {
		t.Errorf("CommandRunByID %d after end = %+v, want %+v", firstID, gotEnded, wantEnded)
	}

	open, err := s.OpenCommandRuns(ctx)
	if err != nil {
		t.Fatalf("OpenCommandRuns: %v", err)
	}
	openIDs := make([]int64, 0, len(open))
	for _, run := range open {
		openIDs = append(openIDs, run.ID)
	}
	if want := []int64{earlierID, laterID}; !reflect.DeepEqual(openIDs, want) {
		t.Errorf("OpenCommandRuns ids = %v, want %v: the ended run %d is left out, oldest first",
			openIDs, want, firstID)
	}
}

// TestCommandRunEndUnknownIDNotFound: recording a launch or an end for an id no run has answers
// ErrCommandRunNotFound and changes no run.
func TestCommandRunEndUnknownIDNotFound(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openSyncStore(t)
	launchErr := s.RecordCommandLaunch(ctx, 999, "vermissian", "grant-7", "holder-3", time.UnixMilli(1))
	if !errors.Is(launchErr, ErrCommandRunNotFound) {
		t.Errorf("RecordCommandLaunch 999 error = %v, want ErrCommandRunNotFound", launchErr)
	}
	endErr := s.RecordCommandEnd(ctx, 999, CommandEnd{State: "lost", Ended: time.UnixMilli(1)})
	if !errors.Is(endErr, ErrCommandRunNotFound) {
		t.Errorf("RecordCommandEnd 999 error = %v, want ErrCommandRunNotFound", endErr)
	}
}

// TestProcessRunCommandReadBackInHistory: a command's run is recorded as a process run of kind command under the command's
// own argv, with output "command c7", its machine and its instance, and the history the exceptional-run watch reads, the
// command runs of its repository by command key, returns it whole.
func TestProcessRunCommandReadBackInHistory(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openSyncStore(t)
	argv := []string{"bash", "-c", "make check | tee out.log"}
	run := fullProcessRun(ProcessRunCommand)
	run.Argv, run.Output = argv, "command c7"
	id, err := s.RecordProcessRun(ctx, run)
	if err != nil {
		t.Fatalf("RecordProcessRun %s: %v", ProcessRunCommand, err)
	}
	key := CommandKey(argv, run.Workspace)
	want := run
	want.ID, want.CommandKey = id, key

	got, _, err := s.ProcessRun(ctx, id)
	if err != nil {
		t.Fatalf("ProcessRun %d: %v", id, err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ProcessRun %d = %+v, want %+v", id, got, want)
	}
	history, err := s.CommandRuns(ctx, "orrery", key, 5)
	if err != nil {
		t.Fatalf("CommandRuns %q: %v", key, err)
	}
	if len(history) != 1 || !reflect.DeepEqual(history[0], want) {
		t.Errorf("CommandRuns %q = %+v, want [%+v]", key, history, want)
	}
}

// TestProcessRunCommandCountedBySize: a command's own earlier runs size it: an uncrowded run of kind command is one of
// the measured runs CommandSize reads, so the command is measured on the run's machine and instance.
func TestProcessRunCommandCountedBySize(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	argv := []string{"make", "check"}
	run := uncrowdedCaptureRun(argv, 1, 8_000_000, 10, 4_000_000)
	run.Kind, run.Output, run.MachineInstance = ProcessRunCommand, "command c8", "i-c"
	recordSizedRun(t, s, run)
	requireCommandSize(t, s, "orrery", "", "", argv, CommandSize{
		CPUUsec: 8_000_000, PeakBytes: 10, RunUsec: 4_000_000, Measured: true, Machine: "vermissian", Instance: "i-c",
	})
}

func TestWriterCommandMigrationKeepsUnobservedRuns(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, provider := storeAtVersion(t, 248)
	run := queuedCommandRun()
	// Seed the historical schema without invoking the current writer.
	const id = 1
	historicalExec(t, s, `INSERT INTO command_runs(id,caller,host,dir,repository,argv,run,limit_seconds,state,created)
 VALUES (?,?,?,?,?,?,?,?,?,?)`, id, run.Caller, run.Host, run.Dir, run.Repository, traceJSON(t, run.Argv), traceJSON(t, run.Run), int64(run.Limit/time.Second), run.State, run.Created.UnixMilli())
	if _, err := provider.UpTo(ctx, 249); err != nil {
		t.Fatal(err)
	}
	var stamp string
	if err := s.read.QueryRowContext(ctx, "SELECT source_stamp FROM command_runs WHERE id=?", id).
		Scan(&stamp); err != nil ||
		stamp != "" {
		t.Fatalf("legacy source stamp %q: %v", stamp, err)
	}
	if _, err := provider.Up(ctx); err != nil {
		t.Fatal(err)
	}
	run.ID = id
	run.LegacyWatch = true
	got, err := s.CommandRunByID(ctx, id)
	if err != nil || !reflect.DeepEqual(got, run) {
		t.Fatalf("after migration got %+v, %v, want %+v", got, err, run)
	}
}

func TestCommandEndOwedOnlyToSubmittingSession(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openSyncStore(t)
	run := queuedCommandRun()
	if _, err := s.AddCommandRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	run.Notify = true
	id, err := s.AddCommandRun(ctx, run)
	if err != nil {
		t.Fatal(err)
	}
	check := func(count int, ended bool) {
		t.Helper()
		work, err := s.OpenWork(ctx, run.Caller)
		if err != nil || len(work) != count {
			t.Fatalf("pending %v, want %d, err %v", work, count, err)
		}
		if count > 0 &&
			(work[0].Event != "command:c2" || work[0].Kind != "command" || work[0].Work != "c2" || work[0].Ended.IsZero() == ended) {
			t.Fatal(work)
		}
	}
	check(1, false)
	if err = s.RecordCommandEnd(ctx, id, CommandEnd{State: "exited", Ended: run.Created.Add(time.Second)}); err != nil {
		t.Fatal(err)
	}
	check(1, true)
	if err = s.MarkCallerEvent(ctx, "command:c2", "other", run.Created); err != nil {
		t.Fatal(err)
	}
	check(1, true)
	if err = s.MarkCallerEvent(ctx, "command:c2", run.Caller, run.Created); err != nil {
		t.Fatal(err)
	}
	check(0, true)
}
