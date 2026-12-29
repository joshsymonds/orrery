// Package stamp finds the context stamp that a folder inherits: the env of the nearest folder whose .claude settings
// file sets the Anthropic base URL.
package stamp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// Files is the file system a stamp is read from: the machine the folder is on. Its errors keep the fs semantics of the
// os function each names, so errors.Is(err, fs.ErrNotExist) holds for a missing path. A hostexec.Files is one, so a
// folder on another host is read through that host.
type Files interface {
	// EvalSymlinks returns path with every symlink in it resolved.
	EvalSymlinks(ctx context.Context, path string) (string, error)
	// Lstat describes the file at path without following a final symlink.
	Lstat(ctx context.Context, path string) (fs.FileInfo, error)
	// Stat describes the file at path, following symlinks.
	Stat(ctx context.Context, path string) (fs.FileInfo, error)
	// ReadFile reads the file at path.
	ReadFile(ctx context.Context, path string) ([]byte, error)
}

// OSFiles is the Files of this machine: it reads the file system with the os functions Files names, and wraps each
// error so that errors.Is still matches its fs error.
type OSFiles struct{}

// EvalSymlinks resolves path with filepath.EvalSymlinks.
func (OSFiles) EvalSymlinks(_ context.Context, path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", fmt.Errorf("eval symlinks: %w", err)
	}
	return resolved, nil
}

// Lstat describes path with os.Lstat.
func (OSFiles) Lstat(_ context.Context, path string) (fs.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("lstat: %w", err)
	}
	return info, nil
}

// Stat describes path with os.Stat.
func (OSFiles) Stat(_ context.Context, path string) (fs.FileInfo, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("stat: %w", err)
	}
	return info, nil
}

// ReadFile reads path with os.ReadFile.
func (OSFiles) ReadFile(_ context.Context, path string) ([]byte, error) {
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return nil, fmt.Errorf("read: %w", err)
	}
	return data, nil
}

// Stamp is the context stamp in effect for a folder: the folder that carries it and the env its settings file sets.
// The zero value is no stamp.
type Stamp struct {
	Folder string
	Env    map[string]string
}

// BaseURL returns the stamp's ANTHROPIC_BASE_URL, or "" for no stamp.
func (s Stamp) BaseURL() string {
	return s.Env["ANTHROPIC_BASE_URL"]
}

// Find returns the stamp in effect for dir. dir is resolved through its symlinks, and only the folders strictly below
// home are searched: dir, then each folder above it up to home, and home's own settings never count. A folder is
// stamped when its .claude/settings.local.json or .claude/settings.json sets env.ANTHROPIC_BASE_URL to a non-empty
// string, and the nearest stamping file wins with its whole env. When no folder stamps and dir lies in a linked git
// worktree, the search continues from the worktree's primary checkout. An empty or relative home, an empty or relative
// dir, and a dir that is not below home have no stamp. A settings or git file that exists but cannot be read, including
// a dangling symlink, and a settings file that does not parse or whose env has the wrong shape, are errors that name the
// file. A worktree link that does not lead to its primary checkout is an error that names the broken path; see
// LinkedWorktreePrimary. Every path is read through files, the file system of the machine dir is on.
func Find(ctx context.Context, files Files, home, dir string) (Stamp, error) {
	root, ok := resolveHome(ctx, files, home)
	if !ok || !filepath.IsAbs(dir) {
		return Stamp{}, nil
	}
	resolvedDir, err := files.EvalSymlinks(ctx, dir)
	if err != nil {
		return Stamp{}, fmt.Errorf("stamp: resolve %s: %w", dir, err)
	}
	if !strings.HasPrefix(resolvedDir, root+string(filepath.Separator)) {
		return Stamp{}, nil
	}
	stamp, err := stampFrom(ctx, files, root, resolvedDir)
	if err != nil || stamp.Folder != "" {
		return stamp, err
	}
	primary, err := LinkedWorktreePrimary(ctx, files, home, dir)
	if err != nil || primary == "" {
		return Stamp{}, err
	}
	resolvedPrimary, err := files.EvalSymlinks(ctx, primary)
	if err != nil {
		return Stamp{}, fmt.Errorf("stamp: resolve %s: %w", primary, err)
	}
	return stampFrom(ctx, files, root, resolvedPrimary)
}

