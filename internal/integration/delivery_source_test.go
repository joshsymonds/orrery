package integration_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	sourceMain   = "refs/heads/main"
	sourceTag    = "refs/tags/v0.2.0"
	exitStopped  = 1
	exitInvalid  = 2
	exitUnknown  = 75
	exitKilled   = -1
	sourcePlanID = "release"
	sourceFlake  = "{ outputs = _: { }; }\n"
)

// sourceRef is one transition of a plan. A nil Expected means the ref is absent.
type sourceRef struct {
	Expected *string `json:"expected"`
	Desired  string  `json:"desired"`
}

type sourcePin struct {
	Version  string `json:"version"`
	Revision string `json:"revision"`
}

// sourceReply holds what the tests read from plans, receipts and inspections.
type sourceReply struct {
	ID                    string               `json:"id"`
	Effect                string               `json:"effect"`
	Refs                  map[string]sourceRef `json:"refs"`
	Revision              string               `json:"revision"`
	Integrated            bool                 `json:"integrated"`
	ChangedSinceCandidate []string             `json:"changedSinceCandidate"`
	Signatures            map[string]string    `json:"signatures"`
	Version               map[string]string    `json:"version"`
	Outcome               string               `json:"outcome"`
	Origin                string               `json:"origin"`
	State                 string               `json:"state"`
	Dispatched            bool                 `json:"dispatched"`
	Observed              map[string]*string   `json:"observed"`
	Reason                string               `json:"reason"`
	Paths                 []string             `json:"paths"`
	Pin                   struct{ From, To sourcePin }
	Current               sourcePin `json:"current"`
	Live                  bool      `json:"live"`
	AtRisk                []string  `json:"atRisk"`
}

// sourceProject is a disposable project: a bare source remote, a bare
// configuration remote that pins it, a contributor's checkout and a test signer.
type sourceProject struct {
	dir, source, config, work, helper string
	signer                            string
	env                               []string
}

func newSourceProject(t *testing.T) *sourceProject {
	t.Helper()
	p := newSourceRemotes(t)
	p.command(t, p.dir, "git", "init", "-q", p.work)
	p.commit(t, p.work, "flake.nix", sourceFlake, "-S")
	p.commit(t, p.work, "list.txt", "one\n", "-S")
	p.seed(t)
	return p
}

// newSourceRemotes has a signer and an approved helper. Nothing is published yet.
func newSourceRemotes(t *testing.T) *sourceProject {
	t.Helper()
	p := &sourceProject{dir: t.TempDir()}
	p.source, p.config = filepath.Join(p.dir, "source.git"), filepath.Join(p.dir, "config.git")
	p.work, p.helper = filepath.Join(p.dir, "work"), filepath.Join(p.dir, "bin", "vada-source")
	home, bin := filepath.Join(p.dir, "home"), filepath.Join(p.dir, "bin")
	for _, dir := range []string{home, bin} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	// Interruptions happen at the push itself: the helper is the parent of its git.
	p.write(t, filepath.Join(bin, "git"), `#!/bin/sh
case " $* " in
*" push "*)
    if [ "$AT_PUSH" = outlive ]; then kill -9 $PPID; sleep 1; exec "`+git+`" "$@" >/dev/null 2>&1; fi
    if [ "$AT_PUSH" = race ]; then "`+git+`" --git-dir "$RACE" update-ref refs/heads/main "$RACE_TO"; fi
    if [ "$AT_PUSH" = kill-before ]; then kill -9 $PPID; exit 1; fi
    "`+git+`" "$@"; code=$?
    if [ "$AT_PUSH" = kill-after ]; then kill -9 $PPID; fi
    if [ "$AT_PUSH" = lose-reply ]; then exit 128; fi
    exit $code ;;
*" ls-remote "*)
    if [ "$AT_PUSH" = outlast ]; then until [ "$(date +%s%3N)" -gt "$OUTLAST" ]; do sleep 0.02; done; fi ;;
esac
exec "`+git+`" "$@"
`, 0o755)
	// The approved copy of the helper stands outside every checkout.
	helper, err := os.ReadFile(filepath.Join("..", "..", ".vada", "helpers", "source", "vada-source"))
	if err != nil {
		t.Fatalf("read the helper: %v", err)
	}
	p.write(t, p.helper, string(helper), 0o755)
	p.env = append(slices.DeleteFunc(os.Environ(), func(v string) bool { return strings.HasPrefix(v, "GIT_") }),
		"HOME="+home, "XDG_CONFIG_HOME="+home, "XDG_CACHE_HOME="+home,
		"GIT_CONFIG_GLOBAL="+filepath.Join(home, "gitconfig"), "GIT_CONFIG_NOSYSTEM=1",
		"PATH="+bin+":"+os.Getenv("PATH"))
	p.signer = p.sshKey(t, "key")
	p.write(t, filepath.Join(home, "gitconfig"), `[user]
    name = Example
    email = signer@example.test
    signingKey = `+filepath.Join(home, "key.pub")+`
[gpg]
    format = ssh
[gpg "ssh"]
    allowedSignersFile = `+filepath.Join(home, "allowed")+`
[init]
    defaultBranch = main
`, 0o600)
	p.bind(t, p.signer)
	return p
}

