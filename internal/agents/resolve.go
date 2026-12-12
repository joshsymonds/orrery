package agents

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/stamp"
)

// ErrUnresolved is wrapped by the error that Resolve returns for an agent name that Claude Code would not resolve.
var ErrUnresolved = errors.New("agent name does not resolve")

// Where is the environment of a step's claude process: its working directory Dir, its HOME, its CLAUDE_CONFIG_DIR
// ("" when unset) and the managed settings root Managed ("" reads none). Each non-empty field must be absolute. Files
// is the host that the agent folders, settings and plugin files are read through: the host the step's epic is stored on.
// It is required: Resolve refuses a Where that names none.
type Where struct {
	Dir, Home, ConfigDir, Managed string
	Files                         hostexec.Files
}

// claudeFolder is the .claude folder that holds agents and settings under a home, a project and the managed root.
const claudeFolder = ".claude"

// ManagedDir is Claude Code's managed settings root on Linux: its managed-settings.json and .claude/agents are read for
// every session on the machine.
const ManagedDir = "/etc/claude-code"

// webFetch is a name that Claude Code does not resolve for --agent, so no file may define it.
const webFetch = "web-fetch"

// Resolve returns nil exactly when Claude Code 2.1.321 resolves --agent name for a process with where. A built-in
// agent resolves. Otherwise the agent folders of the project, the user and the managed root are searched, then the
// agents of the enabled plugins. A name that none of them defines returns an error wrapping ErrUnresolved that names
// the agent and each place checked. A file or settings file that cannot be read or parsed returns its own error. The
// reads are made through where.Files under ctx, and a where with no Files is refused. When where.Files offers
// hostexec.AgentFolders, the name is resolved by one AgentFolder call under ctx, and no file is read unless the host
// does not know that call.
func Resolve(ctx context.Context, name string, where Where) error {
	if where.Files == nil {
		return errors.New("agents: where names no files to read agents through")
	}
	if err := checkAbsolute(where); err != nil {
		return err
	}
	if folders, ok := where.Files.(hostexec.AgentFolders); ok {
		answer, err := folders.AgentFolder(ctx, hostexec.AgentFolderCall{
			Name: name, Dir: where.Dir, Home: where.Home, ConfigDir: where.ConfigDir, Managed: where.Managed,
		})
		if !errors.Is(err, hostexec.ErrCallUnknown) {
			return answeredError(name, answer, err)
		}
	}
	return resolveByWalk(ctx, name, where)
}

// checkAbsolute returns an error unless where's Home and Dir are absolute, and its ConfigDir and Managed are too when
// they are set.
func checkAbsolute(where Where) error {
	if !filepath.IsAbs(where.Home) || !filepath.IsAbs(where.Dir) {
		return fmt.Errorf("agents: home %q and dir %q must be absolute", where.Home, where.Dir)
	}
	for _, optional := range []string{where.ConfigDir, where.Managed} {
		if optional != "" && !filepath.IsAbs(optional) {
			return fmt.Errorf("agents: %q must be absolute", optional)
		}
	}
	return nil
}

// answeredError returns what Resolve returns for the answer of the AgentFolder call it made for name: nil when the name
// resolves, an error that names the agent and the host's read error when a read or parse failed, and an UnresolvedError
// naming the places the host checked otherwise. A call that failed is returned wrapped, with its cause.
func answeredError(name string, answer hostexec.AgentFolderAnswer, err error) error {
	if err != nil {
		return fmt.Errorf("agents: resolve %q on its host: %w", name, err)
	}
	if answer.ReadError != "" {
		return fmt.Errorf("agents: resolve %q on its host: %s", name, answer.ReadError)
	}
	if answer.Resolves {
		return nil
	}
	return &UnresolvedError{Name: name, Checked: answer.Checked}
}

// resolveByWalk resolves name as Resolve does for a host that does not know the AgentFolder call: it reads the agent
// folders, the settings and the plugins through where.Files under ctx. where's paths are checked by Resolve first.
func resolveByWalk(ctx context.Context, name string, where Where) error {
	// A built-in agent resolves with no file read, so the home and the folders are not read for it. A home that does not
	// exist, as a nix build's check phase has, cannot fail a built-in.
	if slices.Contains([]string{"claude", "Explore", "general-purpose", "Plan", "statusline-setup"}, name) {
		return nil
	}
	files := where.Files
	places, err := locate(ctx, files, where)
	if err != nil {
		return err
	}
	defined, err := places.defines(ctx, files, name)
	if err != nil {
		return err
	}
	if defined {
		return nil
	}
	return &UnresolvedError{Name: name, Checked: places.checked()}
}

// UnresolvedError is the error Resolve returns for an agent name that Claude Code would not resolve. Name is the
// name, and Checked lists each place that was checked for it. It matches ErrUnresolved.
type UnresolvedError struct {
	Name    string
	Checked []string
}

// Error names the agent, quoted, and each place checked, in the message Resolve has always given for the name.
func (e *UnresolvedError) Error() string {
	return fmt.Sprintf("agents: %s: %q; checked %s", ErrUnresolved, e.Name, strings.Join(e.Checked, ", "))
}