// Settings returns the settings document, as JSON, that disables hooks when disableAllHooks is set, sets env, and
// excludes the memory files in claudeMdExcludes from what the session loads. Each part is omitted when it is false or
// empty, so no settings yields "{}".
func Settings(disableAllHooks bool, env map[string]string, claudeMdExcludes []string) string {
	doc := struct {
		DisableAllHooks  bool              `json:"disableAllHooks,omitempty"`
		Env              map[string]string `json:"env,omitempty"`
		ClaudeMdExcludes []string          `json:"claudeMdExcludes,omitempty"`
	}{disableAllHooks, env, claudeMdExcludes}
	data, err := json.Marshal(doc)
	if err != nil {
		// Unreachable: a bool and a map of strings always marshal. An empty result is not a settings document, so a
		// caller fails visibly rather than running with settings it did not mean to set.
		return ""
	}
	return string(data)
}

// HeadlessSettings returns the settings document, as JSON, of a headless session: env, omitted when empty, and a
// PreToolUse hook on the cron tools, CronCreate, CronDelete and CronList. The hook runs `vada hook cron`, with the
// executable quoted for a POSIX shell, and blocks the tool call when the hook fails.
func HeadlessSettings(env map[string]string, executable string) string {
	type command struct {
		Type      string `json:"type"`
		Command   string `json:"command"`
		Timeout   int    `json:"timeout"`
		OnFailure string `json:"onFailure"`
	}
	type matcher struct {
		Matcher string    `json:"matcher"`
		Hooks   []command `json:"hooks"`
	}
	doc := struct {
		Env   map[string]string    `json:"env,omitempty"`
		Hooks map[string][]matcher `json:"hooks"`
	}{env, map[string][]matcher{"PreToolUse": {{
		Matcher: "CronCreate|CronDelete|CronList",
		Hooks: []command{{
			Type:      hookCommand,
			Command:   shellQuote(executable) + " hook cron",
			Timeout:   10,
			OnFailure: "block",
		}},
	}}}}
	data, err := json.Marshal(doc)
	if err != nil {
		// Unreachable: strings, ints and maps of strings always marshal. An empty result is not a settings document, so
		// a caller fails visibly rather than running with settings it did not mean to set.
		return ""
	}
	return string(data)
}

// shellQuote quotes s as one single-quoted POSIX shell word. Each embedded single quote closes the quoting, is escaped,
// and reopens it.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// UserMemory returns the path of the user's CLAUDE.md, the memory file claude loads from its config directory. When
// configDir is set, the path is configDir made absolute with CLAUDE.md joined to it; otherwise it is .claude/CLAUDE.md
// under home, which must be an absolute path. Neither form resolves symlinks, so the path names the file as the
// config directory is named, and a CLAUDE.md that is a symlink is named by the symlink.
func UserMemory(home, configDir string) (string, error) {
	if configDir != "" {
		abs, err := filepath.Abs(configDir)
		if err != nil {
			return "", fmt.Errorf("stamp: config dir %s: %w", configDir, err)
		}
		return filepath.Join(abs, "CLAUDE.md"), nil
	}
	if !filepath.IsAbs(home) {
		return "", fmt.Errorf("stamp: home %q is not an absolute path", home)
	}
	return filepath.Join(home, ".claude", "CLAUDE.md"), nil
}