// sshKey adds a key Git trusts for signatures and returns its fingerprint.
func (p *sourceProject) sshKey(t *testing.T, name string) string {
	t.Helper()
	home := filepath.Join(p.dir, "home")
	key := filepath.Join(home, name)
	p.command(t, p.dir, "ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", key)
	public, err := os.ReadFile(key + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	allowed, err := os.ReadFile(filepath.Join(home, "allowed"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	p.write(t, filepath.Join(home, "allowed"), string(allowed)+"signer@example.test "+string(public), 0o600)
	return strings.Fields(p.command(t, p.dir, "ssh-keygen", "-lf", key+".pub"))[1]
}

// seed publishes the checkout as v0.1.0 and a configuration that pins it, then counts later pushes.
func (p *sourceProject) seed(t *testing.T) {
	t.Helper()
	p.command(t, p.dir, "git", "init", "-q", "--bare", p.source)
	p.command(t, p.dir, "git", "init", "-q", "--bare", p.config)
	p.command(t, p.work, "git", "tag", "-s", "v0.1.0", "-m", "Vada v0.1.0")
	p.command(t, p.work, "git", "push", "-q", p.source, "main", "v0.1.0")
	config := filepath.Join(p.dir, "config")
	p.command(t, p.dir, "git", "init", "-q", config)
	p.write(t, filepath.Join(config, "flake.nix"), `{
  inputs.other.url = "git+file://`+p.source+`?ref=refs/tags/v0.1.0";
  # Pinned to a signed release tag.
  inputs.vada.url = "git+file://`+p.source+`?ref=refs/tags/v0.1.0";
  outputs = { vada, ... }: { installed = vada.rev; };
}
`, 0o644)
	p.command(t, config, "git", "add", ".")
	p.nix(t, "flake", "lock", config)
	p.command(t, config, "git", "add", ".")
	p.command(t, config, "git", "commit", "-q", "-S", "-m", "Pin Vada v0.1.0")
	p.command(t, config, "git", "push", "-q", p.config, "main")
	for _, remote := range []string{p.source, p.config} {
		p.write(t, filepath.Join(remote, "hooks", "post-receive"),
			"#!/bin/sh\necho push >>pushes\ncut -d' ' -f3 >>pushed\n", 0o755)
	}
}

func (p *sourceProject) bind(t *testing.T, signers ...string) {
	t.Helper()
	data, err := json.Marshal(fields{
		"store": filepath.Join(p.dir, "store"), "signers": signers,
		"source": fields{"remote": p.source, "branch": "main"},
		"config": fields{"remote": p.config, "branch": "main", "input": "vada"},
	})
	if err != nil {
		t.Fatal(err)
	}
	p.write(t, filepath.Join(p.dir, "bindings.json"), string(data), 0o600)
}

func (p *sourceProject) write(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

func (p *sourceProject) command(t *testing.T, dir, name string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), name, args...)
	cmd.Dir, cmd.Env = dir, p.env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %q: %v\n%s", name, args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (p *sourceProject) nix(t *testing.T, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "nix",
		append([]string{"--extra-experimental-features", "nix-command flakes"}, args...)...)
	var stderr bytes.Buffer
	cmd.Env, cmd.Stderr = p.env, &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("nix %q: %v\n%s", args, err, stderr.String())
	}
	return strings.TrimSpace(string(out))
}

