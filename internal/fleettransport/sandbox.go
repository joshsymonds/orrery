package fleettransport

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleetproof"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/releasestep"
)

var errIsolation = errors.New("cannot isolate attempt")

const (
	writableBind = "--bind"
	readOnlyBind = "--ro-bind"
	gateBase     = "ORRERY_GATE_BASE"
	gateReport   = "ORRERY_GATE_REPORT"
	workMount    = "/work"
	reportsMount = "/reports"
)

func withinRuntime(root, name string) bool {
	return root == name || strings.HasPrefix(name, root+"/")
}

// The installer owns these fresh directories until Start. No writable bind
// may contain the supervisor, a tool generation or another writable bind.
func checkWorkspace(installed Installed) error {
	root := installed.Workspace.Root
	cfg := installed.Workspace.Policy.Tool
	if !physicalDirectory(root) || root == "/" || withinRuntime(root, cfg.CacheRoot) ||
		withinRuntime(root, cfg.Provisioner) || withinRuntime(root, cfg.LockedSource) {
		return errIsolation
	}
	dirs := []string{
		installed.Tree,
		installed.Home,
		installed.Temp,
		installed.Reports,
		filepath.Join(root, "build-cache"),
	}
	for _, dir := range dirs[:len(dirs)-1] {
		if !physicalDirectory(dir) || !withinRuntime(root, dir) || dir == root {
			return errIsolation
		}
	}
	for i, dir := range dirs {
		for _, other := range dirs[:i] {
			if withinRuntime(dir, other) || withinRuntime(other, dir) {
				return errIsolation
			}
		}
	}
	return nil
}

func sandboxVariables(approved map[string]string, manifest *wire.Manifest) (map[string]string, error) {
	vars := map[string]string{
		"PATH": "/tool/bin", "HOME": "/home/attempt", "TMPDIR": "/tmp", "XDG_CACHE_HOME": "/cache",
		"ORRERY_REPORTS": reportsMount, "PWD": workMount,
	}
	if err := gateVariables(vars, manifest); err != nil {
		return nil, err
	}
	for key, value := range approved {
		_, reserved := vars[key]
		if reserved || key == "" || strings.ContainsAny(key, "=\x00") || strings.ContainsRune(value, 0) ||
			key == gateBase {
			return nil, errIsolation
		}
		if key == gateReport && (manifest.Gate != nil || !approvedReport(manifest, value)) {
			return nil, errIsolation
		}
		vars[key] = value
	}
	return vars, nil
}

func gateVariables(vars map[string]string, manifest *wire.Manifest) error {
	gate := manifest.Gate
	comparison := manifest.Comparison
	if gate == nil {
		// Pre-cutover manifests used comparison presence as their base flag.
		if comparison != nil {
			if comparison.Base.GetCommit() == "" {
				return errIsolation
			}
			vars[gateBase] = comparison.Base.Commit
		}
		return nil
	}
	if gate.LimitNanos < 0 || gate.StepBase != "" && gate.StepBase != comparison.GetBase().GetCommit() {
		return errIsolation
	}
	if gate.StepBase != "" {
		vars[gateBase] = gate.StepBase
	}
	if gate.Report != "" {
		if !approvedReport(manifest, gate.Report) {
			return errIsolation
		}
		vars[gateReport] = "/reports/" + gate.Report
	}
	return nil
}

func approvedReport(manifest *wire.Manifest, path string) bool {
	return fs.ValidPath(path) && path != "." &&
		slices.ContainsFunc(manifest.Outputs.GetOutputs(), func(o *wire.Output) bool {
			return o.GetPath() == path && !o.Dump && (o.Delivery == wire.Delivery_DELIVERY_LOCAL ||
				o.Delivery == wire.Delivery_DELIVERY_RETURN)
		})
}

// Only the portable command wrapper is available. Neither a caller's env
// prefix nor a runner (including a runner called orrery) selects an executable.
func sandboxArgv(manifest *wire.Manifest) ([]string, error) {
	check := manifest.Gate.GetReleaseCheck()
	if len(check) == 0 {
		return manifest.Argv, nil
	}
	params := releasestep.Params{Check: check, Run: manifest.Argv}
	candidate := manifest.Pins.GetCodeRevision().GetCommit()
	if field, _ := releasestep.Problem(
		releasestep.KindCommand,
		params,
	); field != "" || candidate == "" ||
		manifest.Comparison == nil {
		return nil, errIsolation
	}
	return releasestep.Argv(releasestep.KindCommand, params, candidate, ""), nil
}

