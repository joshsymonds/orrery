package holder_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/engine/codex"
	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/roles"
)

func TestUsageSourcesHolderPrivacy(t *testing.T) {
	const init = `{"id":"codex:initialize","method":"initialize","params":{"clientInfo":{"name":"orrery","version":"1.0.0+quota.1"}}}` + "\n"
	const boot = "{\"id\":\"codex:initialize\",\"result\":{}}\n{\"id\":\"codex:thread\",\"result\":{}}\n"
	const ordinary = "  { \"method\": \"item/agentMessage/delta\", \"params\": {\"delta\":\"hello\"} }\r\n"
	const quota = `{"method":"account/rateLimits/updated","params":{"rateLimits":{"primary":{"usedPercent":25},"planType":"private-plan"}}}` + "\n"
	const changed = `{"method":"account/updated","params":{"workspaceName":"private-name"}}` + "\n"
	const prefix = `{"id":"orrery:account:1",`
	const result = `"result":{"account":{"type":"chatgpt","email":"private-marker","workspaceName":"private-name"},"userId":"private-id"`
	const routing = `,"workspaceRouting":{"chatgptAccountId":"private-scope"}}}`
	for _, tc := range []struct {
		name, response string
		verified       bool
	}{
		{"Chunked", prefix + strings.Repeat(" ", holder.ChunkBytes) + result + routing, true},
		{"Missing", prefix + result + `}}`, false},
		{"Malformed", prefix + result, false},
		{"MixedEnvelope", `{"method":"warning",` + result + routing, false},
		{"Ambiguous", prefix + `"id":"codex:thread",` + result + routing, false},
		{"Error", prefix + `"error":{"code":-1,"message":"private-message","data":"private-data"}}`, false},
		{"WrongType", prefix + `"result":{"account":"private-data"}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The child waits for a real request. The long reply spans multiple
			// reads; adjacent ordinary CRLF bytes must survive unmodified.
			const script = `set -eu
IFS= read -r hello
case "$hello" in *'"experimentalApi":true'*) ;; *) exit 1;; esac
printf '%s' "$1"
IFS= read -r request
case "$request" in *'"method":"account/read"'*'"refreshToken":false'*) ;; *) exit 2;; esac
printf '%s\n' "$2"
printf '%s' "$3"
printf 'private-diagnostic' >&2`
			stream := runMetadataChild(
				t,
				init,
				&codex.AccountMetadata{},
				script,
				boot,
				tc.response,
				ordinary+quota+changed+quota,
			)
			if !strings.HasPrefix(stream, boot+ordinary) || strings.Contains(stream, "private-") ||
				strings.Contains(stream, "orrery:account:") {
				t.Fatal("raw private material or damaged adjacent frames in spool")
			}
			frames := strings.Split(strings.TrimPrefix(stream, boot+ordinary), "\n")
			if len(frames) != 3 || frames[2] != "" {
				t.Fatal("unexpected forwarded frames")
			}
			for i, frame := range frames[:2] {
				var got struct {
					Key    session.QuotaKey `json:"orreryQuota"`
					Method string           `json:"method"`
				}
				if err := json.Unmarshal([]byte(frame), &got); err != nil {
					t.Fatal(err)
				}
				var want session.QuotaKey
				if tc.verified && i == 0 {
					want = session.CodexQuotaKey("private-id", "private-scope")
				}
				if got.Key != want || got.Method != "account/rateLimits/updated" ||
					!strings.Contains(frame, `"usedPercent":25`) {
					t.Fatal("bad sanitized observation or scope survived invalidation")
				}
			}
		})
	}
	t.Run("NativeLaunch", nativeMetadataLaunch)
	t.Run("Passthrough", func(t *testing.T) {
		input := ordinary + prefix + result + routing + "\nnot-json\npartial"
		if got := runMetadataChild(t, "", nil, `printf '%s' "$1"`, input); got != input {
			t.Fatal("non-Codex bytes changed")
		}
	})
}

func runMetadataChild(t *testing.T, hello string, filter holder.CodexMetadata, script string, args ...string) string {
	t.Helper()
	spool, err := holder.NewSpool(t.TempDir(), holder.SpoolConfig{})
	if err != nil {
		t.Fatal(err)
	}
	defer spool.Close()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	child, err := holder.StartChild(holder.ChildConfig{
		Path: sh, Args: append([]string{"-c", script, "offline"}, args...), CodexMetadata: filter,
	}, spool)
	if err != nil {
		t.Fatal(err)
	}
	if hello != "" {
		if err = child.Write([]byte(hello)); err != nil {
			child.Stop()
			<-child.Done()
			t.Fatal(err)
		}
	}
	exit := child.Exit(holder.ReasonExited)
	if exit.Code != 0 || exit.Stderr != "" || exit.Stdout != "" || exit.StdoutEnd != spool.End() {
		t.Fatalf("unexpected exit, diagnostics or offset: code %d", exit.Code)
	}
	buf := make([]byte, spool.End())
	if n, readErr := spool.ReadAt(buf, 0); readErr != nil || n != len(buf) {
		t.Fatalf("spool read %d: %v", n, readErr)
	}
	return string(buf)
}

// A holder socket path must fit sun_path even with a long subtest name.
func metadataRoot() (string, error) {
	return os.MkdirTemp("", "offline")
}

// Exercise the environment offer, actual holder binary and controller together.
// No credential file is needed: the only provider here is the offline responder.
func nativeMetadataLaunch(t *testing.T) {
	root, err := metadataRoot()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := os.RemoveAll(root); err != nil {
			t.Error(err)
		}
	}()
	script, err := filepath.Abs("../holderhost/testdata/codex.py")
	if err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(root, "codex")
	if err = os.WriteFile(program, []byte("#!/bin/sh\nexec python3 -I \""+script+"\" \"$@\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	local := holderhost.NewLocal(holderhost.LocalConfig{
		StateDir: root, Codex: program, Socket: filepath.Join(root, "socket"),
		Environ: []string{"HOME=" + t.TempDir(), "PATH=" + os.Getenv("PATH")},
	})
	attached, err := local.Launch(t.Context(), holderhost.Spec{
		Harness: roles.HarnessCodex, Session: "offline", Model: "fixture", Dir: t.TempDir(), ReadOnly: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := attached.Stop(); err != nil {
			t.Error(err)
		}
	}()
	for line := range attached.Lines() {
		for _, ev := range line.Events {
			switch reading := ev.(type) {
			case session.Started:
			case session.RateLimit:
				if reading.QuotaKey != session.CodexQuotaKey("offline-user", "offline-workspace") {
					t.Fatal("launch did not bind account evidence")
				}
				return
			default:
				t.Fatalf("unexpected forwarded event: %T", ev)
			}
		}
	}
	t.Fatal("no sanitized observation")
}
