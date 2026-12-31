package integration_test

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

// The ordinary suite rehearses replacement with its own build. For a release
// rehearsal pass an independent predecessor package (see .vada/delivery.md).
func TestConversationAfterUpgrade(t *testing.T) {
	p := newDeliveryProject(t)
	previous := os.Getenv("DELIVERY_PREVIOUS_PACKAGE")
	if previous == "" {
		previous = filepath.Join(p.root, "prior")
		if err := os.Mkdir(previous, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(os.Getenv(binDirEnv), filepath.Join(previous, "bin")); err != nil {
			t.Fatal(err)
		}
	} else if !filepath.IsAbs(previous) {
		t.Fatal("DELIVERY_PREVIOUS_PACKAGE must be an absolute path")
	}
	f := &probeFleet{
		deliveryProject: p,
		packages:        map[string]string{priorBuild: previous, shippedBuild: filepath.Join(p.root, "next")},
		args: []string{"-L", p.server, "--host", testHost, "--socket", p.socket, "--claude", p.fakeClaude,
			"--sessions", "--session-shell", p.shell},
	}
	stepReadoptWrite(t, filepath.Join(p.root, "config", "vada", "role-definitions.toml"),
		"[example-peer]\nharness = \"claude\"\n[astra-high]\nharness = \"claude\"\n")
	f.startController(t, priorBuild)
	f.upgradeController(t)
	f.conversationRelease(t, false)
	f.conversationRelease(t, true)
	f.stopController(t)
}

// Only the bootstrap Design uses the predecessor's private control. Its
// accepted manifest pins the exact binaries the Shipper is to install.
func (f *probeFleet) upgradeController(t *testing.T) {
	t.Helper()
	const id = "bootstrap"
	a := f.agreement()
	a["designId"], a["publication"], a["audience"] = id, "PUBLICATION_REQUIRED", "test controller"
	a["intent"] = "Upgrade the isolated controller and node"
	a["blueprints"] = []fields{{"id": "install", "expected": "Both processes run the accepted binaries"}}
	delete(a, "artifact")
	delete(a, "destinations")
	f.agreed(t, a)
	if code, body := f.deliveryProject.request(t, "Control", fields{
		"designId":    id,
		"generation":  "1",
		"operationId": "upgrade",
		"shipping": fields{
			"mandate": true,
			"text":    "Install this accepted controller and node in the test installation.",
		},
	}); code != 200 {
		t.Fatal(code, body)
	}
	d := f.role(t, id, "Director", "agreement")
	d.act(t, "commission", "commission", fields{"id": "package", "objective": "Pin release binaries",
		"blueprints": []string{"install"}, "owned": []string{"manifest"}, "target": "Released"})
	d.finish(t, "done", "Commissioned")
	bin := os.Getenv(binDirEnv)
	rev := f.accepted(t, f.role(t, id, "Engineer", "commission"),
		"(cd "+quoted(bin)+" && sha256sum vada vadad) >manifest")
	ship := f.role(t, id, "Shipper", "discover")
	f.admitUpgrade(t, ship, "service:controller")
	next := filepath.Join(f.packages[shippedBuild], "bin")
	install := upgradeCapture(t, ship, "install", false,
		`mkdir -p "$1"; cp "$2/vada" "$2/vadad" "$1"; manifest=$PWD/manifest; cd "$1"; sha256sum -c "$manifest"`,
		next, bin)
	if !slices.Equal(install.Attempt.DeliveryMandates, []string{id + "/upgrade"}) ||
		install.Observation.Revision != rev {
		t.Fatal("installation was not bound to the accepted manifest and bootstrap authority", install)
	}
	f.stopController(t)
	f.startController(t, shippedBuild)
	upgradeCapture(
		t,
		ship,
		"running",
		true,
		`manifest=$PWD/manifest; cd "$1"; sha256sum -c "$manifest"; test vadad -ef "/proc/$2/exe"; test vada -ef "/proc/$3/exe"`,
		next,
		fmt.Sprint(f.controller.cmd.Process.Pid),
		fmt.Sprint(f.local.cmd.Process.Pid),
	)
	confirmUpgrade(t, ship, "service:controller", "running")
	ship.finish(t, "released", "Running controller and node match the accepted manifest")
	d = f.role(t, id, "Director", "released")
	d.act(
		t,
		"done",
		"fulfill",
		fields{"releases": []string{id + "-candidate"}, "explanation": "Verified installed binaries"},
	)
	d.finish(t, "done", "Delivered")
	f.await(t, id, func(s *v1.Design) bool { return s.Delivered != nil })
	t.Log("bootstrap verified", rev)
}

func (f *probeFleet) admitUpgrade(t *testing.T, ship *deliveryPeer, target string) {
	t.Helper()
	ship.upgradeAction(
		t,
		"resolve",
		"audience",
		fields{"members": []fields{{"target": target, "state": "AUDIENCE_STATE_REQUIRED"}},
			"source": "disposable installation"},
	)
	ship.notice(t, "Release admitted")
	if releases := f.design(t, ship.design).Releases; len(releases) != 1 || releases[0].Batch == "" {
		t.Fatal("admission notice without a bound batch", releases)
	}
}

func (ship *deliveryPeer) upgradeAction(t *testing.T, id, action string, input fields) {
	t.Helper()
	ship.run(t, fields{"mcp": "delivery_act", "input": ship.action(id, action, input)["input"]}, true)
}

func upgradeCapture(
	t *testing.T,
	ship *deliveryPeer,
	id string,
	read bool,
	script string,
	args ...string,
) *v1.RunCommandResponse {
	t.Helper()
	r := ship.runMCPCommand(t, fields{
		"operationId": id,
		"argv":        append([]string{"sh", "-ec", script, "upgrade"}, args...),
		"readback":    read,
		"await":       true,
	})
	if r.OperationId != id || r.Attempt == nil || r.Observation == nil || r.ExitCode == nil || *r.ExitCode != 0 {
		t.Fatal(id, r)
	}
	return r
}

func confirmUpgrade(t *testing.T, ship *deliveryPeer, target, observation string) {
	t.Helper()
	ship.upgradeAction(t, "confirm", "confirm", fields{"destination": target, "observation": observation,
		"explanation": "Read back the exact installed build", "health": "healthy"})
}

// From here each Design gets one ordinary owner message. Both go through
// independent Review. Only the second is owed to the disposable service.
func (f *probeFleet) conversationRelease(t *testing.T, publish bool) {
	t.Helper()
	id, words, target := "control", "Fix the list and stop at acceptance.", "Accepted"
	if publish {
		id, words, target = "list", "Fix the list and ship it through the test Git remote to the test service.", "Released"
	}
	d := f.conversation(t, words)
	a := f.proposal(id, "START", words)
	a["publication"] = "PUBLICATION_ACCEPTANCE_ONLY"
	if publish {
		a["publication"], a["audience"] = "PUBLICATION_REQUIRED", "test service"
	}
	if receipt := submitDesigns(t, d, a); !strings.Contains(receipt, "EXECUTION_INTENT_ACTIVE") {
		t.Fatal(receipt)
	}
	d.design, d.generation = id, 1
	d.run(t, fields{"notice": true}, true)
	d.act(t, "commission", "commission", fields{"id": "render", "objective": "Repair empty list",
		"blueprints": []string{"empty"}, "owned": []string{"list"}, "target": target})
	e := f.role(t, id, "Engineer", "commission")
	rev := e.commit(t, repairList)
	e.act(t, "submit", "submit", fields{"id": "fixed"})
	e.finish(t, "ready", "Repaired")
	for _, r := range wave(t, f.deliveryProject, rev) {
		r.finish(t, "done", "No gaps")
	}
	f.next(t, "Reviewer", "materiality").finish(t, "done", "Conforms")
	f.await(t, id, func(s *v1.Design) bool {
		return len(s.Reviews) == 1 && s.Reviews[0].Conclusion == v1.Conclusion_CONCLUSION_ACCEPTED
	})
	if !publish {
		d.act(t, "done", "fulfill", fields{"explanation": "Acceptance only"})
		s := f.design(t, id)
		if s.Delivered == nil || len(s.Releases) != 0 || len(s.Grants) != 0 || s.Agreements[0].DelegateDelivery ||
			slices.ContainsFunc(s.Invocations, func(i *v1.Invocation) bool { return i.Role == "Shipper" }) {
			t.Fatal("acceptance-only control", s)
		}
		t.Log("control accepted without publication", rev)
		return
	}
	ship := f.role(t, id, "Shipper", "discover")
	inspect := upgradeCapture(t, ship, "source", true, "git rev-parse HEAD")
	if strings.TrimSpace(inspect.Observation.Evidence.Text) != rev ||
		!slices.Equal(inspect.Attempt.GetDeliveryMandates(), []string{"list/record-list"}) {
		t.Fatal("START did not authorize discovery on the accepted revision", inspect)
	}
	f.admitUpgrade(t, ship, "service:list")
	f.rolloutList(t, ship, rev)
	ship.finish(t, "released", "Installed list")
	// Confirmation can mark the Release before the Shipper has returned.
	if s := f.returned(t, ship.Session); len(s.Releases) != 1 || !s.Releases[0].Released {
		t.Fatal("Shipper returned without releasing the list", s.Releases)
	}
	d.act(t, "done", "fulfill", fields{"releases": []string{"fixed"}, "explanation": "Verified list"})
	if s := f.design(t, id); s.Delivered == nil || !s.Scope.GetReleased() || len(s.Scope.Outstanding) != 0 {
		t.Fatal("missing fulfillment after confirmed rollout", s)
	}
}

func (f *probeFleet) rolloutList(t *testing.T, ship *deliveryPeer, rev string) {
	t.Helper()
	remote := filepath.Join(f.root, "published.git")
	f.git(t, "init", "-q", "--bare", "-b", "main", remote)
	writes := filepath.Join(f.root, "writes")
	const push = `echo push >>"$2"; git push "$1" HEAD:refs/heads/main`
	r := upgradeCapture(t, ship, "push", false, push, remote, writes)
	if r.Observation.Revision != rev || !slices.Equal(r.Attempt.DeliveryMandates, []string{"list/record-list"}) {
		t.Fatal("unexpected publication inputs", r)
	}
	killVadad(t, f.controller)
	f.local.stop(t)
	f.startController(t, shippedBuild)
	if s := f.inspect(t, 0).Design; len(s.Releases) != 1 || s.Releases[0].Released || s.Delivered != nil ||
		len(s.Scope.GetMembers()) != 1 || s.Scope.Members[0].Member.Target != "service:list" ||
		!slices.Contains(s.Scope.Members[0].Awaits, "fixed") || len(s.Scope.Outstanding) == 0 {
		t.Fatal("interruption dropped the outstanding destination", s)
	}
	replay := upgradeCapture(t, ship, "push", false, push, remote, writes)
	if replay.Observation.Id != r.Observation.Id || f.lines(t, "writes") != 1 ||
		f.git(t, "--git-dir", remote, "rev-parse", "main") != rev {
		t.Fatal("repeated or incorrect push")
	}
	upgradeCapture(t, ship, "activate", false, `git clone -q "$1" "$2"`, remote, f.target)
	readback := upgradeCapture(
		t,
		ship,
		"verify",
		true,
		`cd "$1"; git rev-parse HEAD; ./list; ./list 3`,
		f.target,
	)
	if got := strings.TrimSpace(readback.Observation.Evidence.Text); got != rev+"\n[]\n[3]" {
		t.Fatalf("installed list on %s produced %q", rev, got)
	}
	confirmUpgrade(t, ship, "service:list", "verify")
	t.Log("one push, resumed and verified", rev)
}
