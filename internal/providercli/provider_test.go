package providercli

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	fleet "github.com/joshsymonds/vada/internal/gen/vada/fleet/v1"
)

func TestQuotas(t *testing.T) {
	q := new(fleet.ProviderQuota)
	if err := googleQuota(
		q,
		[]byte(
			`{"command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","buckets":[{"window":"5h","remaining_fraction":0.75,"reset_time":"1970-01-01T00:00:00Z"}]},{"name":"Claude and GPT models","buckets":[{"window":"weekly","remaining_fraction":1,"reset_time":"2026-12-27T17:03:55Z"}]}]}}}`,
		),
	); err != nil {
		t.Fatal(err)
	}
	if len(q.Windows) != 2 || *q.Windows[0].Used != 0.25 || q.Windows[0].ResetAt != nil ||
		q.Windows[1].ResetAt == nil ||
		*q.Windows[1].Used != 0 {
		t.Fatal(q)
	}
	q = new(fleet.ProviderQuota)
	if err := museQuota(
		q,
		[]byte(`{"allowance":null,"reason":"server_sent_no_usage"}`),
	); err != nil || len(q.Windows) != 2 ||
		q.Windows[0].Used != nil {
		t.Fatalf("%v %v", q, err)
	}
	q = new(fleet.ProviderQuota)
	if err := museQuota(
		q,
		[]byte(`{"allowance":{"window":{"usedPercent":8,"resetsAtMs":1797804984000},"weekly":{"usedPercent":0}}}`),
	); err != nil || *q.Windows[0].Used != .08 || *q.Windows[0].ResetAt != 1797804984 ||
		*q.Windows[1].Used != 0 {
		t.Fatalf("%v %v", q, err)
	}
	for _, bad := range []string{`{}`, `{"allowance":{"window":{}}}`, `{"allowance":{"window":{"usedPercent":108}}}`} {
		if museQuota(new(fleet.ProviderQuota), []byte(bad)) == nil {
			t.Fatal(bad)
		}
	}
}

func TestQueueAndInterrupt(t *testing.T) {
	for _, h := range []string{"muse", "antigravity"} {
		t.Run(h, func(t *testing.T) {
			var in, out bytes.Buffer
			b := bridge{
				Config: Config{Provider: Provider{Harness: h}},
				thread: "thread",
				active: "running",
				turn:   "t",
				in:     json.NewEncoder(&in),
				out:    json.NewEncoder(&out),
			}
			for _, s := range []string{`{"type":"user","uuid":"pending","message":{"content":[{"text":"never send"}]}}`, `{"type":"control_request","request_id":"cancel","request":{"subtype":"cancel_async_message","message_uuid":"pending"}}`, `{"type":"control_request","request_id":"stop","request":{"subtype":"interrupt"}}`} {
				var c command
				if err := json.Unmarshal([]byte(s), &c); err != nil {
					t.Fatal(err)
				}
				if err := b.handle(c); err != nil {
					t.Fatal(err)
				}
			}
			if err := b.finish("completed"); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out.String(), `"cancelled":true`) ||
				!strings.Contains(out.String(), `"subtype":"interrupted"`) ||
				strings.Contains(in.String(), "never send") ||
				b.active != "" {
				t.Fatalf("in=%s out=%s", in.String(), out.String())
			}
		})
	}
}

func TestMCPBinaryWireName(t *testing.T) {
	const path = "/bin/vada"
	var cfg Config
	if err := json.Unmarshal([]byte(`{"vada":"/bin/vada"}`), &cfg); err != nil || cfg.MCPBinary != path {
		t.Fatalf("Vada command decoded to %q, %v", cfg.MCPBinary, err)
	}
	data, err := json.Marshal(cfg)
	if err != nil || !bytes.Contains(data, []byte(`"vada":"/bin/vada"`)) {
		t.Fatalf("missing vada command field in %s, %v", data, err)
	}
}

