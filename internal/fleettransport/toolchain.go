package fleettransport

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/proto"

	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

const executeBits = 0o111

var errTool = errors.New("unavailable or conflicting locked environment")

// LockedTools is the worker-side offline provisioner.
type LockedTools struct{}

// NewTools installs an offline export, not a recipe. LockedSource is the
// private export directory: bin/ is the entry's PATH. For Nix/devenv export
// the locked environment and its requisites at nix/store/<store basename>,
// with bin/ links to the selected tools. No evaluation, daemon socket, host
// store, substituter credentials or additional signing keys are involved.
// Provisioner is the worker-authorized bubblewrap executable (Runner).
func NewTools(Hooks) LockedTools { return LockedTools{} }

// Resolve materializes the entry, remeasures it and prepares private writes.
func (LockedTools) Resolve(ctx context.Context, installed Installed) (Environment, error) {
	return resolveTools(ctx, installed, true)
}

// Recompute even on a hit and again at the launch boundary. In particular,
// Environment is a description, never authority to add a mount or a variable.
func resolveTools(ctx context.Context, installed Installed, cold bool) (Environment, error) {
	workspace := installed.Workspace
	cfg := workspace.Policy.Tool
	manifest := workspace.Plan.Manifest
	if err := checkRuntimePins(installed); err != nil {
		return Environment{}, err
	}
	if err := privateDirectory(cfg.CacheRoot, cold); err != nil {
		return Environment{}, err
	}
	root, err := generation(cfg)
	if err != nil {
		return Environment{}, err
	}
	if _, err = os.Lstat(root); cold && errors.Is(err, fs.ErrNotExist) {
		if copyErr := installExport(ctx, cfg, root); copyErr != nil {
			return Environment{}, copyErr
		}
	}
	digest, err := MeasureClosure(ctx, root, cfg)
	if err != nil || digest != cfg.ClosureSHA256 {
		return Environment{}, errTool
	}
	mounts := []string{root}
	store := filepath.Join(root, "nix/store")
	if _, err = os.Lstat(store); err == nil {
		if !physicalDirectory(store) {
			return Environment{}, errTool
		}
		mounts = append(mounts, store)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return Environment{}, errTool
	}
	// CacheProject permits reuse; share only the measured, read-only
	// generation. Every writable layer is per attempt, even at the origin.
	cache := filepath.Join(workspace.Root, "build-cache")
	if cacheErr := privateDirectory(cache, cold); cacheErr != nil {
		return Environment{}, cacheErr
	}
	variables, err := sandboxVariables(cfg.Environment, manifest)
	if err != nil {
		return Environment{}, err
	}
	return Environment{ClosureSHA256: digest, Mounts: mounts, Cache: cache, Variables: variables}, nil
}

func physicalDirectory(name string) bool {
	actual, err := filepath.EvalSymlinks(name)
	if err != nil || !filepath.IsAbs(name) || actual != name {
		return false
	}
	dir, err := os.OpenRoot(actual)
	if err != nil {
		return false
	}
	return dir.Close() == nil
}

func privateDirectory(name string, create bool) error {
	if !filepath.IsAbs(name) || filepath.Clean(name) != name || name == "/" {
		return errTool
	}
	if create {
		if err := os.MkdirAll(name, 0o700); err != nil {
			return fmt.Errorf("create private directory: %w", err)
		}
	}
	info, err := os.Stat(name)
	if err != nil || !physicalDirectory(name) || info.Mode().Perm() != 0o700 {
		return errTool
	}
	return nil
}

func checkRuntimePins(installed Installed) error {
	plan := installed.Workspace.Plan
	manifest := plan.Manifest
	cfg := installed.Workspace.Policy.Tool
	digest, err := ManifestSHA256(manifest)
	if err != nil || !completeFence(plan.Fence) || digest != plan.Fence.ManifestSha256 ||
		!validSHA256(installed.TreeSHA256) || installed.TreeSHA256 != manifest.InstalledTreeSha256 {
		return errTool
	}
	if !matchingTool(cfg, manifest) {
		return errTool
	}
	if checkErr := checkWorkspace(installed); checkErr != nil {
		return checkErr
	}
	lock, err := runtimeLock(installed)
	if err != nil || !measuredFile(lock, cfg.LockSHA256, false) ||
		!measuredFile(cfg.Provisioner, cfg.Runner.Sha256, true) {
		return errTool
	}
	return nil
}

