// Package roles reads role-definitions.toml, the role file: a TOML file whose top-level tables are roles, each naming
// the harness, model, effort, prompt and tools its sessions run with.
package roles

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

// HarnessClaude is the harness that runs a role's sessions through claude, the only harness orrery runs.
const HarnessClaude = "claude"

// ErrNoRole is the error for a role the role file does not define. An error that wraps it lists the roles the file
// defines.
var ErrNoRole = errors.New("no such role")

// roleNamePattern matches a role name: 1 to 64 ASCII letters, digits, '.', '_' or '-', not starting with '-'.
var roleNamePattern = regexp.MustCompile(`^[A-Za-z0-9._][A-Za-z0-9._-]{0,63}$`)

// Role is one role: the harness, model, effort, prompt and tools a role's sessions run with. Allow and Deny are the
// tools the role may and may not use. A nil Allow means every tool, and a non-nil Allow, even empty, means only those
// tools. Description is never read from the role file: Go sets it for an inline role.
type Role struct {
	Name        string
	Harness     string
	Model       string
	Effort      string
	Prompt      string
	Allow       []string
	Deny        []string
	Description string
	WriterGuide string
}

// File is the role file as read: its path and the roles it defines, by name.
type File struct {
	Path  string
	Roles map[string]Role
}

// roleTable is one role's table as the role file writes it. Every key the file may hold is named here, so a key that
// is not named is undecoded and refused.
type roleTable struct {
	Harness     string     `toml:"harness"`
	Model       string     `toml:"model"`
	Effort      string     `toml:"effort"`
	Prompt      string     `toml:"prompt"`
	WriterGuide string     `toml:"writer_guide"`
	Tools       toolsTable `toml:"tools"`
}

// toolsTable is a role's tools table. An absent list decodes to nil, and a present empty list to a non-nil empty slice.
type toolsTable struct {
	Allow []string `toml:"allow"`
	Deny  []string `toml:"deny"`
}

// Path returns the role file's path: $XDG_CONFIG_HOME/orrery/role-definitions.toml when XDG_CONFIG_HOME is set, else
// $HOME/.config/orrery/role-definitions.toml. It is an error when neither is set.
func Path(getenv func(string) string) (string, error) {
	config := getenv("XDG_CONFIG_HOME")
	if config == "" {
		home := getenv("HOME")
		if home == "" {
			return "", errors.New("neither XDG_CONFIG_HOME nor HOME is set")
		}
		config = filepath.Join(home, ".config")
	}
	return filepath.Join(config, "orrery", "role-definitions.toml"), nil
}

// Read reads the role file that Path returns for getenv. It reads the file on every call and caches nothing.
func Read(getenv func(string) string) (File, error) {
	path, err := Path(getenv)
	if err != nil {
		return File{}, err
	}
	return ReadFile(path)
}

// Get returns the role the file that Read returns for getenv defines under name. An error for a role the file does not
// define wraps ErrNoRole and lists the defined roles.
func Get(getenv func(string) string, name string) (Role, error) {
	file, err := Read(getenv)
	if err != nil {
		return Role{}, err
	}
	return file.Get(name)
}

// GetOr returns the first defined role in order. A malformed role never falls through.
func GetOr(getenv func(string) string, name string, fallbacks ...string) (Role, error) {
	file, err := Read(getenv)
	if err != nil {
		return Role{}, err
	}
	return file.GetOr(name, fallbacks...)
}

// GetOr resolves a role and its ordered alternatives from the same registry snapshot.
func (f File) GetOr(name string, fallbacks ...string) (Role, error) {
	for _, next := range fallbacks {
		if role, ok := f.Roles[name]; ok {
			return role, nil
		}
		name = next
	}
	return f.Get(name)
}

// Writer resolves a profile offered to the planner. Merely being a valid role does not authorize a writer.
func (f File) Writer(name string) (Role, error) {
	role, err := f.Get(name)
	if err != nil {
		return Role{}, err
	}
	if role.WriterGuide == "" {
		return Role{}, fmt.Errorf("role %q is not a writer profile", name)
	}
	return role, nil
}

// WriterLines describes eligible writers without copying system prompts or tool policy into a plan.
func (f File) WriterLines() []string {
	var lines []string
	for _, name := range f.Names() {
		role := f.Roles[name]
		if role.WriterGuide != "" {
			lines = append(lines, fmt.Sprintf("- %s (%s, %s): %s", name, role.Model, role.Effort, role.WriterGuide))
		}
	}
	return lines
}

// Get returns the role name the file defines. An error for a role the file does not define wraps ErrNoRole and lists
// the defined roles.
func (f File) Get(name string) (Role, error) {
	role, ok := f.Roles[name]
	if !ok {
		return Role{}, f.missingRole(name)
	}
	return role, nil
}

// Names returns the names of the roles the file defines, sorted.
func (f File) Names() []string {
	return slices.Sorted(maps.Keys(f.Roles))
}

// missingRole returns the error for a role the file does not define: it wraps ErrNoRole and lists the defined roles.
func (f File) missingRole(name string) error {
	defined := "none"
	if names := f.Names(); len(names) > 0 {
		defined = strings.Join(names, ", ")
	}
	return fmt.Errorf("role file %s: %w %q; it defines: %s", f.Path, ErrNoRole, name, defined)
}

// ReadFile decodes the controller's own registry. Execution hosts receive resolved roles, never this path.
func ReadFile(path string) (File, error) {
	var tables map[string]roleTable
	md, err := toml.DecodeFile(path, &tables)
	if errors.Is(err, fs.ErrNotExist) {
		return File{}, fmt.Errorf("no role file %s", path)
	}
	if err != nil {
		return File{}, fmt.Errorf("role file %s: %w", path, err)
	}
	if undecoded := md.Undecoded(); len(undecoded) > 0 {
		keys := make([]string, 0, len(undecoded))
		for _, key := range undecoded {
			keys = append(keys, key.String())
		}
		return File{}, fmt.Errorf("role file %s: unknown key %s", path, strings.Join(keys, ", "))
	}
	names := slices.Sorted(maps.Keys(tables))
	roles := make(map[string]Role, len(names))
	for _, name := range names {
		role, roleErr := roleFrom(path, name, tables[name], md.IsDefined(name, "harness"))
		if roleErr != nil {
			return File{}, roleErr
		}
		roles[name] = role
	}
	return File{Path: path, Roles: roles}, nil
}

// roleFrom returns the role that table defines under name. hasHarness reports whether the table sets its harness. Every
// error names path.
func roleFrom(path, name string, table roleTable, hasHarness bool) (Role, error) {
	if !roleNamePattern.MatchString(name) {
		return Role{}, fmt.Errorf("role file %s: role name %q is not 1 to 64 letters, digits, '.', '_' or '-', "+
			"not starting with '-'", path, name)
	}
	if !hasHarness {
		return Role{}, fmt.Errorf("role file %s: role %s names no harness; the harnesses are: %s",
			path, name, HarnessClaude)
	}
	if table.Harness != HarnessClaude {
		return Role{}, fmt.Errorf("role file %s: role %s has harness %q; the harnesses are: %s",
			path, name, table.Harness, HarnessClaude)
	}
	return Role{
		Name:        name,
		Harness:     table.Harness,
		Model:       table.Model,
		Effort:      table.Effort,
		Prompt:      table.Prompt,
		WriterGuide: strings.TrimSpace(table.WriterGuide),
		Allow:       table.Tools.Allow,
		Deny:        table.Tools.Deny,
	}, nil
}
