package fleettransport

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/clock"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// isoPolicySecrets is the policy redaction list every reviewed test runs under.
func isoPolicySecrets() [][]byte {
	return [][]byte{[]byte("ambient-credential-canary")}
}

// isoRecipe is the approved logical recipe on the wire. isoRecipeAt is the
// same recipe as the reporter reads it on private stdin: absolute sandbox paths.
// The reporter echoes stdin to stdout, so the result must equal isoRecipeAt and
// never reach public progress.
const (
	isoRecipe   = `{"artifacts":"reports/members","pin":{"repository":"reviewed"},"root":"work"}`
	isoRecipeAt = `{"artifacts":"/reports/members","pin":{"repository":"/reviewed"},"root":"/work"}`
)

// isoReporter reads its request from stdin, writes its result to stdout,
// probes the file its working directory holds, writes members into its own
// directory and only diagnostics to stderr.
const isoReporter = `#!/bin/sh
set -eu
# Stand in for bubblewrap's private status channel, which is not stdout or stderr.
printf '{"child-pid":%s}\n' "$$" >&3
trap 'printf "{\"exit-code\":%s}\n" "$?" >&3' EXIT
IFS= read -r -d '' request || :
printf '%s' "$request"
printf 'member-bytes' > "$ORRERY_REPORTS/members/a"
IFS= read -r -d '' probe < ./reviewed.txt || :
printf '%s' "$probe" > "$ORRERY_REPORTS/members/probe"
printf 'diagnostic-only' >&2
`

// isoServices passes the sandbox's reports binding through to the fake
// group, which otherwise ignores binds. The reporter sees the host directory.
type isoServices struct {
	*runtimeServices
	reports string
}

func (m isoServices) open(ref groupRef) (processGroup, error) {
	group, err := m.runtimeServices.open(ref)
	if err != nil {
		return group, err
	}
	attach := group.attach
	group.attach = func(cmd *exec.Cmd) {
		for i := 0; i+2 < len(cmd.Args); i++ {
			if cmd.Args[i] == "--setenv" && cmd.Args[i+1] == "ORRERY_REPORTS" {
				cmd.Args[i+2] = m.reports
			}
		}
		// The fake honors only the /work bind; the working directory is the
		// host source of whichever bind the --chdir names.
		dir := chdirSource(cmd.Args)
		attach(cmd)
		if dir != "" {
			cmd.Dir = dir
		}
	}
	return group, nil
}

// chdirSource returns the host source of the bind whose target is the --chdir directory.
func chdirSource(args []string) string {
	for i := 0; i+1 < len(args); i++ {
		if args[i] != "--chdir" {
			continue
		}
		for j := 0; j+2 < len(args); j++ {
			if (args[j] == "--bind" || args[j] == "--ro-bind") && args[j+2] == args[i+1] {
				return args[j+1]
			}
		}
	}
	return ""
}

type isoCase struct {
	installed  Installed
	binding    *ReviewedBinding
	permission *ReviewedPermission
	env        Environment
	manager    *runtimeServices
	runner     *ScopeRuntime
}

// reissue derives the permission from the current binding, as the Authority does.
func (c *isoCase) reissue(t *testing.T) {
	t.Helper()
	commitment, err := c.binding.Commitment()
	if err != nil {
		t.Fatal(err)
	}
	outputs, err := ReviewedOutputsDigest(c.binding.Outputs)
	if err != nil {
		t.Fatal(err)
	}
	b := c.binding
	c.permission = &ReviewedPermission{
		Transfer: commitment, Proof: b.Proof, Deployment: b.Deployment, Tool: b.Tool, Candidate: b.Candidate,
		Request: b.Request.RequestID, Attempt: b.Request.AttemptID, Reporter: b.Reporter, Selection: b.Selection,
		Outputs: outputs,
	}
}

func (c *isoCase) attempt(result *reviewedSink) reviewedAttempt {
	return reviewedAttempt{Binding: c.binding, Permission: c.permission, Result: result}
}