func matchingTool(cfg ToolConfig, manifest *wire.Manifest) bool {
	pins := manifest.Pins
	if cfg.Project == "" || cfg.TrustDomain == "" || cfg.Entry == "" || pins.ToolEntry != cfg.Entry ||
		cfg.Runner.GetVersion() == "" || !proto.Equal(pins.Runner, cfg.Runner) ||
		!validSHA256(cfg.ClosureSHA256) || manifest.Tool.GetClosureSha256() != cfg.ClosureSHA256 ||
		!validSHA256(cfg.LockSHA256) || pins.LockSha256 != cfg.LockSHA256 {
		return false
	}
	if manifest.Tool.Cache != wire.Cache_CACHE_ATTEMPT && manifest.Tool.Cache != wire.Cache_CACHE_PROJECT {
		return false
	}
	return true
}

func runtimeLock(installed Installed) (string, error) {
	manifest := installed.Workspace.Plan.Manifest
	name := manifest.Pins.LockPath
	if manifest.Tree != "." {
		var ok bool
		name, ok = strings.CutPrefix(name, manifest.Tree+"/")
		if !ok || !fs.ValidPath(manifest.Tree) {
			return "", errTool
		}
	}
	if !fs.ValidPath(name) || name == "." {
		return "", errTool
	}
	return filepath.Join(installed.Tree, name), nil
}

