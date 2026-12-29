package codex_test

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/engine/codex"
	"github.com/joshsymonds/orrery/internal/engine/session"
)

func TestInterruptTurnPinsAcceptedSteer(t *testing.T) {
	t.Parallel()
	replay := accepted + "\n"
	cfg := config()
	cfg.Resume = "th"
	p := held(t, replay)
	opts := session.ReadoptOptions{From: 1, Consumed: 1 + int64(len(replay)), Written: []string{"p1"}, Owed: 1}
	d, _, err := codex.Readopt(t.Context(), p, cfg, opts)
	must(t, err)
	defer d.Stop()
	must(t, d.Prompt("goal", "verify"))
	sent, err := d.InterruptTurn([]string{"goal"})
	must(t, err)
	if sent {
		t.Fatal("unaccepted steer interrupted turn")
	}
	feed(t, p, d, `{"id":"steer:goal","result":{"turnId":"t1"}}`)
	sent, err = d.InterruptTurn([]string{"past", "goal"})
	must(t, err)
	if !sent || len(p.writes) != 2 {
		t.Fatalf("sent=%t writes=%v", sent, p.writes)
	}
	msg := p.write(t, 1, p.ids[1])
	if msg["method"] != "turn/interrupt" || field(t, msg, "params")["turnId"] != "t1" {
		t.Fatal(msg)
	}
}
