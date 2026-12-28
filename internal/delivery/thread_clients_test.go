//go:build roleclients

package delivery

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	public "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// Run all Android reads in one pinned shell, with web dependencies from devenv.
// scripts/in-devenv -c 'nix develop .#android -c go test -tags=roleclients ./internal/delivery -run ^TestRoleClients$ -count=1 -v'
// All identity headers terminate on the ephemeral loopback server in threadClients.
func TestRoleClients(t *testing.T) {
	y := newSerialYard(t)
	remoteThreadRows(t, y, store.EngineAdd{ID: "child", Host: "worker", Dir: remoteChild})
	web, _, sender := threadClients(t, y, true)
	target := projectLocation{"worker", remoteChild}
	id := oneProject(t, web, target, 1)
	earlyID := id
	var independent projectLocation
	androidOutput := t.TempDir()
	env := []string{
		"ORRERY_TEST_URL=" + web.origin,
		"ORRERY_TEST_REPOSITORY_ID=" + target.key(),
		"ORRERY_TEST_ANDROID_OUTPUT=" + androidOutput,
		"ORRERY_TEST_SHIPPER_BUNDLE=" + filepath.Join(t.TempDir(), "shipper.cjs"),
	}
	run := func(program string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), program, args...)
		cmd.Dir = "../.."
		cmd.Env = append(os.Environ(), env...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %v\n%s", program, args, err, out)
		}
		return string(out)
	}
	type item struct{ Kind, Text, Client, PromptID string }
	var expected []item
	runAndroid := func(method, file string) []byte {
		t.Helper()
		out := run("gradle", "-p", "android", "testDebugUnitTest", "--rerun", "--tests", "*RoleJourneyTest."+method)
		// A skipped test also exits successfully. Require this run's own output.
		data, err := os.ReadFile(filepath.Join(androidOutput, file))
		if err != nil {
			t.Fatalf("Android %s: %v\n%s", method, err, out)
		}
		return data
	}
	android := func(method, file, status string) {
		t.Helper()
		snapshot := runAndroid(method, file+".json")
		var view struct {
			Target  string
			Threads map[string]struct {
				ID, Status string
				History    []item
			}
		}
		if err := json.Unmarshal(snapshot, &view); err != nil {
			t.Fatal(err)
		}
		a, b := view.Threads[target.key()], view.Threads[independent.key()]
		if len(view.Threads) != 2 || view.Target != target.key() || a.ID != id || !slices.Equal(a.History, expected) ||
			b.ID != independent.threadID() || !strings.Contains(b.Status, "Wait for independent signoff") ||
			len(b.History) != 0 || (status == "" && !strings.Contains(a.Status, "Wait for demo")) ||
			(status != "" && a.Status != status) {
			t.Fatalf(
				"Android %s: expected %v on %s and independent hold on %s, got %s",
				method,
				expected,
				id,
				independent.threadID(),
				snapshot,
			)
		}
		t.Logf("Android %s PASSED\n%s", method, snapshot)
	}
	electron := func(phase, text string) string {
		t.Helper()
		out := run("web/desktop-test/roles.sh", phase)
		var seen struct{ ThreadID, PromptID, Reply, Status string }
		if err := json.Unmarshal(
			[]byte(out),
			&seen,
		); err != nil || seen.ThreadID != id || seen.PromptID == "" ||
			seen.Reply == "" || seen.Status == "" {
			t.Fatalf("Electron %s: %v %s", phase, err, out)
		}
		expected = append(
			expected,
			item{Kind: "prompt", Text: text, Client: "orrery web", PromptID: seen.PromptID},
			item{Kind: "reply", Text: seen.Reply, PromptID: seen.PromptID},
		)
		t.Log(out)
		return seen.Status
	}
	electron("early", "Can I ship yet?")
	remoteRoots(t, y, map[string]string{remoteRepo: remoteRepo})
	oneProject(t, web, projectLocation{"worker", remoteRepo}, 1)
	id = threadHold(t, y)
	mapRemoteThread(t, y)
	oneProject(t, web, localProject(y.repo), 3)
	other := independentProject(t, y)
	other.tell("second", "demo", &v1.ShippingInstruction{Hold: true, Text: "Wait for independent signoff"})
	untouched := y.state("second").version
	before := y.state("list").version
	target, independent = projectLocation{dir: y.repo}, projectLocation{dir: other.repo}

	restart := func() {
		t.Helper()
		sender.Close()
		y.Controller = y.restarted()
		y.ShipperChat = chatScript(shipDiscussion)
		web, _, sender = threadClients(t, y, true)
		env[0] = "ORRERY_TEST_URL=" + web.origin
		env[1] = "ORRERY_TEST_REPOSITORY_ID=" + target.key()
	}
	restart()
	retryThreadSend(t, y, web, expected[0].PromptID)
	env = append(env, "ORRERY_TEST_EARLY_PROMPT="+expected[0].PromptID, "ORRERY_TEST_EARLY_ID="+earlyID)
	android("beforeElectron", "held", "")
	electron("ask", "Why is publication held?")
	turns, err := y.db.ServiceTurns(t.Context(), id)
	if err != nil || len(turns) != 1 || !strings.Contains(turns[0].Reply, "Wait for demo") ||
		y.state("list").version != before {
		t.Fatal("inquiry changed queue or lost reason", turns, err)
	}
	restart()
	lifted := electron("lift", "lift that one")
	turns, err = y.db.ServiceTurns(t.Context(), id)
	if err != nil || len(turns) != 2 || !strings.Contains(turns[1].Reply, "Lifted hold list/demo") {
		t.Fatal("missing withdrawal", turns, err)
	}
	retryThreadSend(t, y, web, turns[1].ID)
	after := y.state("list")
	if len(after.Instructions) != 2 || after.Instructions[1].Withdraw != "list/demo" || after.version != before+1 ||
		y.state("second").version != untouched {
		t.Fatal(after.Instructions, after.version, before)
	}
	second, err := y.db.ServiceTurns(t.Context(), independent.threadID())
	if err != nil || len(second) != 0 {
		t.Fatal(second, err)
	}
	t.Logf(
		"Inquiry unchanged at version %d, one withdrawal through retry at %d, independent queue unchanged at %d with empty history",
		before,
		after.version,
		untouched,
	)

	// Both clients keep their actual first snapshot in memory. Between watches
	// the fixture records a second claim on B, with no change to either queue.
	detach := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "expected POST", http.StatusMethodNotAllowed)
			return
		}
		if err := y.change(r.Context(), "second", func(s *state) bool {
			s.Invocations[0].Host = "worker"
			s.Invocations[0].Workspace = remoteRepo
			return true
		}); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer detach.Close()
	env = append(
		env,
		"ORRERY_TEST_DETACH="+detach.URL,
		"ORRERY_TEST_REMOTE="+(projectLocation{"worker", remoteRepo}).key(),
	)
	android("afterElectron", "lifted", lifted)
	resumed, err := os.ReadFile(filepath.Join(androidOutput, "detached"))
	if err != nil || string(resumed) != earlyID {
		t.Fatalf("Android resumed %q, want %q: %v", resumed, earlyID, err)
	}
	t.Log("Android resumed", earlyID)
	y.edit("second", func(s *state) { s.Invocations[0].Host = ""; s.Invocations[0].Workspace = "" })
	desktop := run("web/desktop-test/roles.sh", "detach")
	if !strings.Contains(desktop, "Electron resumed "+earlyID+" after") {
		t.Fatal(desktop)
	}
	t.Log(desktop)
	if y.state("list").version != after.version || len(y.state("second").Instructions) != 1 {
		t.Fatal("reading changed holds")
	}
	retryThreadSend(t, y, web, expected[0].PromptID)
	remote, err := y.db.ServiceTurns(t.Context(), earlyID)
	if err != nil || len(remote) != 1 || remote[0].ID != expected[0].PromptID || remote[0].Reply != expected[1].Text {
		t.Fatal(remote, err)
	}
}

func retryThreadSend(t *testing.T, y *yard, web threadClient, id string) {
	t.Helper()
	saved, err := y.db.ClientMessage(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	m := new(public.ClientMessage)
	if err = proto.Unmarshal(saved.Body, m); err != nil {
		t.Fatal(err)
	}
	req := connect.NewRequest(&public.InboxSendRequest{Message: m})
	web.headers(req)
	if _, err = web.inbox.Send(t.Context(), req); err != nil {
		t.Fatal(err)
	}
}