type sandboxCommand struct {
	program string
	args    []string
	// stdin is private reporter input, never part of argv or the environment.
	stdin []byte
}

// Build from an empty mount namespace rather than trying to enumerate
// everything private on a worker. No host /, /proc, /sys, /run, home, Git
// common directory, sockets or resolver. All namespace options are mandatory.
func isolatedCommand(ctx context.Context, installed Installed, env Environment) (sandboxCommand, error) {
	return buildIsolated(ctx, installed, env, nil)
}

// reviewedMounts is the reviewed layout of one attempt. The approved tree is the
// reporter's read-only working directory; the candidate stays at /work; and the
// member directory alone is writable at /reports/members.
type reviewedMounts struct {
	tree    string
	members string
}

func buildIsolated(
	ctx context.Context, installed Installed, env Environment, reviewed *reviewedMounts,
) (sandboxCommand, error) {
	verified, err := resolveTools(ctx, installed, false)
	if err != nil || verified.ClosureSHA256 != env.ClosureSHA256 || verified.Cache != env.Cache ||
		!maps.Equal(verified.Variables, env.Variables) || !slices.Equal(verified.Mounts, env.Mounts) {
		return sandboxCommand{}, errIsolation
	}
	manifest := installed.Workspace.Plan.Manifest
	argv, err := sandboxArgv(manifest)
	if err != nil {
		return sandboxCommand{}, err
	}
	if len(argv) == 0 || argv[0] == "" ||
		slices.ContainsFunc(argv, func(s string) bool { return strings.ContainsRune(s, 0) }) {
		return sandboxCommand{}, errIsolation
	}
	lock, err := runtimeLock(installed)
	if err != nil {
		return sandboxCommand{}, err
	}
	args := []string{
		"--json-status-fd", "3",
		"--unshare-user",
		"--disable-userns",
		"--unshare-pid",
		"--unshare-ipc",
		"--unshare-net",
		"--unshare-uts",
		"--unshare-cgroup",
		"--cap-drop",
		"ALL",
		"--new-session",
		"--die-with-parent",
		"--clearenv",
		"--dev",
		"/dev",
		readOnlyBind,
		verified.Mounts[0],
		"/tool",
		writableBind,
		installed.Tree,
		workMount,
		readOnlyBind,
		lock,
		workMount + strings.TrimPrefix(lock, installed.Tree),
		writableBind,
		installed.Home,
		"/home/attempt",
		writableBind,
		installed.Temp,
		"/tmp",
	}
	reportBinds, chdir := []string{writableBind, installed.Reports, reportsMount}, workMount
	if reviewed != nil {
		reportBinds = []string{
			"--dir", reportsMount,
			writableBind, reviewed.members, reviewedReports,
			readOnlyBind, reviewed.tree, reviewedMount,
		}
		chdir = reviewedMount
	}
	args = append(args, reportBinds...)
	args = append(args, writableBind, verified.Cache, "/cache")
	if len(verified.Mounts) > 1 {
		args = append(args, readOnlyBind, verified.Mounts[1], "/nix/store")
	}
	if manifest.Pins.ToolEntry == "devenv" {
		args, argv = sandboxDevenv(verified.Mounts[0], args, argv)
	}
	bindings, err := sandboxLocalBindings(installed, lock)
	if err != nil {
		return sandboxCommand{}, err
	}
	args = append(args, bindings...)
	return finishSandbox(ctx, installed, verified, args, argv, chdir)
}

func finishSandbox(
	ctx context.Context, installed Installed, verified Environment, args, argv []string, chdir string,
) (sandboxCommand, error) {
	for _, key := range slices.Sorted(maps.Keys(verified.Variables)) {
		value := verified.Variables[key]
		if key == "PWD" {
			// PWD names the directory the reporter starts in, whichever mount that is.
			value = chdir
		}
		args = append(args, "--setenv", key, value)
	}
	if view := installed.Workspace.Policy.Tool.ReceiptView; view != "" {
		mounts, mountErr := ReceiptMounts(ctx, view)
		if mountErr != nil {
			return sandboxCommand{}, errIsolation
		}
		args = append(args, mounts...)
	}
	args = append(args, "--chdir", chdir, "--")
	return sandboxCommand{program: installed.Workspace.Policy.Tool.Provisioner, args: append(args, argv...)}, nil
}

