package delivery

import (
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	public "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

func (c threadClient) exchange(t *testing.T, id, msg, words, observed string, seq int64) string {
	t.Helper()
	stream := c.open(t, id)
	defer stream.Close()
	nextThread(t, stream)
	if err := c.follow(t.Context(), id, msg, words, seq, observed); err != nil {
		t.Fatal(err)
	}
	var prompt bool
	for {
		for _, it := range nextThread(t, stream).Items {
			if it.PromptId == msg {
				prompt = true
			}
			if prompt && it.Kind == "reply" {
				return it.Text
			}
		}
	}
}

func TestThreadDetachOffline(t *testing.T) {
	y := newYard(t)
	remoteThreadRows(t, y, store.EngineAdd{ID: "child", Host: "worker", Dir: remoteRepo})
	web, phone, _ := threadClients(t, y, true)
	b := oneProject(t, web, projectLocation{"worker", remoteRepo}, 1)
	reply := web.exchange(t, b, "early", "Can I ship yet?", "", 1)
	a := threadHold(t, y)
	mapRemoteThread(t, y)
	oneProject(t, phone, localProject(y.repo), 3)
	if got := phone.exchange(
		t,
		a,
		"focus",
		"Why is publication held?",
		"",
		1,
	); !strings.Contains(
		got,
		"Wait for demo",
	) {
		t.Fatal(got)
	}
	watch := web.open(t, b)
	joined := nextThread(t, watch)
	watch.Close()
	if joined.Seq <= 0 || len(joined.Items) != 4 || joined.Items[0].Message != "early" ||
		joined.Items[2].Message != "focus" || joined.Items[1].PromptId != "early" || joined.Items[3].PromptId != "focus" {
		t.Fatal(joined)
	}
	other := independentProject(t, y)
	other.edit("second", func(s *state) { s.Invocations[0].Host = "worker"; s.Invocations[0].Workspace = remoteRepo })
	before, second := y.state("list").version, y.state("second").version
	for _, client := range []threadClient{web, phone} {
		resumed := nextThread(t, client.resume(t, b, joined.Seq, 1))
		if !resumed.Reset_ || resumed.Transcript != b || resumed.Oldest <= 0 || len(resumed.Items) != 1 ||
			resumed.Items[0].Text != reply || resumed.Items[0].PromptId != "early" ||
			resumed.State.GetSession().GetId() != b {
			t.Fatalf("%s retained another project's history at cursor %d: %v", client.device, joined.Seq, resumed)
		}
		req := connect.NewRequest(&public.SessionsOlderRequest{Id: b, Before: resumed.Oldest})
		client.headers(req)
		older, err := client.sessions.Older(t.Context(), req)
		if err != nil || older.Msg.More || len(older.Msg.Items) != 1 || older.Msg.Items[0].Message != "early" {
			t.Fatal(older, err)
		}
	}
	if got := web.exchange(t, b, "stale", "lift that one", "focus", 2); !strings.Contains(got, "no verified mapping") {
		t.Fatal(got)
	}
	if y.state("list").version != before || y.state("second").version != second {
		t.Fatal("stale reference changed a queue")
	}
	if own := nextThread(t, phone.open(t, a)); len(own.Items) != 2 || own.Items[0].Message != "focus" {
		t.Fatal(own)
	}
}

func TestThreadJoinedSeen(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"virtual", "materialized"} {
		t.Run(mode, func(t *testing.T) {
			y := newYard(t)
			now := time.Now().Truncate(time.Second)
			y.now = func() time.Time { return now }
			remoteThreadRows(
				t,
				y,
				store.EngineAdd{ID: "child", Host: "worker", Dir: remoteChild},
				store.EngineAdd{ID: "sibling", Host: "worker", Dir: "/elsewhere/app"},
			)
			web, phone, _ := threadClients(t, y, true)
			root := projectLocation{"worker", remoteRepo}.threadID()
			child := projectLocation{"worker", remoteChild}.threadID()
			sibling := projectLocation{"worker", "/elsewhere/app"}.threadID()
			web.list(t)
			phone.exchange(t, sibling, "other", "Other project?", "", 1)
			if mode == "materialized" {
				remoteThreadRows(t, y, store.EngineAdd{ID: "root", Host: "worker", Dir: remoteRepo})
				phone.list(t)
				phone.exchange(t, root, "first", "Before discovery", "", 2)
			}
			web.exchange(t, child, "early", "Can I ship yet?", "", 1)
			remoteRoots(t, y, map[string]string{remoteRepo: remoteRepo})
			check := func(c threadClient, unread bool) {
				t.Helper()
				found := 0
				for _, row := range c.list(t) {
					switch row.Id {
					case root:
						found++
						if row.NewestReply == 0 || (row.NewestReply > row.Seen) != unread {
							t.Errorf("%s listed unread want %v: %v", c.device, unread, row)
						}
					case sibling:
						found++
						if row.NewestReply <= row.Seen {
							t.Fatal("unrelated read", row)
						}
					case child:
						t.Fatal("duplicate Shipper", row)
					}
				}
				if found != 2 {
					t.Fatal("missing listed Shippers")
				}
			}
			check(phone, true)
			opened := nextThread(t, phone.open(t, root))
			if len(opened.Items) < 2 || opened.Items[len(opened.Items)-2].Message != "early" {
				t.Fatal(opened)
			}
			req := connect.NewRequest(&public.SeenRequest{Id: root})
			phone.headers(req)
			if _, err := phone.control.Seen(t.Context(), req); err != nil {
				t.Fatal(err)
			}
			check(web, false)
			resumed := nextThread(t, web.resume(t, root, opened.Seq, 0))
			if row := resumed.State.GetSession(); row.GetSeen() != now.Unix() {
				t.Errorf("unread on reconnect: %v", row)
			}
			d, err := y.directory(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if _, exists := d.rows[root]; exists != (mode == "materialized") {
				t.Error("read materialized virtual Shipper")
			}
			if ids, err := y.db.OpenDeliveryIDs(t.Context()); err != nil || len(ids) != 0 {
				t.Fatal(ids, err)
			}
			web.exchange(t, child, "later", "Still there?", "early", 2)
			check(phone, true)
		})
	}
}
