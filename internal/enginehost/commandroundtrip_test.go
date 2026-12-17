package enginehost

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/stepmcp"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestCommandToolsDirectorRoundTrip(t *testing.T) {
	t.Parallel()
	for _, route := range commandServedRoutes() {
		t.Run(route.name, func(t *testing.T) {
			t.Parallel()
			f := newCommandStartFixture(t, stepGatePoolsText(gates.DefaultPool))
			ctx := t.Context()
			const caller = "director"
			if err := f.store.ApplyEngine(
				ctx,
				[]store.EngineOp{store.EngineAdd{ID: caller, Dir: f.dir, Host: commandStartHost, State: "working"}},
				commandStartTime(),
			); err != nil {
				t.Fatal(err)
			}
			client := commandServedClient(t, route.handler(ServeConfig{CommandRuns: f.runs}), caller)
			table, err := stepmcp.NewTable(nil, nil, nil, nil, stepmcp.WithCommands(client))
			if err != nil {
				t.Fatal(err)
			}
			call := func(name string, args map[string]any) map[string]any {
				t.Helper()
				raw, err := json.Marshal(args)
				if err != nil {
					t.Fatal(err)
				}
				resp, err := table.Call(ctx, name, raw)
				if err != nil || resp.IsError || len(resp.Content) != 1 {
					t.Fatalf("%s %v %v", name, resp, err)
				}
				var reply map[string]any
				if err = json.Unmarshal([]byte(resp.Content[0].Text), &reply); err != nil {
					t.Fatal(err)
				}
				return reply
			}
			start := call("command_start", map[string]any{"dir": f.dir, "argv": []string{"/bin/true"}, "limit": 90})
			run := <-f.launched
			id := commandRunID(run.ID)
			if start["id"] != id || run.Caller != caller {
				t.Fatalf("launch %v %v", run, start)
			}
			args := map[string]any{"id": id}
			if got := call("command_result", args); got["state"] != store.CommandQueued {
				t.Fatal(got)
			}
			if err := f.store.RecordCommandEnd(
				ctx,
				run.ID,
				store.CommandEnd{State: commandExited, Ended: commandStartTime(), Stdout: []byte("ok")},
			); err != nil {
				t.Fatal(err)
			}
			var delivered DeliverRequest
			sender := NewCallerSender(
				CallerSenderConfig{
					Store:   f.store,
					Deliver: func(_ context.Context, r DeliverRequest) error { delivered = r; return nil },
				},
			)
			pass := NewPendingWorkEvents(
				PendingWorkEventsConfig{Store: f.store, Sender: sender, Kinds: []WorkKind{CommandWorkKind(f.store)}},
			)
			if err := pass.Pass(
				ctx,
			); err != nil || delivered.ID != caller ||
				delivered.PromptID != store.CommandEventID(id) {
				t.Fatalf("delivery %v %v", delivered, err)
			}
			if got := call("command_wait", args); got["exit"] != float64(0) {
				t.Fatal(got)
			}
			if got := call("command_result", args); got["stdout"] != "ok" || f.calls.Load() != 1 {
				t.Fatal(got)
			}
		})
	}
}
