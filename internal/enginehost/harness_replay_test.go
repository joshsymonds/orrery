package enginehost

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/store"
)

const nativeInit = `{"id":"codex:initialize","result":{}}
{"id":"codex:thread","result":{"thread":{"id":"native-id"},"model":"resolved-model","sandbox":{"type":"workspaceWrite"},"approvalPolicy":"never"}}
`

type nativeSpool struct {
	fakeProcess
	writes bytes.Buffer
}

func (p *nativeSpool) Stdin() io.WriteCloser   { return nopWriteCloser{&p.writes} }
func (*nativeSpool) Stdout() io.ReadCloser     { return io.NopCloser(strings.NewReader(nativeInit)) }
func (*nativeSpool) Exit() (holder.Exit, bool) { return holder.Exit{Reason: holder.ReasonExited}, true }

type nativeSpoolHost struct {
	holderhost.Host
	spool nativeSpool
}

func (h *nativeSpoolHost) OpenGone(_ context.Context, id string, from int64) (holderhost.Gone, error) {
	if id != stepA || from != 0 {
		return nil, fmt.Errorf("unexpected spool %s at %d", id, from)
	}
	return &h.spool, nil
}
func (*nativeSpoolHost) StopOrphan(context.Context, string) error { return nil }
func (*nativeSpoolHost) Clear(context.Context, string) error      { return nil }

func TestNativeDrainRecordsIdentityWithoutWriting(t *testing.T) {
	t.Parallel()
	host := &nativeSpoolHost{}
	m := newDirectorManager(
		t,
		directorEnviron(t, t.TempDir()),
		newDirectorSink(),
		"a",
		map[string]holderhost.Host{"b": host},
	)
	add := store.EngineAdd{ID: stepA, Dir: t.TempDir(), State: stateInterrupted, Harness: roles.HarnessCodex, Host: "b"}
	if err := m.writer.Commit(t.Context(), stepA, add, store.EngineLaunch{ID: stepA}); err != nil {
		t.Fatal(err)
	}
	row, err := m.engineRow(t.Context(), stepA)
	if err != nil {
		t.Fatal(err)
	}
	if err = m.drain(t.Context(), row); err != nil {
		t.Fatal(err)
	}
	got, err := m.engineRow(t.Context(), stepA)
	if err != nil || got.NativeThread != "native-id" || got.ClaudeSession != "" || got.Model != "resolved-model" ||
		got.Tracked {
		t.Fatalf(
			"drained thread %q / Claude %q / model %q / tracked %v, %v",
			got.NativeThread,
			got.ClaudeSession,
			got.Model,
			got.Tracked,
			err,
		)
	}
	if host.spool.writes.Len() != 0 {
		t.Fatalf("wrote to gone holder: %s", host.spool.writes.String())
	}
}

func TestNativeReattachConsumesHandshakeWithoutResubmission(t *testing.T) {
	t.Parallel()
	row := store.EngineRow{
		ID:           stepA,
		Dir:          t.TempDir(),
		Harness:      roles.HarnessCodex,
		NativeThread: "native-id",
		Model:        "resolved-model",
	}
	spool := &nativeSpool{}
	opts := session.ReadoptOptions{
		Consumed: int64(len(nativeInit)),
		Written:  []string{"codex:initialize", "codex:initialized", "codex:thread", "prompt"},
	}
	attached, lines, err := savedSelection(row).readopt(t.Context(), spool, row, opts, false)
	if err != nil {
		t.Fatal(err)
	}
	defer attached.Detach()
	if attached.Harness != roles.HarnessCodex || len(lines) != 2 || lines[1].End != opts.Consumed {
		t.Fatalf("readopted %q with lines %+v", attached.Harness, lines)
	}
	rec := savedRecorder(row)
	if len(lines[1].Events) != 1 {
		t.Fatalf("missing native start: %+v", lines)
	}
	if ops := rec.ops(lines[1].Events[0]); len(ops) != 0 {
		t.Fatalf("rewrote saved identity: %+v", ops)
	}
	if err = attached.Prompt("prompt", "already applied"); err != nil {
		t.Fatal(err)
	}
	if spool.writes.Len() != 0 {
		t.Fatalf("replayed a write: %s", spool.writes.String())
	}
}

