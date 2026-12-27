//go:build roleclients

package delivery

import (
	"encoding/json"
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
)

// Run both Android reads in one pinned shell, with web dependencies from devenv.
// scripts/in-devenv -c 'nix develop .#android -c go test -tags=roleclients ./internal/delivery -run ^TestRoleClients$ -count=1 -v'
// All identity headers terminate on the ephemeral loopback server in threadClients.
func TestRoleClients(t *testing.T) {
	y := newSerialYard(t)
	id := threadHold(t, y)
	other := &yard{Controller: y.Controller, t: t, dir: t.TempDir()}
	other.repo = other.target("repo")
	y.git("clone", "-q", y.repo, other.repo)
	other.git("config", "--local", "orrery.environment", "host")
	other.policy = map[string]any{"stages": []any{other.stage("local", "app")}}
	other.agree()
	other.design("second", other.commit(other.base, map[string]string{"list": shippedList}), other.to("app"))
	other.tell("second", "demo", &v1.ShippingInstruction{Hold: true, Text: "Wait for independent signoff"})
	untouched := y.state("second").version
	before := y.state("list").version
	target, independent := projectLocation{dir: y.repo}, projectLocation{dir: other.repo}
	web, _, _ := threadClients(t, y, true)
	env := []string{
		"ORRERY_TEST_URL=" + web.origin,
		"ORRERY_TEST_REPOSITORY_ID=" + target.key(),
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
	android := func(method, file, want string) {
		t.Helper()
		out := run(
			"gradle",
			"-p",
			"android",
			"testDebugUnitTest",
			"--tests",
			"*RoleJourneyTest."+method,
		)
		snapshot, readErr := os.ReadFile("../../android/app/build/outputs/role-journey/" + file + ".json")
		if readErr != nil || !strings.Contains(out, method+" PASSED") {
			t.Fatalf("Android %s: %v\n%s", method, readErr, out)
		}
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
		if view.Target != target.key() || a.ID != id || !slices.Equal(a.History, expected) ||
			b.ID != independent.threadID() || !strings.Contains(b.Status, "Wait for independent signoff") ||
			len(b.History) != 0 || !strings.Contains(string(snapshot), want) {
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
	bundle := filepath.Join(t.TempDir(), "shipper.cjs")
	run("web/desktop-test/roles.sh", "bundle", bundle)
	electron := func(phase, text string) {
		t.Helper()
		out := run("node", bundle, phase)
		var seen struct{ ThreadID, PromptID, Reply string }
		if err := json.Unmarshal(
			[]byte(out),
			&seen,
		); err != nil || seen.ThreadID != id || seen.PromptID == "" ||
			seen.Reply == "" {
			t.Fatalf("Electron %s: %v %s", phase, err, out)
		}
		expected = append(
			expected,
			item{Kind: "prompt", Text: text, Client: "orrery web", PromptID: seen.PromptID},
			item{Kind: "reply", Text: seen.Reply},
		)
		t.Log(out)
	}
	android("beforeElectron", "held", "Wait for demo")
	electron("ask", "Why is publication held?")
	turns, err := y.db.ServiceTurns(t.Context(), id)
	if err != nil || len(turns) != 1 || !strings.Contains(turns[0].Reply, "Wait for demo") ||
		y.state("list").version != before {
		t.Fatal("inquiry changed queue or lost reason", turns, err)
	}
	electron("lift", "lift that one")
	turns, err = y.db.ServiceTurns(t.Context(), id)
	if err != nil || len(turns) != 2 || !strings.Contains(turns[1].Reply, "Lifted hold list/demo") {
		t.Fatal("missing withdrawal", turns, err)
	}
	retryThreadSend(t, y, web, turns[1].ID)
	android("afterElectron", "lifted", "Lifted hold list/demo")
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
