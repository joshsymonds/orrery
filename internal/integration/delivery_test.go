package integration_test

import (
	"bytes"
	"cmp"
	"encoding/json"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

type deliveryProject struct {
	*engineFixture
	requests           chan net.Conn
	origins            map[string]string
	turns              map[string]int
	legacy             bool
	bounded            bool
	extra              string
	artifact           string // "list" when empty
	repo, target, base string
}

func (p *deliveryProject) git(t *testing.T, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = p.repo
	cmd.Env = append(
		slices.Clone(p.env),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=Example",
		"GIT_AUTHOR_EMAIL=author@example.test",
		"GIT_COMMITTER_NAME=Example",
		"GIT_COMMITTER_EMAIL=author@example.test",
	)
	b, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, b)
	}
	return strings.TrimSpace(string(b))
}

// newPeerProject gives a parallel test a session directory and a scripted provider.
func newPeerProject(t *testing.T) *deliveryProject {
	t.Helper()
	f := newEngineFixture(t)
	p := &deliveryProject{
		engineFixture: f,
		repo:          f.homeSessionDir(t),
	}
	t.Cleanup(func() { p.awaitWorkers(t) })
	p.script(t)
	return p
}

func newDeliveryProject(t *testing.T) *deliveryProject {
	t.Helper()
	t.Parallel()
	p := newPeerProject(t)
	p.target = filepath.Join(p.root, "home", "installed")
	p.git(t, "init", "-q", "-b", "main")
	p.git(t, "config", "--local", "orrery.environment", "host")
	for file, script := range map[string]string{
		"list":  "echo \"[${1:-null}]\"",
		"check": "echo check >>" + filepath.Join(p.root, "checks") + "\n" + `test "$(./list)" = '[]' && test "$(./list 3)" = '[3]'`,
	} {
		if err := os.WriteFile(filepath.Join(p.repo, file), []byte("#!"+p.shell+"\n"+script+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	p.git(t, "add", ".")
	p.git(t, "commit", "-qm", "Initial CLI")
	p.base = p.git(t, "rev-parse", "HEAD")
	return p
}

func (p *deliveryProject) request(t *testing.T, method string, input any) (int, string) {
	t.Helper()
	if a, ok := input.(fields); ok && !p.legacy && method == "Agree" && a["expectedGeneration"] == nil &&
		a["directorSession"] == nil {
		if p.origins == nil {
			p.origins = make(map[string]string)
			p.turns = make(map[string]int)
		}
		id, _ := a["designId"].(string)
		if p.origins[id] == "" {
			d := p.conversation(t, "Direct the delivery of this project.")
			p.origins[id] = d.Session
			p.turns[d.Session] = 1
			d.send(t, fields{"prose": "Ready for agreement"})
			p.waitForHistory(t, d.Session, turnDone)
		}
		agreement := maps.Clone(a)
		agreement["directorSession"] = p.origins[id]
		input = agreement
	}
	b, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(
		t.Context(),
		http.MethodPost,
		"http://localhost/orrery.engine.v1.Delivery/"+method,
		bytes.NewReader(b),
	)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Connect-Protocol-Version", "1")
	res, err := p.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, string(body)
}

func (p *deliveryProject) agreement() map[string]any {
	return map[string]any{
		"operationId":    "agree-list",
		"singleReviewer": !p.bounded,
		"designId":       "list",
		"intent":         "Render lists as JSON",
		"repository":     p.repo,
		"base":           p.base,

		"blueprints": []map[string]string{
			{"id": "empty", "expected": "list prints []"},
			{"id": "populated", "expected": "list 3 prints [3]"},
		},
		"profiles": map[string]string{
			"Director":    "example-peer",
			"Engineer":    "example-peer",
			"Implementer": "example-peer",
			"Reviewer":    "example-peer",
			"Shipper":     "example-peer",
		},
		"authorizeWork": true,
		"destinations":  strings.Fields(p.target + " " + p.extra),
		"artifact":      cmp.Or(p.artifact, "list"),
	}
}

func (p *deliveryProject) agree(t *testing.T) {
	t.Helper()
	a := p.agreement()
	if p.legacy {
		delete(a, "singleReviewer")
		a["checks"] = []string{"./check"}
	}
	code, body := p.request(t, "Agree", a)
	if code != http.StatusOK {
		t.Fatalf("authorized agreement should notify Director, got HTTP %d %s", code, body)
	}
	var result struct {
		DesignID   string `json:"designId"`
		Generation string `json:"generation"`
	}
	if err := json.Unmarshal(
		[]byte(body),
		&result,
	); err != nil || result.DesignID != "list" ||
		result.Generation != "1" {
		t.Fatalf("agreement identity: %s (%v)", body, err)
	}
}

func TestDeliveryJ1(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	p.journey(t)
	if trees := p.git(t, "worktree", "list", "--porcelain"); strings.Contains(trees, "/delivery/") {
		t.Error("clean private delivery worktrees left behind", trees)
	}
	before := p.inspect(t, 0)
	installed, err := os.Stat(p.target)
	if err != nil {
		t.Fatal(err)
	}
	wantExit(t, daemon.stop(t), 0)
	p.git(t, "commit", "--allow-empty", "-qm", "branch moved")
	driver := newClockDriver(t)
	p.env = clockEnv(p.env, driver)
	daemon = p.startOrreryd(t, true)
	p.agree(t)
	if err := driver.Advance(24 * time.Hour); err != nil {
		t.Fatal(err)
	}
	after := p.inspect(t, 0)
	if before.Version != after.Version || len(after.Design.Invocations) != 3 || len(p.requests) != 0 {
		t.Fatalf("closed Design woke up: %v", after)
	}
	for file, count := range map[string]int{"launches": 4, "turns": 6} {
		data, readErr := os.ReadFile(filepath.Join(p.root, file))
		if readErr != nil ||
			len(
				slices.DeleteFunc(strings.Fields(string(data)), func(id string) bool { return id == "unattributed" }),
			) != count {
			t.Fatalf("%s %q, expected %d: %v", file, data, count, readErr)
		}
	}
	again, err := os.Stat(p.target)
	if err != nil || !os.SameFile(installed, again) {
		t.Fatal("installation replaced after Delivered")
	}
	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryJ10Replay(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	p.agree(t)
	wantExit(t, daemon.stop(t), 0)
	daemon = p.startOrreryd(t, true)
	p.agree(t)
	changed := p.agreement()
	changed["intent"] = "Replace the agreement"
	code, body := p.request(t, "Agree", changed)
	if code != http.StatusConflict || !strings.Contains(body, "operation") {
		t.Fatalf("conflict must explain reuse, got %d %s", code, body)
	}
	wantExit(t, daemon.stop(t), 0)
}

func TestDeliveryJ10NoSelfCommission(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	code, body := p.request(t, "Act", map[string]any{
		"designId": "list", "generation": "1", "operationId": "spoof",
		"commission": map[string]any{"id": "change", "objective": "Run without grant", "blueprints": []string{"empty"}},
	})
	if code != http.StatusForbidden {
		t.Fatalf("unattributed commission should be refused, got %d %s", code, body)
	}
	wantExit(t, daemon.stop(t), 0)
}

// A stopped daemon can leave an independent worker finishing a receipt.
// After every controller has stopped, join those workers before the engine
// fixture removes the temporary database and command directories.
func (p *deliveryProject) awaitWorkers(t *testing.T) {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(p.root, "state", "orrery", "delivery", "commands", "*", "lock"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		f, err := os.Open(filepath.Clean(path))
		if err != nil {
			t.Error(err)
			continue
		}
		if err = unix.Flock(int(f.Fd()), unix.LOCK_EX); err != nil {
			t.Error(err)
		}
		if err = f.Close(); err != nil {
			t.Error(err)
		}
	}
}