// A cold resume can prove acceptance on the previous process before Orrery saw its
// receipt. The following reattach may no longer have that history in its spool.
type resumedSpool struct {
	nativeSpool
	output string
}

func (p *resumedSpool) Stdout() io.ReadCloser { return io.NopCloser(strings.NewReader(p.output)) }

func TestNativeResumeReconcilesBeforeNextTrimmedReplay(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	m := newDirectorManager(t, directorEnviron(t, t.TempDir()), newDirectorSink(), "", nil)
	const key = "p1"
	err := m.writer.Commit(ctx, stepA,
		store.EngineAdd{ID: stepA, Dir: t.TempDir(), State: stateInterrupted, Harness: roles.HarnessCodex},
		store.EngineSet{ID: stepA, Changes: store.EngineChanges{NativeThread: new("native-id")}},
		store.EnginePrompt{ID: stepA, WriteID: key, Sender: store.PromptSenderOwner, Text: "one"},
		store.EnginePromptState{ID: stepA, WriteID: key, State: store.PromptQueued},
		store.EngineLaunch{ID: stepA, Carried: []string{key}},
	)
	if err != nil {
		t.Fatal(err)
	}
	row, err := m.engineRow(ctx, stepA)
	if err != nil {
		t.Fatal(err)
	}
	const history = `"id":"native-id","turns":[{"id":"t0","status":"completed","items":[{"type":"userMessage","clientId":"p1"}]}]`
	output := strings.Replace(nativeInit, `"id":"native-id"`, history, 1)
	for _, from := range []int64{0, int64(len(output))} {
		spool := &resumedSpool{output: output[from:]}
		opts := session.ReadoptOptions{From: from, Consumed: int64(len(output))}
		attached, _, attachErr := savedSelection(row).readopt(ctx, spool, row, opts, false)
		if attachErr != nil {
			t.Fatal(attachErr)
		}
		live := replaySession(row, attached)
		prompts, readErr := m.store.HolderPrompts(ctx, stepA)
		if readErr != nil {
			t.Fatal(readErr)
		}
		sendErr := m.sendUnwritten(ctx, live, prompts)
		if endErr := attached.Detach(); endErr != nil {
			t.Fatal(endErr)
		}
		if sendErr != nil || live.turning || spool.writes.Len() != 0 {
			t.Errorf("from %d: turning %v, writes %q, err %v", from, live.turning, spool.writes.String(), sendErr)
		}
	}
	if owed, readErr := m.store.OwedPrompts(ctx, stepA); readErr != nil || len(owed) != 0 {
		t.Fatalf("still owed: %+v, %v", owed, readErr)
	}
}