// resolveHome returns home with its symlinks resolved. It reports false for an empty or relative home, for the root
// directory, and for a home that does not resolve through files.
func resolveHome(ctx context.Context, files Files, home string) (string, bool) {
	if !filepath.IsAbs(home) {
		return "", false
	}
	resolved, err := files.EvalSymlinks(ctx, home)
	if err != nil || resolved == string(filepath.Separator) {
		return "", false
	}
	return resolved, true
}

// stampFrom returns the nearest stamp at folder or above it, below root. The walk stops at root, which never counts,
// and a folder outside root has no stamp.
func stampFrom(ctx context.Context, files Files, root, folder string) (Stamp, error) {
	below := root + string(filepath.Separator)
	for current := folder; strings.HasPrefix(current, below); current = filepath.Dir(current) {
		stamp, err := folderStamp(ctx, files, current)
		if err != nil || stamp.Folder != "" {
			return stamp, err
		}
	}
	return Stamp{}, nil
}

// folderStamp returns folder's stamp: its .claude/settings.local.json is read before its .claude/settings.json, and the
// first of them that sets env.ANTHROPIC_BASE_URL to a non-empty string stamps the folder. A folder with no .claude, or
// with a .claude that is not a directory, has no stamp and no error. A .claude symlink whose target is missing is an
// error naming .claude, so the folder refuses rather than being skipped. A settings path that Lstat does not find, or has
// a component above it that is not a directory, is skipped. One that Lstat finds, including a symlink whose target is
// missing, must be readable.
func folderStamp(ctx context.Context, files Files, folder string) (Stamp, error) {
	if err := danglingClaude(ctx, files, folder); err != nil {
		return Stamp{}, err
	}
	for _, name := range []string{"settings.local.json", "settings.json"} {
		path := filepath.Join(folder, ".claude", name)
		if _, err := files.Lstat(ctx, path); err != nil {
			if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
				continue
			}
			return Stamp{}, fmt.Errorf("stamp: read %s: %w", path, err)
		}
		data, err := files.ReadFile(ctx, filepath.Clean(path))
		if err != nil {
			return Stamp{}, fmt.Errorf("stamp: read %s: %w", path, err)
		}
		env, ok, err := settingsEnv(data)
		if err != nil {
			return Stamp{}, fmt.Errorf("stamp: parse %s: %w", path, err)
		}
		if ok {
			return Stamp{Folder: folder, Env: env}, nil
		}
	}
	return Stamp{}, nil
}

// danglingClaude returns an error naming folder's .claude when it is a symlink whose target cannot be stat'd, a dangling
// symlink included. A .claude that Lstat does not find, or that is not a directory, is nil, as is any other .claude: the
// settings reads in folderStamp decide those. Any other Lstat failure is an error naming .claude.
func danglingClaude(ctx context.Context, files Files, folder string) error {
	claude := filepath.Join(folder, ".claude")
	info, err := files.Lstat(ctx, claude)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			return nil
		}
		return fmt.Errorf("stamp: read %s: %w", claude, err)
	}
	if info.Mode()&fs.ModeSymlink == 0 {
		return nil
	}
	if _, err = files.Stat(ctx, claude); err != nil {
		return fmt.Errorf("stamp: read %s: %w", claude, err)
	}
	return nil
}

// settingsEnv returns the env of a settings file's data and whether that file stamps: env.ANTHROPIC_BASE_URL is a
// non-empty string. Data that is not a JSON object is an error, and so is a stamping env with a value that is not a
// string, since the env is carried whole into the session. An absent env, or an env without ANTHROPIC_BASE_URL, is no
// stamp.
func settingsEnv(data []byte) (map[string]string, bool, error) {
	var settings map[string]json.RawMessage
	if err := json.Unmarshal(data, &settings); err != nil {
		return nil, false, fmt.Errorf("settings: %w", err)
	}
	stamps, err := stampsEnv(settings["env"])
	if err != nil || !stamps {
		return nil, false, err
	}
	var values map[string]string
	if err = json.Unmarshal(settings["env"], &values); err != nil {
		return nil, false, fmt.Errorf("env: %w", err)
	}
	return values, true, nil
}