// commit writes one file and returns the new revision. sign is -S or --no-gpg-sign.
func (p *sourceProject) commit(t *testing.T, dir, name, content, sign string) string {
	t.Helper()
	p.write(t, filepath.Join(dir, name), content, 0o644)
	p.command(t, dir, "git", "add", name)
	p.command(t, dir, "git", "commit", "-q", sign, "-m", "Change "+name)
	return p.command(t, dir, "git", "rev-parse", "HEAD")
}

// elsewhere commits one file on a remote's main as another writer, and pushes it.
func (p *sourceProject) elsewhere(t *testing.T, remote, name, content string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "other")
	p.command(t, p.dir, "git", "clone", "-q", remote, dir)
	revision := p.commit(t, dir, name, content, "-S")
	p.command(t, dir, "git", "push", "-q", "origin", "main")
	return revision
}

// pushes counts the pushes a remote accepted since the seed.
func (p *sourceProject) pushes(t *testing.T, remote string) int {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(remote, "pushes"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return strings.Count(string(data), "push\n")
}

func (p *sourceProject) ref(t *testing.T, remote, name string) string {
	t.Helper()
	return p.command(t, p.dir, "git", "--git-dir", remote, "for-each-ref", "--format=%(objectname)", name)
}

// run calls the approved helper and requires the exit code.
func (p *sourceProject) run(t *testing.T, want int, operation string, request fields, env ...string) sourceReply {
	t.Helper()
	data, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), p.helper, "--bindings", filepath.Join(p.dir, "bindings.json"), operation)
	var stdout, stderr bytes.Buffer
	cmd.Dir, cmd.Env, cmd.Stdin = p.dir, append(slices.Clone(p.env), env...), bytes.NewReader(data)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	if code := cmd.ProcessState.ExitCode(); code != want {
		t.Fatalf("%s %s: exit %d, want %d (%v)\n%s%s", operation, data, code, want, err, &stdout, &stderr)
	}
	var reply sourceReply
	if want == exitKilled {
		return reply
	}
	if err := json.Unmarshal(stdout.Bytes(), &reply); err != nil {
		t.Fatalf("%s returned %q: %v\n%s", operation, &stdout, err, &stderr)
	}
	return reply
}

func (p *sourceProject) release(id, revision string) fields {
	return fields{
		"id": id, "candidate": fields{"repository": p.work, "revision": revision}, "title": "Keep the list",
		"version": fields{"name": "v0.2.0", "reason": "One fix", "decidedBy": "shipper"},
	}
}

// permit is what the controller supplies at dispatch, for exactly this plan.
func permit(plan sourceReply, operation string) fields {
	return fields{"plan": plan.ID, "permit": fields{
		"operation": operation, "effect": plan.Effect, "refs": plan.Refs,
		"notAfter": time.Now().Add(time.Hour).UnixMilli(),
	}}
}

// amend changes part of a request.
func amend(t *testing.T, request fields, part string, change fields) {
	t.Helper()
	inner, ok := request[part].(fields)
	if !ok {
		t.Fatalf("the request has no %s", part)
	}
	maps.Copy(inner, change)
}

// published prepares and publishes a source release, and prepares its pin.
func (p *sourceProject) published(t *testing.T) (sourceReply, sourceReply) {
	t.Helper()
	plan := p.run(t, 0, "source", p.release(sourcePlanID, p.commit(t, p.work, "list.txt", "one\ntwo\n", "-S")))
	p.run(t, 0, "publish", permit(plan, "push"))
	return plan, p.run(t, 0, "pin", fields{"id": "pin", "source": sourcePlanID})
}

// switched performs an ordinary system switch from the current configuration
// head and returns the Vada revision it installs.
func (p *sourceProject) switched(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "config")
	p.command(t, p.dir, "git", "clone", "-q", p.config, dir)
	return p.nix(t, "eval", "--raw", dir+"#installed")
}