func measuredFile(path, expected string, executable bool) bool {
	actual, err := filepath.EvalSymlinks(path)
	if err != nil || actual != path || !filepath.IsAbs(path) {
		return false
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&(os.ModeSetuid|os.ModeSetgid) != 0 ||
		(executable && info.Mode().Perm()&executeBits == 0) {
		return false
	}
	digest, err := hashRuntimeFile(path)
	return err == nil && digest == expected
}

func hashRuntimeFile(path string) (string, error) {
	file, err := os.Open(filepath.Clean(path))
	if err != nil {
		return "", fmt.Errorf("open locked file: %w", err)
	}
	defer file.Close()
	hash := sha256.New()
	if _, err = io.Copy(hash, file); err != nil {
		return "", fmt.Errorf("measure locked file: %w", err)
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// MeasureClosure computes the pin at export and independently at destination.
// Hash ordered, framed records, including directories, executable bits and link
// text (Nix links resolve only inside the isolated root). Never follow a link
// to measure host content. CopyFS normalizes write bits; mounts are read-only.
func MeasureClosure(ctx context.Context, root string, cfg ToolConfig) (string, error) {
	if !physicalDirectory(root) || !physicalDirectory(filepath.Join(root, "bin")) || cfg.Runner == nil {
		return "", errTool
	}
	hash := sha256.New()
	fmt.Fprintf(hash, "%q\n", []string{cfg.Entry, cfg.LockSHA256, cfg.Runner.Version, cfg.Runner.Sha256})
	if err := json.NewEncoder(hash).Encode(cfg.Environment); err != nil {
		return "", fmt.Errorf("measure tool variables: %w", err)
	}
	err := filepath.WalkDir(root, func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("measure tool: %w", err)
		}
		info, err := entry.Info()
		if err != nil {
			return fmt.Errorf("inspect tool: %w", err)
		}
		var value string
		switch {
		case entry.IsDir():
		case entry.Type().IsRegular():
			value, err = hashRuntimeFile(name)
		case entry.Type() == os.ModeSymlink:
			value, err = os.Readlink(name)
		default:
			return errTool
		}
		if err != nil {
			return fmt.Errorf("measure tool member: %w", err)
		}
		mode := info.Mode().Type()
		if info.Mode().IsRegular() {
			mode |= info.Mode() & executeBits
		}
		fmt.Fprintf(hash, "%q %o %q\n", strings.TrimPrefix(name, root), mode, value)
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("measure closure: %w", err)
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// PrivateExportModes makes the staged tree match the modes on the restricted
// transfer, independently of the service umask or CopyFS write bits.
func PrivateExportModes(root string) error {
	tree, openErr := os.OpenRoot(root)
	if openErr != nil {
		return fmt.Errorf("open staged tools: %w", openErr)
	}
	walkErr := fs.WalkDir(tree.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Type() == fs.ModeSymlink {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return fmt.Errorf("read tool mode: %w", err)
		}
		const fileMode = 0600
		mode := fs.FileMode(fileMode) | info.Mode().Perm()&executeBits
		if entry.IsDir() {
			mode = 0700
		} else if !info.Mode().IsRegular() {
			return errTool
		}
		if err = tree.Chmod(path, mode); err != nil {
			return fmt.Errorf("protect tool mode: %w", err)
		}
		return nil
	})
	return errors.Join(walkErr, tree.Close())
}

func copyPrivateExport(stage, source string) error {
	if err := os.CopyFS(stage, os.DirFS(source)); err != nil {
		return fmt.Errorf("stage locked tools: %w", err)
	}
	return PrivateExportModes(stage)
}

func installExport(ctx context.Context, cfg ToolConfig, dest string) (retErr error) {
	if !physicalDirectory(cfg.LockedSource) || withinRuntime(cfg.LockedSource, dest) {
		return errTool
	}
	stage, err := os.MkdirTemp(cfg.CacheRoot, ".provision-")
	if err != nil {
		return fmt.Errorf("stage tool export: %w", err)
	}
	defer func() {
		if stage != "" {
			retErr = errors.Join(retErr, os.RemoveAll(stage))
		}
	}()
	if err = copyPrivateExport(stage, cfg.LockedSource); err != nil {
		return fmt.Errorf("copy locked export: %w", err)
	}
	if cfg.Entry == lockedEntry {
		if modeErr := exportModes(cfg.LockedSource, stage); modeErr != nil {
			return modeErr
		}
	}
	digest, err := MeasureClosure(ctx, stage, cfg)
	if err != nil || digest != cfg.ClosureSHA256 {
		return errTool
	}
	// Another provisioner may have won. Never overwrite or repair a hit;
	// the caller measures the winner, not our temporary copy.
	err = unix.Renameat2(unix.AT_FDCWD, stage, unix.AT_FDCWD, dest, unix.RENAME_NOREPLACE)
	if err == nil {
		stage = ""
	} else if !errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("publish locked export: %w", err)
	}
	return nil
}

func generation(cfg ToolConfig) (string, error) {
	key, err := json.Marshal([]string{cfg.Project, cfg.TrustDomain, cfg.ClosureSHA256})
	if err != nil {
		return "", fmt.Errorf("encode tool namespace: %w", err)
	}
	root := filepath.Join(cfg.CacheRoot, fmt.Sprintf("closure-%x", sha256.Sum256(key)))
	return root, nil
}

// PublishedExport checks the protected location independently of caller paths.
func PublishedExport(cfg ToolConfig) bool {
	root, err := generation(cfg)
	return err == nil && cfg.LockedSource == root && physicalDirectory(root)
}

// CachedExport distinguishes absence from a damaged or inaccessible generation.
func CachedExport(ctx context.Context, cfg *ToolConfig) (bool, error) {
	if !validSHA256(cfg.ClosureSHA256) || cfg.Project == "" || cfg.TrustDomain == "" {
		return false, errTool
	}
	if err := privateDirectory(cfg.CacheRoot, true); err != nil {
		return false, err
	}
	root, err := generation(*cfg)
	if err != nil {
		return false, err
	}
	if _, err = os.Lstat(root); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	digest, err := MeasureClosure(ctx, root, *cfg)
	if err != nil || digest != cfg.ClosureSHA256 {
		return false, errTool
	}
	cfg.LockedSource = root
	return true, nil
}

// PublishExport verifies and atomically publishes a private incoming tree.
func PublishExport(ctx context.Context, cfg *ToolConfig) error {
	if hit, err := CachedExport(ctx, cfg); err != nil || hit {
		return err
	}
	root, err := generation(*cfg)
	if err != nil {
		return err
	}
	if installExportErr := installExport(ctx, *cfg, root); installExportErr != nil {
		return installExportErr
	}
	hit, err := CachedExport(ctx, cfg)
	if err != nil || !hit {
		return errTool
	}
	return nil
}

// GenerationMatches checks the owner's acknowledgement without accessing
// its filesystem. Resolve remeasures this same generation on the owner.
func GenerationMatches(cfg ToolConfig) bool {
	root, err := generation(cfg)
	return err == nil && root == cfg.LockedSource
}

// CopyFS uses the process umask. Preserve approved file permissions and
// keep all staging directories private and removable by the owner.
func exportModes(source, stage string) error {
	const directoryMode fs.FileMode = 0700
	root, err := os.OpenRoot(stage)
	if err != nil {
		return fmt.Errorf("open private export: %w", err)
	}
	err = fs.WalkDir(os.DirFS(source), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Type() == os.ModeSymlink {
			return nil
		}
		mode := directoryMode
		if !entry.IsDir() {
			info, statErr := entry.Info()
			if statErr != nil {
				return fmt.Errorf("read member permissions: %w", statErr)
			}
			mode = info.Mode().Perm()
		}
		return root.Chmod(path, mode)
	})
	if err = errors.Join(err, root.Close()); err != nil {
		return fmt.Errorf("preserve export permissions: %w", err)
	}
	return nil
}
