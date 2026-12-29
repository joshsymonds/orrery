package delivery

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

func TestThreadSchedulerProjects(t *testing.T) {
	y := newYard(t)
	y.agree()
	ctx := t.Context()
	common := y.target("common-frame")
	y.git("clone", "-q", y.repo, common)
	if err := y.db.ApplyEngine(ctx, []store.EngineOp{
		store.EngineAdd{ID: "project", Dir: y.repo, Host: "local"},
		store.EngineAdd{ID: "common", Dir: common, Host: "local"},
	}, time.Now()); err != nil {
		t.Fatal(err)
	}

	answers := make(chan string, 1)
	y.Scheduler = schedulerScript(func(_ context.Context, schema, input string) (json.RawMessage, error) {
		if !strings.Contains(schema, `"prefer"`) || !strings.Contains(input, "common-frame") ||
			strings.Contains(input, y.dir) {
			t.Error("want project actions and known names without local paths")
		}
		return json.RawMessage(<-answers), nil
	})
	web, android, _ := threadClients(t, y, true)
	id := schedulerID()
	stream := android.open(t, id)
	nextThread(t, stream)
	if err := y.ledger.SetHost(ctx, schedulerBuilder()); err != nil {
		t.Fatal(err)
	}
	var seq int64
	send := func(token, words, answer string, want ...string) {
		t.Helper()
		seq++
		answers <- answer
		if err := web.say(ctx, id, token, words, seq); err != nil {
			t.Fatal(err)
		}
		for {
			for _, item := range nextThread(t, stream).Items {
				if item.Kind != "reply" {
					continue
				}
				for _, part := range want {
					if !strings.Contains(item.Text, part) {
						t.Errorf("%s wanted %q in %s", token, part, item.Text)
					}
				}
				return
			}
		}
	}
	const prefer = `{"action":"prefer","project":"Common Frame","host":"builder","seconds":0,"question":"","intent":"Prefer “Common Frame” on builder"}`
	const words = "Prefer “Common Frame” on builder"
	version := schedulerSnapshot(t, y.Controller).Version
	send("report", "They said: "+words, prefer, "No change")
	if schedulerSnapshot(t, y.Controller).Version != version {
		t.Fatal("applied report")
	}
	send("prefer", words, prefer, "common-frame", "idle")
	if schedulerSnapshot(t, y.Controller).Version == version {
		t.Fatal("no preference saved")
	}
}