func TestDeliverySourceSingleton(t *testing.T) {
	t.Parallel()
	p := newSourceProject(t)
	base := p.ref(t, p.source, sourceMain)
	candidate := p.commit(t, p.work, "list.txt", "one\ntwo\n", "-S")
	p.write(t, filepath.Join(p.work, "draft.txt"), "unfinished\n", 0o644)

	plan := p.run(t, 0, "source", p.release(sourcePlanID, candidate))
	if plan.Revision != candidate || plan.Integrated || len(plan.ChangedSinceCandidate) != 0 {
		t.Fatalf("a signed Candidate on main was not kept as it is: %+v", plan)
	}
	if e := plan.Refs[sourceMain].Expected; e == nil || *e != base || plan.Refs[sourceTag].Expected != nil {
		t.Fatalf("expected state %+v, want main at %s and no tag", plan.Refs, base)
	}
	if plan.Signatures["commit"] != p.signer || plan.Signatures["tag"] != p.signer {
		t.Fatalf("signatures %v, want %s", plan.Signatures, p.signer)
	}
	if plan.Version["reason"] != "One fix" || plan.Version["previous"] != "v0.1.0" {
		t.Fatalf("version decision %v", plan.Version)
	}
	if p.pushes(t, p.source) != 0 || p.ref(t, p.source, sourceTag) != "" {
		t.Fatal("preparing a release wrote to the remote")
	}
	later := "GIT_COMMITTER_DATE=2100000000 +0000" // A new signature would differ.
	if again := p.run(t, 0, "source", p.release(sourcePlanID, candidate), later); !maps.EqualFunc(again.Refs, plan.Refs,
		func(a, b sourceRef) bool { return a.Desired == b.Desired }) {
		t.Fatalf("a repeated preparation signed other objects: %v, then %v", plan.Refs, again.Refs)
	}
	other := p.release(sourcePlanID, candidate)
	other["title"] = "Something else"
	p.run(t, exitStopped, "source", other)

	receipt := p.run(t, 0, "publish", permit(plan, "push"))
	if receipt.Outcome != "confirmed" || receipt.Origin != "written" || !receipt.Dispatched {
		t.Fatalf("receipt %+v", receipt)
	}
	if p.ref(t, p.source, sourceMain) != candidate || p.ref(t, p.source, sourceTag) != plan.Refs[sourceTag].Desired {
		t.Fatal("the remote does not hold the retained commit and tag object")
	}
	subject := p.command(t, p.dir, "git", "--git-dir", p.source, "for-each-ref", "--format=%(subject)", sourceTag)
	if subject != "Vada v0.2.0 — Keep the list" {
		t.Fatalf("unexpected signed tag subject %q", subject)
	}
	if again := p.run(t, 0, "publish", permit(plan, "push-2")); again.Origin != "reconciled" || again.Dispatched {
		t.Fatalf("a repeated publication: %+v", again)
	}

	pin := p.run(t, 0, "pin", fields{"id": "pin", "source": sourcePlanID})
	if pin.Pin.From.Version != "v0.1.0" || pin.Pin.To != (sourcePin{"v0.2.0", candidate}) {
		t.Fatalf("pin %+v", pin.Pin)
	}
	if got := p.switched(t); got != base {
		t.Fatalf("before the pin a switch installs %s, want %s", got, base)
	}
	p.run(t, 0, "publish", permit(pin, "pin"))
	if got := p.switched(t); got != candidate {
		t.Fatalf("after the pin a switch installs %s, want %s", got, candidate)
	}
	changed := p.command(
		t,
		p.dir,
		"git",
		"--git-dir",
		p.config,
		"diff",
		"--numstat",
		"main^",
		"main",
		"--",
		"flake.nix",
	)
	if changed != "1\t1\tflake.nix" {
		t.Fatalf("the pin changed %q", changed)
	}
	if s, c := p.pushes(t, p.source), p.pushes(t, p.config); s != 1 || c != 1 {
		t.Fatalf("%d source pushes and %d pins, want one each", s, c)
	}
	if got := p.command(t, p.work, "git", "status", "--porcelain", "--branch"); got != "## main\n?? draft.txt" {
		t.Fatalf("the contributor's checkout changed: %q", got)
	}
}