// stampsEnv reports whether raw, the env value of a settings file, stamps: it is an object whose ANTHROPIC_BASE_URL is a
// non-empty string. An absent env, or an env without ANTHROPIC_BASE_URL, is no stamp. An env that is present but not an
// object, and a base URL that is present but not a string, are errors, including JSON null.
func stampsEnv(raw json.RawMessage) (bool, error) {
	if raw == nil {
		return false, nil
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return false, fmt.Errorf("env: %w", err)
	}
	env, ok := value.(map[string]any)
	if !ok {
		return false, errors.New("env: not an object")
	}
	base, present := env["ANTHROPIC_BASE_URL"]
	if !present {
		return false, nil
	}
	baseURL, ok := base.(string)
	if !ok {
		return false, errors.New("env: ANTHROPIC_BASE_URL is not a string")
	}
	return baseURL != "", nil
}

// LinkedWorktreePrimary returns the primary checkout of the linked worktree that dir lies in. home and dir are taken
// as Find takes them: each is resolved through its symlinks, and only the folders strictly below home are searched.
// It looks for a .git entry in dir or a folder above it below home, and the nearest one decides. The entry is followed
// through symlinks: a directory is an ordinary checkout, and any other kind that is not a regular file also ends the
// search with no worktree. A regular file is a worktree's .git file. An entry that cannot be followed, a dangling
// symlink included, is an error that names it. It returns "" when no linked worktree is named, including when an
// empty or relative home, an empty or relative dir, or a dir that is not below home is given. Every path is read through
// files, the file system of the machine dir is on.
func LinkedWorktreePrimary(ctx context.Context, files Files, home, dir string) (string, error) {
	root, ok := resolveHome(ctx, files, home)
	if !ok || !filepath.IsAbs(dir) {
		return "", nil
	}
	resolved, resolveErr := files.EvalSymlinks(ctx, dir)
	if resolveErr != nil {
		return "", fmt.Errorf("stamp: resolve %s: %w", dir, resolveErr)
	}
	below := root + string(filepath.Separator)
	for folder := resolved; strings.HasPrefix(folder, below); folder = filepath.Dir(folder) {
		entry := filepath.Join(folder, ".git")
		_, err := files.Lstat(ctx, entry)
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("stamp: read %s: %w", entry, err)
		}
		info, err := files.Stat(ctx, entry)
		if err != nil {
			return "", fmt.Errorf("stamp: read %s: %w", entry, err)
		}
		if !info.Mode().IsRegular() {
			return "", nil
		}
		return worktreePrimary(ctx, files, entry)
	}
	return "", nil
}

