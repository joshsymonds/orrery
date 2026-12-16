package enginehost

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"reflect"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

type cronCodexProcess struct {
	*cursorProcess
	writes bytes.Buffer
}

func (p *cronCodexProcess) Stdin() io.WriteCloser { return nopWriteCloser{&p.writes} }

func TestCronAfterLateCodexResults(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	rig := newCronDeliverRig(t)
	// Reattach after the handshake, with no turn running.
	row := store.EngineRow{
		ID:           chosenID,
		Dir:          t.TempDir(),
		Harness:      roles.HarnessCodex,
		NativeThread: "native-id",
		State:        "done",
	}
	if err := rig.m.writer.Commit(ctx, row.ID,
		store.EngineAdd{ID: row.ID, Dir: row.Dir, Harness: row.Harness, State: row.State},
		store.EngineLaunch{ID: row.ID},
		store.EngineSet{ID: row.ID, Changes: store.EngineChanges{NativeThread: &row.NativeThread}},
	); err != nil {
		t.Fatal(err)
	}
	process := &cronCodexProcess{cursorProcess: newCursorProcess(newBatchApplier(rig.st))}
	sp := savedSelection(row)
	opts := session.ReadoptOptions{From: int64(len(nativeInit)), Consumed: int64(len(nativeInit))}
	attached, lines, err := sp.readopt(ctx, process, row, opts, false)
	if err != nil {
		t.Fatal(err)
	}
	live, err := rig.m.register(
		ctx,
		attached,
		row.ID,
		row.Dir,
		sp,
		savedRecorder(row),
		&readoption{row: row, lines: lines},
	)
	if err != nil {
		t.Fatal(err)
	}
	// The pump stores the cursor only after committing the whole line.
	guard, stop := waittest.Guard(t)
	defer stop()
	send := func(line string) {
		t.Helper()
		if _, err := fmt.Fprintln(process.pw, line); err != nil {
			t.Fatal(err)
		}
		select {
		case <-process.stored:
		case <-guard:
			t.Fatalf("pump did not commit %s", line)
		}
	}
	start := func(id string) {
		t.Helper()
		send(
			`{"method":"item/started","params":{"turnId":"t","item":{"type":"commandExecution","id":"` + id + `","command":"echo ok"}}}`,
		)
	}
	finish := func(id string) {
		t.Helper()
		send(
			`{"method":"item/completed","params":{"turnId":"t","item":{"type":"commandExecution","id":"` + id + `","status":"completed","exitCode":0,"aggregatedOutput":null}}}`,
		)
	}
	job := deliverJob(row.ID, cronFireJob, "*/15 * * * *")
	job.Recurring = true
	storeFireJob(t, rig.st, job)
	send(`{"method":"turn/started","params":{"turn":{"id":"t"}}}`)
	start("first")
	start("second")
	start("third")
	finish("first")
	if got := historyOf(t, rig.path, row.ID).State; got != "working" {
		t.Fatalf("autonomous turn after in-turn result: state %s, want working", got)
	}
	due := fireTime(0, 10, 15)
	req := DeliverRequest{ID: row.ID, Text: job.Prompt, PromptID: firePromptID(job, due)}
	if err := rig.m.DeliverCron(ctx, req); !errors.Is(err, ErrSessionBusy) {
		t.Fatalf("cron during autonomous turn: %v, want ErrSessionBusy", err)
	}
	send(`{"method":"turn/completed","params":{"turn":{"id":"t","status":"completed"}}}`)
	if got := historyOf(t, rig.path, row.ID).State; got != "done" {
		t.Fatalf("completed turn: state %s, want done", got)
	}
	finish("second")
	finish("third")
	h := historyOf(t, rig.path, row.ID)
	results := eventIndexes(t, h, store.EventEngineBlock, func(b store.EngineBlock) bool {
		return b.Kind == "tool_result" && b.Role == "user" && b.ParentToolUseID == "" &&
			b.Name == "commandExecution" && b.Content == "null" && !b.IsError
	})
	if len(results) != 3 || turnEndCount(h) != 1 {
		t.Fatalf("want three recorded results and one turn end, got %+v", h.Events)
	}
	rig.m.mu.Lock()
	idle := !live.busy() && !live.idleSince.IsZero()
	rig.m.mu.Unlock()
	if h.State != "done" || !idle || heldRow(t, rig.m, row.ID) {
		t.Errorf("after late results: state %s, idle %t, want done and idle", h.State, idle)
	}
	rig.clock.set(due)
	rig.sched.pass(ctx)
	rig.sched.pass(ctx)
	want := []deliveredPrompt{{Text: req.Text, PromptID: req.PromptID, Sender: store.PromptSenderCron}}
	if got := enginePromptsOf(t, historyOf(t, rig.path, row.ID)); !reflect.DeepEqual(got, want) ||
		bytes.Count(process.writes.Bytes(), []byte(`"turn/start"`)) != 1 {
		t.Errorf("cron prompts %+v, writes %q, want one delivery of %+v", got, process.writes.String(), want)
	}
	requireLastFire(t, rig.st, due)
	requireArmed(t, rig.timers.takeArmed(t), 15*time.Minute)
}