// A second Design moves main between preparation and publication.
func TestDeliverySourceMovingMain(t *testing.T) {
	t.Parallel()
	p := newSourceProject(t)
	candidate := p.commit(t, p.work, "list.txt", "one\ntwo\n", "-S")
	first := p.run(t, 0, "source", p.release("first", candidate))
	moved := p.elsewhere(t, p.source, "other.txt", "other\n")

	if r := p.run(t, exitStopped, "publish", permit(first, "one")); r.State != "drifted" || r.Dispatched {
		t.Fatalf("a moved main: %+v", r)
	}
	if got := p.pushes(t, p.source); got != 1 || p.ref(t, p.source, sourceTag) != "" {
		t.Fatalf("%d pushes after the refusal, want only the other Design's", got)
	}
	second := p.run(t, 0, "source", p.release("second", candidate))
	if !second.Integrated || second.Revision == candidate ||
		!slices.Equal(second.ChangedSinceCandidate, []string{"other.txt"}) {
		t.Fatalf("the integration does not show what the Candidate was not checked with: %+v", second)
	}
	parents := p.command(t, p.dir, "git", "--git-dir", filepath.Join(p.dir, "store", "source.git"),
		"show", "-s", "--format=%P", second.Revision)
	if parents != moved+" "+candidate {
		t.Fatalf("parents %q", parents)
	}
	// Acceptance of the first revision authorizes nothing about the second.
	stale := permit(second, "two")
	amend(t, stale, "permit", fields{"refs": first.Refs})
	if r := p.run(t, exitStopped, "publish", stale); r.Dispatched || r.State != "expected" {
		t.Fatalf("a permit for another revision: %+v", r)
	}
	p.run(t, 0, "publish", permit(second, "three"))
	if got := p.pushes(t, p.source); got != 2 {
		t.Fatalf("%d pushes, want the other Design's and one", got)
	}
	// Later work on main does not make the published release look lost.
	p.elsewhere(t, p.source, "later.txt", "later\n")
	if r := p.run(t, 0, "inspect", fields{"plan": "second"}); r.State != "advanced" {
		t.Fatalf("after later work: %+v", r)
	}
	p.elsewhere(t, p.source, "list.txt", "other\n")
	conflicting := p.release("third", p.commit(t, p.work, "list.txt", "one\nthree\n", "-S"))
	amend(t, conflicting, "version", fields{"name": "v0.3.0"})
	if r := p.run(t, exitStopped, "source", conflicting); !slices.Equal(r.Paths, []string{"list.txt"}) {
		t.Fatalf("the conflict does not name its path: %+v", r)
	}
}

