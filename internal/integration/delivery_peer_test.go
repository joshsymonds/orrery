package integration_test

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/waittest"
)

type fields = map[string]any

type deliveryPeer struct {
	Session    string `json:"session"`
	Prompt     string `json:"prompt"`
	Cwd        string `json:"cwd"`
	Schema     fields `json:"schema"`
	conn       net.Conn
	in         *json.Decoder
	out        *json.Encoder
	generation int
	design     string // the Design this peer serves, "list" when a journey has only one
}

func (p *deliveryProject) script(t *testing.T) {
	t.Helper()
	sock := filepath.Join(p.root, "peer")
	listener, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	// Sessions survive daemon shutdown. Close pending peers and let their
	// holders finish writing exit records before removing the fixture root.
	t.Cleanup(func() {
		listener.Close()
		for c := range p.requests {
			c.Close()
		}
		dirs, err := filepath.Glob(filepath.Join(filepath.Dir(p.dbPath), "holders", "*"))
		if err != nil {
			t.Error(err)
		}
		for _, dir := range dirs {
			clearHolder(t, dir)
		}
	})
	p.requests = make(chan net.Conn, 32)
	go func() {
		defer close(p.requests)
		for {
			c, e := listener.Accept()
			if e != nil {
				return
			}
			select {
			case p.requests <- c:
			case <-t.Context().Done():
				c.Close()
				return
			}
		}
	}()
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Fatal(err)
	}
	script, err := filepath.Abs("testdata/delivery_peer.py")
	if err != nil {
		t.Fatal(err)
	}
	p.fakeClaude = filepath.Join(p.root, "provider")
	if err = os.WriteFile(
		p.fakeClaude,
		fmt.Appendf(
			nil,
			"#!%s\nexec %q %q %q %q \"$@\"\n",
			p.shell,
			python,
			script,
			sock,
			filepath.Join(os.Getenv(binDirEnv), "orrery"),
		),
		0o700,
	); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(p.root, "config")
	p.env = append(p.env, "XDG_CONFIG_HOME="+config, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	stepReadoptWrite(
		t,
		filepath.Join(config, "orrery", "role-definitions.toml"),
		"[example-peer]\nharness = \"claude\"\n",
	)
}

func (p *deliveryProject) next(t *testing.T, role, cause string) *deliveryPeer {
	t.Helper()
	return p.nextPacket(t, role, cause, 5000)
}

func (p *deliveryProject) nextPacket(t *testing.T, role, cause string, limit int) *deliveryPeer {
	t.Helper()
	guard, stop := waittest.Guard(t)
	defer stop()
	select {
	case c := <-p.requests:
		t.Cleanup(func() { c.Close() })
		peer := &deliveryPeer{conn: c, in: json.NewDecoder(c), out: json.NewEncoder(c), generation: 1}
		if err := peer.in.Decode(peer); err != nil {
			t.Fatal(err)
		}
		matches := strings.Contains(peer.Prompt, cause)
		if p.isDirector(peer.Session) {
			p.turns[peer.Session]++
			if role != "" && role != "Director" || !strings.Contains(peer.Prompt, "You direct Design ") || !matches ||
				len(peer.Prompt) > limit {
				t.Fatalf("unexpected conversation notice %s/%s: %s", role, cause, peer.Prompt)
			}
			return peer
		}
		if role != "" {
			var request struct {
				Message struct{ Content []struct{ Text string } }
			}
			if err := json.Unmarshal([]byte(peer.Prompt), &request); err != nil || len(request.Message.Content) == 0 {
				t.Fatalf("missing provider message: %v", err)
			}
			header := strings.SplitN(request.Message.Content[0].Text, "\n", 4)
			matches = len(header) == 4 && header[0] == "# Role: "+role && strings.HasPrefix(header[2], "Cause: "+cause)
		}
		if !matches || len(peer.Prompt) > limit ||
			strings.Contains(peer.Prompt, "private reasoning") {
			t.Fatalf("unexpected %s/%s brief %s", role, cause, peer.Prompt)
		}
		if peer.Cwd == p.repo || !strings.HasPrefix(peer.Session, "d311beef") {
			t.Fatalf("unscoped peer %+v", peer)
		}
		return peer
	case <-guard:
		t.Fatalf("missing %s for %s", role, cause)
	}
	return nil
}

func (d *deliveryPeer) send(t *testing.T, packet fields) {
	t.Helper()
	if err := d.out.Encode(packet); err != nil {
		t.Fatal(err)
	}
}

