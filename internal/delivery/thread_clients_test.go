//go:build roleclients

package delivery

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	public "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// Run from scripts/in-devenv with go test -tags=roleclients ./internal/delivery -run TestRoleClients -count=1 -v.
// All identity headers terminate on the ephemeral loopback server in threadClients.
func TestRoleClients(t *testing.T) {
	y := newSerialYard(t)
	id := threadHold(t, y)
	other := newSerialYard(t)
	other.Controller = y.Controller
	other.agree()
	other.design("second", other.commit(other.base, map[string]string{"list": shippedList}), other.to("app"))
	other.tell("second", "demo", &v1.ShippingInstruction{Hold: true, Text: "Wait for independent signoff"})
	untouched := y.state("second").version
	before := y.state("list").version
	web, _, _ := threadClients(t, y, true)
	env := []string{
		"ORRERY_TEST_URL=" + web.origin,
		"ORRERY_TEST_REPOSITORY_ID=" + projectLocation{dir: y.repo}.key(),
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
	android := func(method, file, want string) {
		t.Helper()
		out := run(
			"nix",
			"develop",
			".#android",
			"-c",
			"gradle",
			"-p",
			"android",
			"testDebugUnitTest",
			"--tests",
			"*RoleJourneyTest."+method,
		)
		snapshot, readErr := os.ReadFile("../../android/app/build/outputs/role-journey/" + file + ".json")
		if readErr != nil || !strings.Contains(out, method+" PASSED") || !strings.Contains(string(snapshot), id) ||
			!strings.Contains(string(snapshot), want) {
			t.Fatalf("Android %s: %v\n%s\n%s", method, readErr, out, snapshot)
		}
		t.Logf("Android %s PASSED\n%s", method, snapshot)
	}
	android("beforeElectron", "held", "Wait for demo")
	t.Log(run("web/desktop-test/roles.sh", "ask"))
	turns, err := y.db.ServiceTurns(t.Context(), id)
	if err != nil || len(turns) != 1 || !strings.Contains(turns[0].Reply, "Wait for demo") ||
		y.state("list").version != before {
		t.Fatal("inquiry changed queue or lost reason", turns, err)
	}
	t.Log(run("web/desktop-test/roles.sh", "lift"))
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
	second, err := y.db.ServiceTurns(t.Context(), projectLocation{dir: other.repo}.threadID())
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