// worktreePrimary returns the primary checkout of the linked worktree whose .git file is entry: the parent of the
// common git directory that the gitdir line names. The gitdir must be a directory. When it has a commondir file, that
// file must be readable, non-empty and name a directory, and the parent of the directory it names is the primary. When
// it has no commondir, it names no worktree and returns "" if it holds an objects directory, as a submodule's or a
// separate git directory does; without one it is an error naming the gitdir. A file with no gitdir line is an error
// naming the file. Every path is read through files.
func worktreePrimary(ctx context.Context, files Files, entry string) (string, error) {
	data, err := files.ReadFile(ctx, filepath.Clean(entry))
	if err != nil {
		return "", fmt.Errorf("stamp: read %s: %w", entry, err)
	}
	line, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir:")
	gitdir := strings.TrimSpace(line)
	if !ok || gitdir == "" {
		return "", fmt.Errorf("stamp: %s names no gitdir", entry)
	}
	if !filepath.IsAbs(gitdir) {
		gitdir = filepath.Join(filepath.Dir(entry), gitdir)
	}
	if dirErr := requireDir(ctx, files, gitdir); dirErr != nil {
		return "", dirErr
	}
	commonFile := filepath.Join(gitdir, "commondir")
	if _, err = files.Lstat(ctx, commonFile); errors.Is(err, fs.ErrNotExist) {
		objects, statErr := files.Stat(ctx, filepath.Join(gitdir, "objects"))
		if statErr != nil {
			return "", fmt.Errorf("stamp: gitdir %s has neither commondir nor objects: %w", gitdir, statErr)
		}
		if !objects.IsDir() {
			return "", fmt.Errorf("stamp: gitdir %s has neither commondir nor objects", gitdir)
		}
		return "", nil
	}
	common, err := files.ReadFile(ctx, commonFile)
	if err != nil {
		return "", fmt.Errorf("stamp: read %s: %w", commonFile, err)
	}
	shared := strings.TrimSpace(string(common))
	if shared == "" {
		return "", fmt.Errorf("stamp: %s is empty", commonFile)
	}
	if !filepath.IsAbs(shared) {
		shared = filepath.Join(gitdir, shared)
	}
	if dirErr := requireDir(ctx, files, shared); dirErr != nil {
		return "", dirErr
	}
	return filepath.Dir(shared), nil
}

// requireDir fails unless path, read through files, is a directory once symlinks are followed. A path that does not
// exist, or that lies below a file, is an error that names it.
func requireDir(ctx context.Context, files Files, path string) error {
	info, err := files.Stat(ctx, path)
	if err != nil {
		return fmt.Errorf("stamp: stat %s: %w", path, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("stamp: %s is not a directory", path)
	}
	return nil
}

const hookCommand = "command"

// LanguageSettings preserves the stamp and cron hook while replacing ambient LSP plugins.
func LanguageSettings(settings, binary, home, dir string, readOnly bool) (string, error) {
	var doc struct {
		Env    json.RawMessage `json:"env,omitempty"`
		Memory json.RawMessage `json:"claudeMdExcludes,omitempty"`
		Hooks  struct {
			Pre  json.RawMessage `json:"PreToolUse,omitempty"`  //nolint:tagliatelle // Claude hook event.
			Post any             `json:"PostToolUse,omitempty"` //nolint:tagliatelle // Claude hook event.
		} `json:"hooks,omitzero"`
		Disabled map[string]bool `json:"enabledPlugins,omitempty"`
	}
	if err := json.Unmarshal([]byte(settings), &doc); err != nil {
		return "", fmt.Errorf("read launch settings: %w", err)
	}
	disabled, err := disabledPlugins(home, dir)
	if err != nil {
		return "", err
	}
	doc.Disabled = disabled
	if !readOnly {
		cmd := shellQuote(binary) + " language-hook"
		doc.Hooks.Post = []any{
			map[string]any{
				"matcher": "Edit|Write|MultiEdit",
				"hooks":   []any{map[string]any{"type": hookCommand, hookCommand: cmd}},
			},
		}
	}
	data, err := json.Marshal(doc)
	if err != nil {
		return "", fmt.Errorf("encode language settings: %w", err)
	}
	return string(data), nil
}

func disabledPlugins(home, dir string) (map[string]bool, error) {
	disabled := map[string]bool{}
	for _, base := range []string{home, dir} {
		for _, file := range []string{"settings.json", "settings.local.json"} {
			data, err := os.ReadFile(
				filepath.Join(base, ".claude", file),
			) // #nosec G304 -- launch settings under this user or project.
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			var plugins struct {
				Enabled map[string]any `json:"enabledPlugins"`
			}
			if err != nil || json.Unmarshal(data, &plugins) != nil {
				return nil, fmt.Errorf("cannot isolate language plugins in %s", file)
			}
			for name := range plugins.Enabled {
				if strings.Contains(strings.ToLower(name), "lsp") {
					disabled[name] = false
				}
			}
		}
	}
	return disabled, nil
}