// A steer receipt can arrive between deltas. Codex may then consume the
// steering message without ever completing the interrupted assistant item.
func TestNativeSteerRetiresAbandonedText(t *testing.T) {
	t.Parallel()
	const before = nativeInit + `{"method":"turn/started","params":{"threadId":"native-id","turn":{"id":"t"}}}
{"method":"item/agentMessage/delta","params":{"turnId":"t","itemId":"old","delta":"par"}}
{"id":"steer:p2","result":{"turnId":"t"}}
{"method":"item/agentMessage/delta","params":{"turnId":"t","itemId":"old","delta":"tial"}}
`
	const boundary = `{"method":"item/started","params":{"turnId":"t","item":{"id":"u","type":"userMessage","clientId":"p2"}}}
{"method":"item/completed","params":{"turnId":"t","item":{"id":"u","type":"userMessage","clientId":"p2"}}}
{"method":"item/agentMessage/delta","params":{"turnId":"t","itemId":"new","delta":"fresh"}}
`
	for _, replay := range []bool{false, true} {
		t.Run(fmt.Sprintf("replay=%t", replay), func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			m, path := newTestManager(t, fakeClaudePath(t))
			ops := []store.EngineOp{
				store.EngineAdd{ID: stepA, Dir: t.TempDir(), State: "working", Harness: roles.HarnessCodex},
				store.EngineLaunch{ID: stepA},
			}
			if replay {
				for id, text := range map[string]string{"old": "partial", "new": "fresh"} {
					ops = append(ops, store.EngineText{ID: stepA, MessageID: id, Kind: "text", Text: text})
				}
			}
			if err := m.writer.Commit(ctx, stepA, ops...); err != nil {
				t.Fatal(err)
			}
			row, err := m.engineRow(ctx, stepA)
			if err != nil {
				t.Fatal(err)
			}
			spool := &resumedSpool{output: before + boundary}
			opts := session.ReadoptOptions{Consumed: int64(len(spool.output))}
			attached, lines, err := savedSelection(row).readopt(ctx, spool, row, opts, false)
			if err != nil {
				t.Fatal(err)
			}
			defer attached.Detach()
			live := replaySession(row, attached)
			if replay {
				if _, err = m.replayCalls(ctx, live, live.rec, stepA, lines); err != nil {
					t.Fatal(err)
				}
			} else {
				recordSteerLines(t, m, live.rec, path, lines, int64(len(before)))
			}
			h := historyOf(t, path, stepA)
			if len(h.Unfinished) != 1 || h.Unfinished[0].Text != "fresh" || hasBlock(t, h, "partial") ||
				len(live.rec.texts) != 1 {
				t.Fatalf("after steer: %+v, open: %+v", h.Unfinished, live.rec.texts)
			}
		})
	}
}

func recordSteerLines(t *testing.T, m *Manager, rec *recorder, path string, lines []session.Line, before int64) {
	t.Helper()
	for _, line := range lines {
		for _, ev := range line.Events {
			if err := m.writer.Commit(t.Context(), stepA, rec.ops(ev)...); err != nil {
				t.Fatal(err)
			}
		}
		if line.End == before {
			held := historyOf(t, path, stepA).Unfinished
			if len(held) != 1 || held[0].Text != "partial" {
				t.Fatalf("before user item: %+v", held)
			}
		}
	}
}

// The turn finished just before Codex received the owner's steer. Its rejection
// answered the write, so the queue must offer the text as undelivered instead
// of waiting forever for a start that can no longer arrive.
func TestNativeSteerRejectedAfterTurnCompletion(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	m, path := newTestManager(t, fakeClaudePath(t))
	err := m.writer.Commit(
		ctx,
		stepA,
		store.EngineAdd{ID: stepA, Dir: t.TempDir(), State: "working", Harness: roles.HarnessCodex},
		store.EngineLaunch{ID: stepA},
		store.EnginePrompt{
			ID:       stepA,
			WriteID:  "p2",
			PromptID: "follow-up",
			Sender:   store.PromptSenderOwner,
			Text:     "follow up",
		},
		store.EnginePromptState{ID: stepA, WriteID: "p2", State: store.PromptQueued},
	)
	if err != nil {
		t.Fatal(err)
	}
	row, err := m.engineRow(ctx, stepA)
	if err != nil {
		t.Fatal(err)
	}
	const output = nativeInit + `{"id":"start:p1","result":{"turn":{"id":"t"}}}
{"method":"turn/completed","params":{"threadId":"native-id","turn":{"id":"t","status":"completed"}}}
{"error":{"code":-32600,"message":"no active turn to steer"},"id":"steer:p2"}
`
	spool := &resumedSpool{output: output}
	opts := session.ReadoptOptions{Consumed: int64(len(output))}
	attached, lines, err := savedSelection(row).readopt(ctx, spool, row, opts, false)
	if err != nil {
		t.Fatal(err)
	}
	defer attached.Detach()
	recordSteerLines(t, m, savedRecorder(row), path, lines, 0)
	if owed := owedOf(t, path, stepA); len(owed) != 0 {
		t.Fatalf("rejected steer still owed: %+v", owed)
	}
	states := promptStatesOf(t, path, stepA)
	if len(states) != 1 || states[0].PromptID != "follow-up" || states[0].State != store.PromptDiscarded {
		t.Fatalf("rejected steer should be undelivered, got %+v", states)
	}
}
