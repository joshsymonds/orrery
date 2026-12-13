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

	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

var errIsolation = errors.New("cannot isolate attempt")

const (
	writableBind = "--bind"
	readOnlyBind = "--ro-bind"
	gateBase     = "ORRERY_GATE_BASE"
	gateReport   = "ORRERY_GATE_REPORT"
	workMount    = "/work"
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
		"ORRERY_REPORTS": "/reports", "PWD": workMount,
	}
	if comparison := manifest.Comparison; comparison != nil {
		if comparison.Base.GetCommit() == "" {
			return nil, errIsolation
		}
		vars[gateBase] = comparison.Base.Commit
	}
	for key, value := range approved {
		_, reserved := vars[key]
		if reserved || key == "" || strings.ContainsAny(key, "=\x00") || strings.ContainsRune(value, 0) ||
			key == gateBase {
			return nil, errIsolation
		}
		if key == gateReport && !approvedReport(manifest, value) {
			return nil, errIsolation
		}
		vars[key] = value
	}
	return vars, nil
}

func approvedReport(manifest *wire.Manifest, path string) bool {
	return fs.ValidPath(path) && path != "." &&
		slices.ContainsFunc(manifest.Outputs.GetOutputs(), func(o *wire.Output) bool {
			return o.GetPath() == path && !o.Dump && (o.Delivery == wire.Delivery_DELIVERY_LOCAL ||
				o.Delivery == wire.Delivery_DELIVERY_RETURN)
		})
}

type sandboxCommand struct {
	program string
	args    []string
}

// Build from an empty mount namespace rather than trying to enumerate
// everything private on a worker. No host /, /proc, /sys, /run, home, Git
// common directory, sockets or resolver. All namespace options are mandatory.
func isolatedCommand(ctx context.Context, installed Installed, env Environment) (sandboxCommand, error) {
	verified, err := resolveTools(ctx, installed, false)
	if err != nil || verified.ClosureSHA256 != env.ClosureSHA256 || verified.Cache != env.Cache ||
		!maps.Equal(verified.Variables, env.Variables) || !slices.Equal(verified.Mounts, env.Mounts) {
		return sandboxCommand{}, errIsolation
	}
	manifest := installed.Workspace.Plan.Manifest
	argv := manifest.Argv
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
		writableBind,
		installed.Reports,
		"/reports",
		writableBind,
		verified.Cache,
		"/cache",
	}
	if len(verified.Mounts) > 1 {
		args = append(args, readOnlyBind, verified.Mounts[1], "/nix/store")
	}
	bindings, err := sandboxLocalBindings(installed, lock)
	if err != nil {
		return sandboxCommand{}, err
	}
	args = append(args, bindings...)
	for _, key := range slices.Sorted(maps.Keys(verified.Variables)) {
		args = append(args, "--setenv", key, verified.Variables[key])
	}
	args = append(args, "--chdir", workMount, "--")
	return sandboxCommand{program: installed.Workspace.Policy.Tool.Provisioner, args: append(args, argv...)}, nil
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