func TestReadOnlyWorkspace(t *testing.T) {
	if _, err := exec.LookPath(bubblewrap()); err != nil {
		t.Skip("requires Linux bubblewrap")
	}
	home, dir, tmp := t.TempDir(), t.TempDir(), t.TempDir()
	script := filepath.Join(home, "agy")
	if err := os.WriteFile(
		script,
		[]byte("#!/bin/sh\nset -e\necho good > \"$HOME/state\"\nif touch forbidden; then exit 1; fi\n"),
		0700,
	); err != nil {
		t.Fatal(err)
	}
	c := Config{
		Provider:  Provider{Harness: "antigravity", Home: home, Binary: script},
		MCPBinary: script,
		Session:   "reader",
		ReadOnly:  true,
		Dir:       dir,
	}
	if err := c.Check(); err != nil {
		t.Fatal(err)
	}
	cmd, err := c.command(t.Context(), tmp)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("command: %s: %v", out, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "forbidden")); !os.IsNotExist(err) {
		t.Fatal("workspace write allowed")
	}
	if err := os.Mkdir(filepath.Join(dir, ".agents"), 0700); err != nil {
		t.Fatal(err)
	}
	if c.Check() == nil {
		t.Fatal("unmanaged workspace accepted")
	}
}

func TestInferencePartialReports(t *testing.T) {
	for _, h := range []string{"muse", "antigravity"} {
		var out bytes.Buffer
		b := bridge{
			Config: Config{Provider: Provider{Harness: h}},
			model:  "model",
			thread: "thread",
			turn:   "t",
			active: "write",
			out:    json.NewEncoder(&out),
		}
		var err error
		if h == "muse" {
			err = b.museEvent(
				packet{
					Method: "session/tokenUsage",
					Params: json.RawMessage(
						`{"sessionId":"thread","turnId":"t","viewCursor":"cursor","usage":{"inputTokens":5}}`,
					),
				},
			)
		} else {
			err = b.googleResult(json.RawMessage(`{"stopReason":"end_turn","usage":{"inputTokens":5}}`))
		}
		if err != nil || !strings.Contains(out.String(), `"missingOutput":true`) {
			t.Errorf("%s omitted output: %s, %v", h, out.String(), err)
		}
	}
}

func TestInterruptQueuedSuccessor(t *testing.T) {
	for _, h := range []string{"muse", "antigravity"} {
		t.Run(h, func(t *testing.T) {
			var in, out bytes.Buffer
			b := bridge{Config: Config{Provider: Provider{Harness: h}}, thread: "thread",
				in: json.NewEncoder(&in), out: json.NewEncoder(&out)}
			for _, id := range []string{"goal", "ordinary"} {
				var c command
				raw := `{"type":"user","uuid":"` + id + `","message":{"content":[{"text":"work"}]}}`
				if err := json.Unmarshal([]byte(raw), &c); err != nil {
					t.Fatal(err)
				}
				if err := b.handle(c); err != nil {
					t.Fatal(err)
				}
			}
			var stop command
			raw := `{"type":"control_request","request":{"subtype":"interrupt","message_uuid":"goal"}}`
			if err := json.Unmarshal([]byte(raw), &stop); err != nil {
				t.Fatal(err)
			}
			// A stalled Goal can be interrupted even with another write queued.
			if err := b.handle(stop); err != nil || !b.cancel || len(b.pending) != 1 {
				t.Fatalf("current: cancel=%t pending=%d err=%v", b.cancel, len(b.pending), err)
			}
			if h == "muse" {
				receipt := packet{ID: json.RawMessage("4"), Result: json.RawMessage(`{"turnId":"first"}`)}
				if err := b.reply(receipt); err != nil || !strings.Contains(in.String(), `"turnId":"first"`) {
					t.Fatalf("stalled turn was not interrupted: %s, %v", in.String(), err)
				}
			} else if !strings.Contains(in.String(), "session/cancel") {
				t.Fatalf("missing cancel in %s", in.String())
			}
			if err := b.finish(completed); err != nil {
				t.Fatal(err)
			}
			in.Reset()
			// The provider completion wins the select against a late control.
			if err := b.handle(stop); err != nil {
				t.Fatal(err)
			}
			if h == "muse" {
				receipt := packet{ID: json.RawMessage("4"), Result: json.RawMessage(`{"turnId":"next"}`)}
				if err := b.reply(receipt); err != nil {
					t.Fatal(err)
				}
			}
			if b.active != "ordinary" || b.cancel || in.Len() != 0 {
				t.Fatalf("late control reached %s: cancel=%t input=%s", b.active, b.cancel, in.String())
			}
			if !strings.Contains(out.String(), `"targetedInterrupt":true`) {
				t.Fatal("bridge did not advertise targeted interrupts for replay")
			}
		})
	}
}
