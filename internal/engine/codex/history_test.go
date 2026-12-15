package codex_test

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/engine/codex"
	"github.com/joshsymonds/orrery/internal/engine/session"
)

const (
	firstPage = `{"id":"codex:thread","result":{"data":[{"item":{"type":"agentMessage","text":"prior reply","clientId":"other"}},{"item":{"type":"userMessage","clientId":"first"}}],"nextCursor":"earlier"}}` + "\n"
	lastPage  = `{"id":"codex:thread","result":{"data":[{"item":{"type":"userMessage","clientId":"steer"}}],"nextCursor":null}}` + "\n"
)

func historyConfig() codex.Config {
	cfg := config()
	cfg.Resume = "th"
	cfg.ReconcileHistory = true
	return cfg
}

func TestPagedResume(t *testing.T) {
	p := held(t, boot+firstPage+lastPage)
	d, err := codex.New(t.Context(), p, historyConfig())
	must(t, err)
	defer d.Stop()
	for i, key := range []string{"codex:history:0", "codex:history:1"} {
		request := p.write(t, i+3, key)
		params := field(t, request, "params")
		if request["method"] != "thread/items/list" || params["threadId"] != "th" ||
			(i == 0 && params["cursor"] != nil) || (i == 1 && params["cursor"] != "earlier") {
			t.Fatal(request)
		}
	}
	next(t, d)
	event[session.Started](t, next(t, d).Events)
	offset := int64(len(boot))
	for _, page := range []string{firstPage, lastPage} {
		line := next(t, d)
		if line.Start != offset || line.End != offset+int64(len(page)) || len(line.Events) != 0 {
			t.Fatalf("replayed history as live output: %+v", line)
		}
		offset = line.End
	}
	for _, id := range []string{"first", "steer"} {
		d.ExpectPrompt(id)
		must(t, d.Prompt(id, "already delivered"))
	}
	if d.UnansweredPrompts() != 0 || len(p.writes) != 5 || d.Applied("other") {
		t.Fatalf("misidentified historical receipts: %v", p.ids)
	}
	must(t, d.Prompt("new", "continue"))
	p.write(t, 5, "new")
}

func TestHistoryProjection(t *testing.T) {
	s := newAccountStream(t)
	safe, request := s.filter.Filter([]byte(firstPage))
	if request != nil || strings.Contains(string(safe), "prior reply") ||
		!strings.Contains(string(safe), "earlier") || !strings.Contains(string(safe), "first") {
		t.Fatalf("bad projection: %s", safe)
	}
}

func TestHistoryReadopt(t *testing.T) {
	for _, written := range []bool{false, true} {
		p := held(t, boot+firstPage+lastPage)
		opts := session.ReadoptOptions{Consumed: int64(len(boot + firstPage)),
			Written: []string{"codex:thread", "codex:history:0"}}
		if written {
			opts.Written = append(opts.Written, "codex:history:1")
		}
		d, lines, err := codex.Readopt(t.Context(), p, historyConfig(), opts)
		must(t, err)
		if len(lines) != 3 || !d.Applied("steer") || !d.Applied("first") || len(p.writes) > 1 ||
			(len(p.writes) == 0) != written {
			t.Fatalf("lost or repeated page during replay: %v", p.ids)
		}
		if !written {
			p.write(t, 0, "codex:history:1")
		}
		must(t, d.Detach())
	}
}

func TestIncompleteHistoryRefusesResend(t *testing.T) {
	for _, reply := range []string{
		`{"id":"codex:thread","error":{"code":-1,"message":"unavailable"}}`,
		`{"id":"codex:thread","result":{"data":[]}}`,
		`{"id":"codex:thread","result":{"data":[{}],"nextCursor":null}}`,
		firstPage,
	} {
		p := held(t, boot+firstPage+reply+"\n")
		_, err := codex.New(t.Context(), p, historyConfig())
		if err == nil || !p.stopped || len(p.writes) != 5 {
			t.Fatalf("incomplete history: %v, writes %v", err, p.ids)
		}
	}
}