func sandboxDevenv(root string, args, argv []string) ([]string, []string) {
	info, err := os.Lstat(filepath.Join(root, "devenv-env"))
	if err != nil || !info.Mode().IsRegular() {
		return args, argv
	}
	args = append(args, "--symlink", "/tool/bin/bash", "/bin/sh", "--symlink", "/tool/bin/bash", "/bin/bash",
		"--symlink", "/tool/bin/env", "/usr/bin/env", "--dir", "/run", "--proc", "/proc")
	const enter = `set -a; . /tool/devenv-env || exit 1; set +a; exec "$@"`
	return args, append([]string{"/tool/bin/bash", "-c", enter, "devenv"}, argv...)
}

func sandboxLocalBindings(installed Installed, lock string) ([]string, error) {
	workspace := installed.Workspace
	manifest := workspace.Plan.Manifest
	if manifest.OriginOnly && !proto.Equal(manifest.Origin, workspace.Plan.Fence.Machine) {
		return nil, errIsolation
	}
	if len(installed.Inputs) != len(manifest.SiteInputIds) || (len(installed.Inputs) > 0 && !siteConfined(manifest)) {
		return nil, errIsolation
	}
	var args []string
	seen := map[string]bool{lock: true}
	for _, id := range manifest.SiteInputIds {
		input, ok := workspace.Policy.SiteInputs[id]
		target := filepath.Join(installed.Tree, input.Target)
		if !ok || !slices.Contains(installed.Inputs, input) || seen[target] || !fs.ValidPath(input.Target) ||
			input.Target == "." || !measuredFile(input.Path, input.SHA256, false) || !safeInputTarget(installed.Tree, target) {
			return nil, errIsolation
		}
		seen[target] = true
		args = append(args, readOnlyBind, input.Path, filepath.Join(workMount, input.Target))
	}
	return deviceBindings(args, workspace)
}

func siteConfined(manifest *wire.Manifest) bool {
	outputs := manifest.Outputs
	if !manifest.OriginOnly || outputs.GetFiles() == wire.Delivery_DELIVERY_RETURN ||
		outputs.GetDumps() == wire.Delivery_DELIVERY_RETURN {
		return false
	}
	return !slices.ContainsFunc(outputs.GetOutputs(), func(output *wire.Output) bool {
		return output.GetDelivery() == wire.Delivery_DELIVERY_RETURN
	})
}

func deviceBindings(args []string, workspace Workspace) ([]string, error) {
	for _, id := range workspace.Plan.Manifest.DeviceIds {
		nodes := workspace.Policy.Devices[id]
		if len(nodes) == 0 {
			return nil, errIsolation
		}
		for _, node := range nodes {
			if !deviceNode(node) {
				return nil, errIsolation
			}
			args = append(args, "--dev-bind", node, node)
		}
	}
	return args, nil
}

func safeInputTarget(tree, target string) bool {
	for name := target; name != tree; name = filepath.Dir(name) {
		info, err := os.Lstat(name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil || (name == target && !info.Mode().IsRegular()) || (name != target && !info.IsDir()) {
			return false
		}
	}
	return true
}

func deviceNode(node string) bool {
	actual, err := filepath.EvalSymlinks(node)
	if err != nil || actual != node || !strings.HasPrefix(node, "/dev/") {
		return false
	}
	info, err := os.Stat(node)
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// ReceiptMounts exposes individually validated immutable files, never a
// parent directory, socket or database. The isolated home remains private.
func ReceiptMounts(ctx context.Context, dir string) ([]string, error) {
	names, err := (fleetproof.ReceiptReader{StateDir: dir}).ViewFiles(ctx)
	if err != nil {
		return nil, errIsolation
	}
	const root = "/verification/orrery/fleet-proof"
	args := []string{"--setenv", "XDG_STATE_HOME", "/verification", "--perms", "0700", "--dir", root}
	if len(names) > 0 {
		args = append(args, "--perms", "0700", "--dir", root+"/fleet-receipts")
	}
	for _, name := range names {
		args = append(args, readOnlyBind, filepath.Join(dir, name), filepath.Join(root, name))
	}
	return args, nil
}