func TestDeliverySourceAuthority(t *testing.T) {
	t.Parallel()
	p := newSourceProject(t)
	// The Candidate replaces the helper. The approved copy never runs it.
	p.command(t, p.work, "mkdir", "-p", ".vada/helpers/source")
	candidate := p.commit(t, p.work, ".vada/helpers/source/vada-source",
		"#!/bin/sh\ntouch "+p.dir+"/ran\n", "-S")
	plan := p.run(t, 0, "source", p.release(sourcePlanID, candidate))

	for name, change := range map[string]fields{
		"expired":        {"notAfter": time.Now().Add(-time.Second).UnixMilli()},
		"another effect": {"effect": "pin"},
	} {
		request := permit(plan, name)
		amend(t, request, "permit", change)
		if r := p.run(t, exitStopped, "publish", request); r.Dispatched || r.Outcome != "stopped" {
			t.Errorf("%s permit: %+v", name, r)
		}
	}
	// It is valid when the call is queued and has expired when the write is due.
	late := time.Now().Add(500 * time.Millisecond).UnixMilli()
	queued := permit(plan, "queued")
	amend(t, queued, "permit", fields{"notAfter": late})
	r := p.run(t, exitStopped, "publish", queued, "AT_PUSH=outlast", "OUTLAST="+strconv.FormatInt(late, 10))
	if r.Dispatched || !strings.Contains(r.Reason, "expired") {
		t.Errorf("a permit that expired in the queue: %+v", r)
	}
	missing := permit(plan, "none")
	delete(missing, "permit")
	p.run(t, exitInvalid, "publish", missing)

	p.command(t, p.dir, "git", "--git-dir", p.source, "config", "receive.advertiseAtomic", "false")
	if r := p.run(t, exitStopped, "publish", permit(plan, "partial")); r.State != "expected" {
		t.Errorf("a remote without atomic pushes: %+v", r)
	}
	p.command(t, p.dir, "git", "--git-dir", p.source, "config", "receive.advertiseAtomic", "true")

	// Keys the binding does not name are refused, although Git trusts them.
	p.bind(t, "SHA256:another")
	if r := p.run(t, exitStopped, "publish", permit(plan, "unknown signer")); r.Dispatched {
		t.Errorf("a signer outside the binding: %+v", r)
	}
	p.bind(t, p.signer)
	if got := p.pushes(t, p.source); got != 0 {
		t.Fatalf("%d unauthorized writes", got)
	}
	if _, err := os.Stat(filepath.Join(p.dir, "ran")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the Candidate's helper ran: %v", err)
	}
	p.run(t, 0, "publish", permit(plan, "granted"))
	if got := p.pushes(t, p.source); got != 1 {
		t.Fatalf("%d pushes, want 1", got)
	}

	// An unsigned Candidate is integrated by a signed commit, never published as it is.
	unsigned := p.release("unsigned", p.commit(t, p.work, "list.txt", "one\nthree\n", "--no-gpg-sign"))
	amend(t, unsigned, "version", fields{"name": "v0.3.0"})
	if r := p.run(t, 0, "source", unsigned); !r.Integrated || r.Signatures["commit"] != p.signer ||
		len(r.ChangedSinceCandidate) != 0 {
		t.Errorf("an unsigned Candidate: %+v", r)
	}
}

func TestDeliverySourceInterrupted(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		at     string
		code   int
		pushed int
		origin string
	}{
		"before the write": {"kill-before", exitKilled, 0, "written"},
		"after the write":  {"kill-after", exitKilled, 1, "reconciled"},
		"reply lost":       {"lose-reply", 0, 1, "reconciled"},
		// The push is still under way when a successor starts. The successor waits for it.
		"during the write": {"outlive", exitKilled, 0, "reconciled"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newSourceProject(t)
			plan := p.run(t, 0, "source", p.release(sourcePlanID, p.commit(t, p.work, "list.txt", "one\ntwo\n", "-S")))
			r := p.run(t, c.code, "publish", permit(plan, "a"), "AT_PUSH="+c.at)
			if c.code == 0 && r.Origin != c.origin {
				t.Fatalf("receipt %+v", r)
			}
			if got := p.pushes(t, p.source); got != c.pushed && c.at != "outlive" {
				t.Fatalf("%d source pushes at the interruption, want %d", got, c.pushed)
			}
			r = p.run(t, 0, "publish", permit(plan, "b"))
			if r.Origin != c.origin || r.Dispatched != (c.origin == "written") {
				t.Fatalf("resumed: %+v", r)
			}
			pin := p.run(t, 0, "pin", fields{"id": "pin", "source": sourcePlanID})
			p.run(t, c.code, "publish", permit(pin, "c"), "AT_PUSH="+c.at)
			if r := p.run(t, 0, "publish", permit(pin, "d")); r.Origin != c.origin {
				t.Fatalf("resumed pin: %+v", r)
			}
			if s, n := p.pushes(t, p.source), p.pushes(t, p.config); s != 1 || n != 1 {
				t.Fatalf("%d source pushes and %d pins, want one each", s, n)
			}
			// Somebody took the release back. It is not put there again.
			p.command(t, p.dir, "git", "--git-dir", p.config, "update-ref", sourceMain, *pin.Refs[sourceMain].Expected)
			if r := p.run(t, exitStopped, "publish", permit(pin, "e")); r.Dispatched {
				t.Fatalf("a withdrawn pin: %+v", r)
			}
		})
	}
}