func (d *deliveryPeer) run(t *testing.T, packet fields, pass bool) string {
	t.Helper()
	output, passed := d.try(t, packet)
	if passed != pass {
		t.Fatalf("%v passed %t: %s", packet, passed, output)
	}
	return output
}

// try sends one packet and reports whether it succeeded.
func (d *deliveryPeer) try(t *testing.T, packet fields) (string, bool) {
	t.Helper()
	if _, parallel := packet["parallel"]; parallel {
		guard, stop := waittest.Guard(t)
		defer stop()
		done := make(chan struct{})
		defer close(done)
		go func() {
			select {
			case <-guard:
				// Disconnecting also tells the peer to cancel the batch.
				d.conn.Close()
			case <-done:
			}
		}()
	}
	d.send(t, packet)
	var r struct {
		Code   int    `json:"code"`
		Output string `json:"output"`
	}
	if err := d.in.Decode(&r); err != nil {
		t.Fatalf("waiting for reply to %v: %v", packet, err)
	}
	return strings.TrimSpace(r.Output), r.Code == 0
}

func (d *deliveryPeer) act(t *testing.T, id, action string, value any) *v1.ActResponse {
	t.Helper()
	return actResponse(t, d.run(t, d.action(id, action, value), true))
}

// persists repeats an action while the controller asks to repeat it.
func (d *deliveryPeer) persists(t *testing.T, id, action string, value any) *v1.ActResponse {
	t.Helper()
	ticker := time.NewTicker(pollEvery)
	defer ticker.Stop()
	for {
		raw, passed := d.try(t, d.action(id, action, value))
		if passed {
			return actResponse(t, raw)
		}
		if !strings.Contains(raw, "ask again") {
			t.Fatalf("act %s: %s", action, raw)
		}
		<-ticker.C
	}
}

func (d *deliveryPeer) inspectTool() string {
	if !strings.HasPrefix(d.Session, "d311beef") {
		return "delivery_director_inspect"
	}
	return "delivery_inspect"
}

func (d *deliveryPeer) action(id, action string, value any) fields {
	return fields{"tool": "delivery_act", "input": fields{
		"designId": cmp.Or(d.design, "list"), "operationId": id, "generation": d.generation, action: value,
	}}
}

func actResponse(t *testing.T, raw string) *v1.ActResponse {
	t.Helper()
	r := new(v1.ActResponse)
	if err := protojson.Unmarshal([]byte(raw), r); err != nil {
		t.Fatalf("act: %s: %v", raw, err)
	}
	return r
}

func (d *deliveryPeer) finish(t *testing.T, status, summary string) {
	t.Helper()
	d.send(t, fields{"return": fields{"status": status, "summary": summary}})
}

func (p *deliveryProject) inspect(t *testing.T, after int64) *v1.InspectResponse {
	t.Helper()
	code, body := p.request(t, "Inspect", fields{"designId": "list", "afterVersion": fmt.Sprint(after)})
	r := new(v1.InspectResponse)
	if err := protojson.Unmarshal([]byte(body), r); err != nil || code != 200 || r.Design == nil {
		t.Fatalf("owner inspect %d: %s (%v)", code, body, err)
	}
	return r
}

func (p *deliveryProject) until(t *testing.T, ready func(*v1.Design) bool) *v1.Design {
	t.Helper()
	for v := int64(0); ; {
		r := p.inspect(t, v)
		if r.Version <= v {
			t.Fatalf("Inspect after %d did not wait for change", v)
		}
		if ready(r.Design) {
			return r.Design
		}
		v = r.Version
	}
}

func (d *deliveryPeer) notice(t *testing.T, source string, details ...string) {
	t.Helper()
	text := d.run(t, fields{"notice": true}, true)
	for _, detail := range details {
		if !strings.Contains(text, detail) {
			t.Errorf("notice omits %q: %s", detail, text)
		}
	}
	if !strings.Contains(text, source) || !strings.Contains(text, "notice-") {
		t.Fatalf("missing return for %s in %s", source, text)
	}
}

func directorNotified(s *v1.Design) bool {
	return s.DirectorSession != "" && len(s.Notices) > 0 && s.Notices[len(s.Notices)-1].Recipient == s.DirectorSession
}

func (p *deliveryProject) isDirector(session string) bool {
	for _, id := range p.origins {
		if session == id {
			return true
		}
	}
	return false
}