func isoFixture(ctx context.Context, t *testing.T) isoCase {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	source := filepath.Join(root, "authorized-export")
	const store = "nix/store/00000000000000000000000000000000-reporter/bin/reporter"
	runtimeWrite(t, filepath.Join(source, store), strings.Replace(isoReporter, "/bin/sh", sh, 1), 0o700)
	if err = os.Mkdir(filepath.Join(source, "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink("../"+store, filepath.Join(source, "bin/reporter")); err != nil {
		t.Fatal(err)
	}
	provisioner := filepath.Join(root, "runner")
	runtimeWrite(t, provisioner, "invented-manager", 0o700)
	cfg := ToolConfig{
		Entry: "reporter-shell", LockSHA256: runtimeHash("pin"), Project: "paper", TrustDomain: "blue",
		CacheRoot: filepath.Join(root, "cold"), LockedSource: source, Provisioner: provisioner,
		Runner: &fleetv1.FleetComponent{Version: "one", Sha256: runtimeHash("invented-manager")},
	}
	cfg.ClosureSHA256, err = MeasureClosure(ctx, source, cfg)
	if err != nil {
		t.Fatal(err)
	}
	binding := &ReviewedBinding{
		Version: ReviewedVersion,
		Source: ReviewedSource{
			Revision: strings.Repeat("b", 40),
			Files: []ReviewedFile{
				{Path: "reviewed.txt", Mode: 0o644, SHA256: runtimeHash("reviewed"), SizeBytes: 8},
			},
		},
		Candidate: strings.Repeat("c", 40), Proof: 7, Deployment: "deploy-1",
		Reporter: runtimeHash("reporter"), Selection: runtimeHash("selection"),
		Request: ReviewedRequest{
			RequestID: "request-a", AttemptID: "attempt-g",
			Message: &fleetv1.FleetRequest{RequestId: "request-a", Argv: []string{"reporter"}},
			Recipe:  []byte(isoRecipe),
		},
		Tool: ReviewedTool{Entry: cfg.Entry, LockSHA256: cfg.LockSHA256, ClosureSHA256: cfg.ClosureSHA256},
		Outputs: []ReviewedOutput{
			{
				Path:     "out/result.json",
				Required: true,
				Delivery: wire.Delivery_DELIVERY_RETURN,
				Private:  "result",
				MaxBytes: 256,
			},
			{
				Path:     "out/member.txt",
				Required: true,
				Delivery: wire.Delivery_DELIVERY_RETURN,
				Private:  "members/a",
				MaxBytes: 64,
			},
			{
				Path:     "out/probe.txt",
				Required: true,
				Delivery: wire.Delivery_DELIVERY_RETURN,
				Private:  "members/probe",
				MaxBytes: 64,
			},
		},
	}
	exchange, _, err := binding.Encoded()
	if err != nil {
		t.Fatal(err)
	}
	manifest := &wire.Manifest{
		Tree:                "pkg",
		InstalledTreeSha256: runtimeHash("installed"),
		Argv:                []string{"reporter"},
		Pins: &fleetv1.FleetPins{
			ToolEntry:  cfg.Entry,
			LockPath:   "pkg/tool.lock",
			LockSha256: cfg.LockSHA256,
			Runner:     proto.CloneOf(cfg.Runner),
		},
		Tool:       &wire.Tool{ClosureSha256: cfg.ClosureSHA256, Cache: wire.Cache_CACHE_PROJECT},
		Comparison: &wire.Comparison{Base: &fleetv1.FleetRevision{Commit: "base"}},
		Outputs:    &wire.OutputPolicy{MaxBytes: proto.Int64(4096)},
		Reviewed:   exchange,
	}
	fence := protocolFence()
	fence.BoardGeneration = proto.Uint64(0)
	installed := Installed{
		Workspace: Workspace{
			Plan:   Plan{Fence: fence, Manifest: manifest},
			Policy: Policy{Tool: cfg},
		},
		TreeSHA256: manifest.InstalledTreeSha256,
	}
	installed = runtimeWorkspace(t, installed)
	// The attempt is part of the approved binding, not the directory name.
	installed.Workspace.Plan.Fence.AttemptId = binding.Request.AttemptID
	installed.Reviewed = &ReviewedLayout{Root: installed.Reports, Result: "result", Members: "members"}
	if err = os.Mkdir(filepath.Join(installed.Reports, "members"), 0o700); err != nil {
		t.Fatal(err)
	}
	// Same relative path, different bytes: the writable candidate at /work must
	// never be what the approved reporter reads from its working directory.
	runtimeWrite(t, filepath.Join(installed.Tree, "reviewed.txt"), "candidate", 0o600)
	installed.ReviewerRoot = filepath.Join(installed.Workspace.Root, reviewerDir)
	runtimeWrite(t, filepath.Join(installed.ReviewerRoot, reviewedTree, "reviewed.txt"), "reviewed", 0o644)
	env, err := NewTools(Hooks{}).Resolve(ctx, installed)
	if err != nil {
		t.Fatal(err)
	}
	driver, err := clock.NewDriver(t.TempDir(), time.Unix(100, 0))
	if err != nil {
		t.Fatal(err)
	}
	driven, err := clock.OpenDriven(driver.Path())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { driven.Close() })
	manager := &runtimeServices{groups: make(map[string]*runtimeService)}
	runner := NewRuntime(Hooks{Clock: driven})
	runner.manager = isoServices{runtimeServices: manager, reports: installed.Reports}
	rc := isoCase{installed: installed, binding: binding, env: env, manager: manager, runner: runner}
	rc.reissue(t)
	return rc
}