func TestDeliverySourceDrift(t *testing.T) {
	t.Parallel()
	p := newSourceProject(t)
	base := p.ref(t, p.source, sourceMain)
	candidate := p.commit(t, p.work, "list.txt", "one\ntwo\n", "-S")
	plan := p.run(t, 0, "source", p.release(sourcePlanID, candidate))

	p.command(t, p.dir, "git", "--git-dir", p.source, "update-ref", sourceTag, base)
	if r := p.run(t, exitStopped, "publish", permit(plan, "a")); r.State != "drifted" || r.Dispatched {
		t.Errorf("a conflicting tag: %+v", r)
	}
	if r := p.run(t, exitStopped, "source", p.release("again", candidate)); !strings.Contains(r.Reason, "v0.2.0") {
		t.Errorf("a version in use: %+v", r)
	}
	p.command(t, p.dir, "git", "--git-dir", p.source, "update-ref", "-d", sourceTag)

	p.command(t, p.work, "git", "push", "-q", p.source, candidate+":"+sourceMain)
	if r := p.run(t, exitStopped, "publish", permit(plan, "b")); r.State != "partial" || r.Dispatched {
		t.Errorf("main without its tag: %+v", r)
	}
	if r := p.run(t, exitStopped, "pin", fields{"id": "early", "source": sourcePlanID}); r.State != "partial" {
		t.Errorf("a pin of a release that is half there: %+v", r)
	}
	if got := p.pushes(t, p.source); got != 1 {
		t.Fatalf("%d pushes, want only the other writer's", got)
	}
	p.command(t, p.dir, "git", "--git-dir", p.source, "update-ref", sourceMain, base)
	// Main moves back after the last look. Only the comparison at the write itself can see that.
	r := p.run(t, exitStopped, "publish", permit(plan, "race"), "AT_PUSH=race", "RACE="+p.source, "RACE_TO="+base+"^")
	if r.State != "drifted" || !r.Dispatched || p.pushes(t, p.source) != 1 || p.ref(t, p.source, sourceTag) != "" {
		t.Errorf("a write that lost a race: %+v", r)
	}
	p.command(t, p.dir, "git", "--git-dir", p.source, "update-ref", sourceMain, base)
	p.run(t, 0, "publish", permit(plan, "c"))

	// An unrelated configuration change stops the pin and leaves the source release alone.
	pin := p.run(t, 0, "pin", fields{"id": "pin", "source": sourcePlanID})
	head := p.elsewhere(t, p.config, "host.nix", "{ }\n")
	if r := p.run(t, exitStopped, "publish", permit(pin, "d")); r.State != "drifted" || r.Dispatched {
		t.Errorf("a changed configuration: %+v", r)
	}
	if r := p.run(t, 0, "inspect", fields{"plan": sourcePlanID}); r.State != "published" {
		t.Errorf("the source release: %+v", r)
	}
	again := p.run(t, 0, "pin", fields{"id": "pin-2", "source": sourcePlanID})
	if e := again.Refs[sourceMain].Expected; e == nil || *e != head {
		t.Fatalf("the new pin expects %v, want %s", e, head)
	}
	p.run(t, 0, "publish", permit(again, "e"))
	if got := p.pushes(t, p.config); got != 2 {
		t.Fatalf("%d configuration pushes, want the other writer's and one", got)
	}
	// An unreachable remote is unknown, not a verdict.
	if err := os.Rename(p.config, p.config+".away"); err != nil {
		t.Fatal(err)
	}
	p.run(t, exitUnknown, "publish", permit(again, "f"))
	p.run(t, exitUnknown, "inspect", fields{"plan": "pin-2"})
}

