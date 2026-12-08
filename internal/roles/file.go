package roles

import (
	"errors"
)

// HarnessClaude is the harness that runs a role's sessions through claude, the only harness orrery runs.
const HarnessClaude = "claude"

// ErrNoRole is the error for a role the role file does not define. An error that wraps it lists the roles the file
// defines.
var ErrNoRole = errors.New("no such role")

// errNotImplemented is returned by the functions whose bodies are not written yet.
var errNotImplemented = errors.New("roles: not implemented")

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
}

// File is the role file as read: its path and the roles it defines, by name.
type File struct {
	Path  string
	Roles map[string]Role
}

// Path returns the role file's path: $XDG_CONFIG_HOME/orrery/role-definitions.toml when XDG_CONFIG_HOME is set, else
// $HOME/.config/orrery/role-definitions.toml.
func Path(_ func(string) string) (string, error) {
	return "", errNotImplemented
}

// ReadFile reads and decodes the role file at path. An absent file and a file that does not parse are errors that
// name it.
func ReadFile(_ string) (File, error) {
	return File{}, errNotImplemented
}

// Read reads the role file that Path returns for getenv.
func Read(_ func(string) string) (File, error) {
	return File{}, errNotImplemented
}

// Get returns the role the file that Read returns for getenv defines under name. An error for a role the file does not
// define wraps ErrNoRole and lists the defined roles.
func Get(_ func(string) string, _ string) (Role, error) {
	return Role{}, errNotImplemented
}

// GetOr returns the role the file that Read returns for getenv defines under role. It returns the Role of fallback,
// whose Name is fallback, only when the file has no table for role.
func GetOr(_ func(string) string, _, _ string) (Role, error) {
	return Role{}, errNotImplemented
}

// Get returns the role name the file defines. An error for a role the file does not define wraps ErrNoRole and lists
// the defined roles.
func (File) Get(_ string) (Role, error) {
	return Role{}, errNotImplemented
}

// Names returns the names of the roles the file defines, sorted.
func (f File) Names() []string {
	return nil
}