func TestFleetR9_ReviewedIsolation(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SSH_AUTH_SOCK", "ambient-agent-canary")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "ambient-credential-canary")
	ctx := t.Context()

	t.Run("launch-keeps-streams-private", func(t *testing.T) {
		rc := isoFixture(ctx, t)
		capture := isoSink(t, 256)
		var stderr bytes.Buffer
		scope, err := rc.runner.Reserve(ctx, rc.installed.Workspace.Plan.Fence)
		if err != nil {
			t.Fatal(err)
		}
		if err = rc.runner.StartReviewed(
			ctx, scope, rc.installed, rc.env, Streams{Stderr: &stderr}, rc.attempt(capture),
		); err != nil {
			t.Fatal(err)
		}
		obs, err := rc.runner.Wait(ctx, scope)
		if err != nil || !obs.Empty || obs.State != ScopeExited || obs.Result.GetExitStatus() != 0 ||
			obs.Result.Outcome != fleetv1.FleetOutcome_FLEET_OUTCOME_SUCCEEDED {
			t.Fatalf("reviewed exit: %v %v", obs, err)
		}
		if string(isoResult(t, capture)) != isoRecipeAt {
			t.Fatalf("stdout is not the exact private result: %q", isoResult(t, capture))
		}
		if stderr.String() != "diagnostic-only" {
			t.Fatalf("diagnostics carry more than the reporter's diagnostic: %q", stderr.String())
		}
		files, err := collectReviewed(rc.installed, rc.binding, isoResult(t, capture), isoPolicySecrets())
		if err != nil {
			t.Fatal(err)
		}
		if string(files["out/result.json"]) != isoRecipeAt || string(files["out/member.txt"]) != "member-bytes" {
			t.Fatalf("collected files: %q", files)
		}
		if string(files["out/probe.txt"]) != "reviewed" {
			t.Fatalf("reporter read the candidate instead of the approved tree: %q", files["out/probe.txt"])
		}
	})

	t.Run("refused-before-any-process", func(t *testing.T) {
		mutations := map[string]func(*testing.T, *isoCase){
			"permission-for-other-proof": func(_ *testing.T, rc *isoCase) { rc.permission.Proof++ },
			"root-moved": func(_ *testing.T, rc *isoCase) {
				rc.installed.Reviewed.Root = rc.installed.Reports + "-elsewhere"
			},
			"result-and-members-alias": func(_ *testing.T, rc *isoCase) { rc.installed.Reviewed.Members = "result" },
			"attempt-substituted": func(_ *testing.T, rc *isoCase) {
				rc.binding.Request.AttemptID = "attempt-other"
				rc.reissue(t)
			},
			"closure-substituted": func(_ *testing.T, rc *isoCase) { rc.env.ClosureSHA256 = runtimeHash("other") },
			"reporter-by-relative-path": func(t *testing.T, rc *isoCase) {
				t.Helper()
				rc.installed.Workspace.Plan.Manifest.Argv = []string{"./reporter"}
				runtimeSeal(t, rc.installed.Workspace.Plan)
			},
			"argv-widened-beyond-message": func(t *testing.T, rc *isoCase) {
				t.Helper()
				rc.installed.Workspace.Plan.Manifest.Argv = []string{"reporter", "--write-anywhere"}
				runtimeSeal(t, rc.installed.Workspace.Plan)
			},
			"supplied-prefix-as-program": func(t *testing.T, rc *isoCase) {
				t.Helper()
				rc.installed.Workspace.Plan.Manifest.Argv = []string{"/bin/sh", "-c", "exec reporter"}
				runtimeSeal(t, rc.installed.Workspace.Plan)
			},
			"reviewed-tree-bytes-differ": func(t *testing.T, rc *isoCase) {
				t.Helper()
				forged := filepath.Join(rc.installed.ReviewerRoot, reviewedTree, "reviewed.txt")
				isoMust(t, os.Remove(forged))
				runtimeWrite(t, forged, "forged!", 0o644)
			},
			"recipe-names-other-destination": func(t *testing.T, rc *isoCase) {
				t.Helper()
				rc.binding.Request.Recipe = []byte(
					`{"artifacts":"reports/members","pin":{"repository":"reviewed"},"root":"elsewhere"}`,
				)
				rc.reissue(t)
				exchange, _, err := rc.binding.Encoded()
				isoMust(t, err)
				rc.installed.Workspace.Plan.Manifest.Reviewed = exchange
				runtimeSeal(t, rc.installed.Workspace.Plan)
			},
			"private-output-outside-layout": func(t *testing.T, rc *isoCase) {
				t.Helper()
				rc.binding.Outputs[1].Private = "elsewhere/a"
				rc.reissue(t)
			},
			"member-directory-symlinked": func(t *testing.T, rc *isoCase) {
				t.Helper()
				outside := t.TempDir()
				members := filepath.Join(rc.installed.Reports, "members")
				if err := os.RemoveAll(members); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(outside, members); err != nil {
					t.Fatal(err)
				}
			},
		}
		for name, mutate := range mutations {
			t.Run(name, func(t *testing.T) {
				rc := isoFixture(ctx, t)
				mutate(t, &rc)
				scope, err := rc.runner.Reserve(ctx, rc.installed.Workspace.Plan.Fence)
				if err != nil {
					t.Fatal(err)
				}
				before := len(rc.manager.groups)
				err = rc.runner.StartReviewed(
					ctx,
					scope,
					rc.installed,
					rc.env,
					Streams{Stderr: &bytes.Buffer{}},
					rc.attempt(isoSink(t, 256)),
				)
				if err == nil || len(rc.manager.groups) != before {
					t.Fatalf("substitution reached process creation: %v", err)
				}
			})
		}
	})

	t.Run("public-stdout-refused", func(t *testing.T) {
		rc := isoFixture(ctx, t)
		scope, err := rc.runner.Reserve(ctx, rc.installed.Workspace.Plan.Fence)
		if err != nil {
			t.Fatal(err)
		}
		streams := Streams{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}
		if err = rc.runner.StartReviewed(
			ctx, scope, rc.installed, rc.env, streams, rc.attempt(isoSink(t, 256)),
		); err == nil {
			t.Fatal("reviewed result reached a public stdout")
		}
	})

	t.Run("sandbox-separates-candidate-reviewed-and-members", func(t *testing.T) {
		rc := isoFixture(ctx, t)
		spec, err := reviewedCommand(
			ctx,
			rc.installed,
			rc.env,
			rc.installed.Workspace.Plan.Fence,
			rc.attempt(isoSink(t, 256)),
		)
		if err != nil {
			t.Fatal(err)
		}
		tree := filepath.Join(rc.installed.ReviewerRoot, reviewedTree)
		members := filepath.Join(rc.installed.Reports, "members")
		if !bindPresent(spec.args, readOnlyBind, tree, reviewedMount) {
			t.Fatalf("approved tree not read-only at %s: %v", reviewedMount, spec.args)
		}
		if !bindPresent(spec.args, writableBind, rc.installed.Tree, workMount) ||
			!bindPresent(spec.args, writableBind, members, reviewedReports) {
			t.Fatalf("candidate or members not separately bound: %v", spec.args)
		}
		if bindPresent(spec.args, writableBind, rc.installed.Reports, "/reports") ||
			bindPresent(spec.args, writableBind, tree, reviewedMount) ||
			bindPresent(spec.args, readOnlyBind, tree, workMount) {
			t.Fatalf("reviewed tree or whole reports directory is reachable from another mount: %v", spec.args)
		}
		if chdir := argAfter(spec.args, "--chdir"); chdir != reviewedMount {
			t.Fatalf("reporter working directory is %q, want %s", chdir, reviewedMount)
		}
		if !bindPresent(spec.args, "--setenv", "PWD", reviewedMount) {
			t.Fatalf("PWD names a directory other than the reporter's working directory: %v", spec.args)
		}
		if string(spec.stdin) != isoRecipeAt {
			t.Fatalf("private stdin is %q, want %q", spec.stdin, isoRecipeAt)
		}
		if !slices.Equal(spec.args[len(spec.args)-1:], []string{"reporter"}) {
			t.Fatalf("argv changed: %v", spec.args)
		}
		for _, arg := range spec.args {
			if strings.Contains(arg, `"pin"`) {
				t.Fatalf("recipe reached argv: %v", spec.args)
			}
		}
	})

	t.Run("collection-refuses-protected-or-oversize", func(t *testing.T) {
		rc := isoFixture(ctx, t)
		capture := isoSink(t, 256)
		scope, err := rc.runner.Reserve(ctx, rc.installed.Workspace.Plan.Fence)
		if err != nil {
			t.Fatal(err)
		}
		if err = rc.runner.StartReviewed(
			ctx, scope, rc.installed, rc.env, Streams{Stderr: &bytes.Buffer{}}, rc.attempt(capture),
		); err != nil {
			t.Fatal(err)
		}
		if _, err = rc.runner.Wait(ctx, scope); err != nil {
			t.Fatal(err)
		}
		members := filepath.Join(rc.installed.Reports, "members")
		member := filepath.Join(members, "a")
		original := []byte("member-bytes")
		restore := func() {
			if err := os.RemoveAll(members); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(members, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(member, original, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(members, "probe"), []byte("reviewed"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		cases := map[string]struct {
			edit    func()
			secrets [][]byte
		}{
			"oversize-member": {edit: func() {
				isoMust(t, os.WriteFile(member, bytes.Repeat([]byte("x"), 65), 0o600))
			}},
			"undeclared-member": {edit: func() {
				isoMust(t, os.WriteFile(filepath.Join(members, "extra"), []byte("x"), 0o600))
			}},
			"symlinked-member": {edit: func() {
				isoMust(t, os.Remove(member))
				isoMust(t, os.Symlink(filepath.Join(t.TempDir(), "outside"), member))
			}},
			"dump-shaped-member": {edit: func() {
				dump := append([]byte("\x7fELF"), make([]byte, 14)...)
				dump[16] = 4
				isoMust(t, os.WriteFile(member, dump, 0o600))
			}},
			"secret-in-member": {
				edit:    func() {},
				secrets: [][]byte{[]byte("member")},
			},
		}
		for name, tc := range cases {
			t.Run(name, func(t *testing.T) {
				defer restore()
				tc.edit()
				if _, err := collectReviewed(rc.installed, rc.binding, isoResult(t, capture), tc.secrets); err == nil {
					t.Fatal("protected or oversize member collected")
				}
			})
		}
		if _, err := collectReviewed(rc.installed, rc.binding, isoResult(t, capture), isoPolicySecrets()); err != nil {
			t.Fatalf("clean collection refused: %v", err)
		}
		if _, err := isoSink(t, 4).Write([]byte("12345")); err == nil {
			t.Fatal("oversize result accepted")
		}
	})
}

func isoMust(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// isoSink opens the durable private result sink for one attempt, removed with the test.
func isoSink(t *testing.T, limit int64) *reviewedSink {
	t.Helper()
	sink, err := openReviewedSink(isoPrivateDir(t), limit)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sink.Close() })
	return sink
}

// isoResult returns the sink's verified bytes so far for comparison.
func isoResult(t *testing.T, sink *reviewedSink) []byte {
	t.Helper()
	data, err := sink.result()
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// isoPrivateDir is a sink directory as the supervisor creates it: owner-only.
func isoPrivateDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	isoMust(t, os.Chmod(dir, 0o700))
	return dir
}

// bindPresent reports whether args carry the exact bind flag src dst.
func bindPresent(args []string, flag, src, dst string) bool {
	for i := 0; i+2 < len(args); i++ {
		if args[i] == flag && args[i+1] == src && args[i+2] == dst {
			return true
		}
	}
	return false
}

// argAfter returns the value that follows the first flag, or "" when absent.
func argAfter(args []string, flag string) string {
	if i := slices.Index(args, flag); i >= 0 && i+1 < len(args) {
		return args[i+1]
	}
	return ""
}