func TestDeliverySourceReversal(t *testing.T) {
	t.Parallel()
	p := newSourceProject(t)
	previous := p.ref(t, p.source, sourceMain)
	plan, pin := p.published(t)
	p.run(t, 0, "publish", permit(pin, "pin"))

	// The canary runs the new version and fails. The controller still runs the old one.
	hosts := fields{"plan": "pin", "hosts": fields{"canary": plan.Revision, "controller": previous, "laptop": nil}}
	atRisk := []string{"controller", "laptop"}
	if r := p.run(t, 0, "inspect", hosts); !r.Live || !slices.Equal(r.AtRisk, atRisk) {
		t.Fatalf("hosts at risk: %+v, want %v", r, atRisk)
	}
	if got := p.switched(t); got != plan.Revision {
		t.Fatalf("a switch from the published pin installs %s", got)
	}
	// Somebody else's configuration change must survive the reversal.
	p.elsewhere(t, p.config, "host.nix", "{ }\n")
	reversal := p.run(t, 0, "reversal", fields{"id": "back", "pin": "pin", "reason": "The canary failed"})

	// The permit for the pin does not cover taking it back.
	unauthorized := permit(reversal, "x")
	amend(t, unauthorized, "permit", fields{"effect": "pin"})
	p.run(t, exitStopped, "publish", unauthorized)
	if r := p.run(t, 0, "inspect", hosts); !r.Live || !slices.Equal(r.AtRisk, atRisk) {
		t.Fatalf("without authority the warning went away: %+v", r)
	}
	if got := p.pushes(t, p.config); got != 2 {
		t.Fatalf("%d configuration pushes before the reversal, want 2", got)
	}

	p.run(t, 0, "publish", permit(reversal, "back"))
	r := p.run(t, 0, "inspect", hosts)
	if r.Live || len(r.AtRisk) != 0 || r.Current != (sourcePin{"v0.1.0", previous}) {
		t.Fatalf("after the reversal: %+v", r)
	}
	if got := p.switched(t); got != previous {
		t.Fatalf("after the reversal a switch installs %s, want %s", got, previous)
	}
	log := p.command(t, p.dir, "git", "--git-dir", p.config, "log", "--format=%s", "main")
	want := "Unpin Vada v0.2.0\nChange host.nix\nPin Vada v0.2.0\nPin Vada v0.1.0"
	if log != want {
		t.Fatalf("configuration history\n%s\nwant\n%s", log, want)
	}
	if got := p.ref(t, p.source, sourceTag); got != plan.Refs[sourceTag].Desired {
		t.Fatalf("the reversal touched the source release: %s", got)
	}
	if r := p.run(t, exitStopped, "reversal", fields{"id": "twice", "pin": "pin", "reason": "Again"}); r.Reason == "" {
		t.Fatalf("a pin that is gone was reversed again: %+v", r)
	}
}

// Vada's releases are signed with OpenPGP, whose verification output differs.
func TestDeliverySourceOpenPGP(t *testing.T) {
	t.Parallel()
	p := newSourceProject(t)
	home := filepath.Join(p.dir, "gnupg")
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	p.env = append(p.env, "GNUPGHOME="+home)
	t.Cleanup(func() {
		cmd := exec.Command("gpgconf", "--kill", "all")
		cmd.Env = p.env
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("stop the test's agent: %v\n%s", err, out)
		}
	})
	p.command(t, p.dir, "gpg", "--batch", "--quiet", "--passphrase", "", "--quick-generate-key",
		"Example <signer@example.test>", "ed25519", "sign")
	var fingerprint string
	for line := range strings.Lines(p.command(t, p.dir, "gpg", "--list-keys", "--with-colons")) {
		if rest, ok := strings.CutPrefix(line, "fpr:"); ok {
			fingerprint = strings.Trim(rest, ":\n")
		}
	}
	p.command(t, p.dir, "git", "config", "--global", "gpg.format", "openpgp")
	p.command(t, p.dir, "git", "config", "--global", "user.signingKey", fingerprint)
	p.bind(t, fingerprint)
	plan := p.run(t, 0, "source", p.release(sourcePlanID, p.commit(t, p.work, "list.txt", "one\ntwo\n", "-S")))
	if plan.Signatures["commit"] != fingerprint || plan.Signatures["tag"] != fingerprint || plan.Integrated {
		t.Fatalf("plan %+v, want signatures of %s", plan, fingerprint)
	}
	p.run(t, 0, "publish", permit(plan, "push"))
}