// Unwrap returns ErrUnresolved, so errors.Is matches the error to it.
func (e *UnresolvedError) Unwrap() error {
	return ErrUnresolved
}

// locations are the places that Claude Code reads --agent names from for one Where.
type locations struct {
	agentDirs []string // agent folders, highest precedence first: managed, the project folders nearest first, then user
	config    string   // the config directory, which lists its plugins under plugins/
	settings  []string // the settings files that enable plugins, highest precedence first
}

// locate returns the locations of where, reading through files. Home and dir are resolved through their symlinks, so
// both must exist, and where's paths must be absolute, as checkAbsolute checks.
func locate(ctx context.Context, files hostexec.Files, where Where) (locations, error) {
	home, err := files.EvalSymlinks(ctx, where.Home)
	if err != nil {
		return locations{}, fmt.Errorf("agents: resolve %s: %w", where.Home, err)
	}
	dir, err := files.EvalSymlinks(ctx, where.Dir)
	if err != nil {
		return locations{}, fmt.Errorf("agents: resolve %s: %w", where.Dir, err)
	}
	folders, root, err := projectFolders(ctx, files, home, dir)
	if err != nil {
		return locations{}, err
	}
	places := locations{config: where.ConfigDir}
	if places.config == "" {
		places.config = filepath.Join(home, claudeFolder)
	}
	if where.Managed != "" {
		places.agentDirs = append(places.agentDirs, filepath.Join(where.Managed, claudeFolder, "agents"))
		places.settings = append(places.settings, filepath.Join(where.Managed, "managed-settings.json"))
	}
	for _, folder := range folders {
		places.agentDirs = append(places.agentDirs, filepath.Join(folder, claudeFolder, "agents"))
	}
	places.agentDirs = append(places.agentDirs, filepath.Join(places.config, "agents"))
	project, err := projectSettings(ctx, files, where, root)
	if err != nil {
		return locations{}, err
	}
	places.settings = append(places.settings, project...)
	places.settings = append(places.settings, filepath.Join(places.config, "settings.json"))
	return places, nil
}

// projectFolders returns the folders whose .claude/agents Claude Code reads for a process in dir, nearest first: dir
// and each folder above it, up to the work-tree root, which is the nearest folder with a .git entry. The walk takes
// only the folders strictly below home. root is the work-tree root, or "" when no such folder has a .git entry, and
// then the folders run up to home.
func projectFolders(ctx context.Context, files hostexec.Files, home, dir string) ([]string, string, error) {
	below := home + string(filepath.Separator)
	var folders []string
	for folder := dir; strings.HasPrefix(folder, below); folder = filepath.Dir(folder) {
		folders = append(folders, folder)
		hasGit, err := hasGitEntry(ctx, files, folder)
		if err != nil {
			return nil, "", err
		}
		if hasGit {
			return folders, folder, nil
		}
	}
	return folders, "", nil
}

// hasGitEntry reports whether folder has a .git entry, a directory or a file, read through files. An entry that cannot
// be read is an error that names it.
func hasGitEntry(ctx context.Context, files hostexec.Files, folder string) (bool, error) {
	entry := filepath.Join(folder, ".git")
	_, err := files.Lstat(ctx, entry)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("agents: read %s: %w", entry, err)
	}
	return true, nil
}

// projectSettings returns the settings files that a project with work-tree root enables plugins from, highest first:
// the local file at the main checkout's root, which is the primary of a linked worktree and else root, then the
// shared file at root. With no work-tree root there are none.
func projectSettings(ctx context.Context, files hostexec.Files, where Where, root string) ([]string, error) {
	if root == "" {
		return nil, nil
	}
	primary, err := stamp.LinkedWorktreePrimary(ctx, files, where.Home, where.Dir)
	if err != nil {
		return nil, fmt.Errorf("agents: find the primary checkout of %s: %w", where.Dir, err)
	}
	if primary == "" {
		primary = root
	}
	return []string{
		filepath.Join(primary, claudeFolder, "settings.local.json"),
		filepath.Join(root, claudeFolder, "settings.json"),
	}, nil
}

// defines reports whether a location defines name: an agent file in one of agentDirs, or an enabled plugin's agent
// whose scoped name is name or ends in ":"+name. web-fetch is never defined.
func (l locations) defines(ctx context.Context, files hostexec.Files, name string) (bool, error) {
	if name == webFetch {
		return false, nil
	}
	for _, dir := range l.agentDirs {
		names, err := dirAgents(ctx, files, dir)
		if err != nil {
			return false, err
		}
		if slices.Contains(names, name) {
			return true, nil
		}
	}
	scoped, err := pluginAgents(ctx, files, l.config, l.settings)
	if err != nil {
		return false, err
	}
	for _, agent := range scoped {
		if agent == name || strings.HasSuffix(agent, ":"+name) {
			return true, nil
		}
	}
	return false, nil
}

// checked lists every place that Resolve reads, for the error that names them.
func (l locations) checked() []string {
	installed := filepath.Join(l.config, "plugins", "installed_plugins.json")
	return append(slices.Concat(l.agentDirs, l.settings), installed)
}
