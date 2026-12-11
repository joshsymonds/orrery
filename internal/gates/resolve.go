package gates

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/pools"
)

// SourceEpic and SourceProject name the file a gate resolved from.
const (
	SourceEpic    = "epic"
	SourceProject = "project"
)

// ErrUnknown is wrapped by the error Resolve returns when neither file defines the name.
var ErrUnknown = errors.New("unknown gate")

// Resolved is a gate with the file that defines it. Source is SourceEpic or SourceProject, and File is that file's
// path.
type Resolved struct {
	Gate
	Source string
	File   string
}

// Resolve finds the gate named name. The epic's gatesFile is read first when it is not empty, through host, and a
// missing or unreadable file is an error. Only when that file does not define name does Resolve discover the project
// for dir and read its project file. A name neither file defines is an error wrapping ErrUnknown that names every file
// searched. getenv reads the environment for the machine pool file that discovery consults.
func Resolve(
	ctx context.Context, host hostexec.Host, name, gatesFile, dir string, getenv func(string) string,
) (Resolved, error) {
	var searched []string
	if gatesFile != "" {
		searched = append(searched, gatesFile)
		gates, err := readGates(ctx, host, gatesFile, ParseFile)
		if err != nil {
			return Resolved{}, err
		}
		if g, ok := findGate(gates, name); ok {
			return Resolved{Gate: g, Source: SourceEpic, File: gatesFile}, nil
		}
	}
	return resolveProject(ctx, host, name, dir, getenv, searched)
}

// ResolveDefined finds the gate named name in defined, the gate data an epic carries. A name defined there resolves
// from it with no file read. Otherwise the project file for dir is read through host as Resolve reads it. A name
// neither defines is an error wrapping ErrUnknown that names the epic's gates when defined is not empty, and the
// project file when one exists.
func ResolveDefined(
	ctx context.Context,
	host hostexec.Host,
	name string,
	defined []Gate,
	dir string,
	getenv func(string) string,
) (Resolved, error) {
	if g, ok := findGate(defined, name); ok {
		return Resolved{Gate: g, Source: SourceEpic}, nil
	}
	var searched []string
	if len(defined) > 0 {
		searched = append(searched, "the epic's gates")
	}
	return resolveProject(ctx, host, name, dir, getenv, searched)
}

// resolveProject finds name in the project file that pools.Discover finds for dir on host. searched names the sources
// the caller consulted before the project file. A name the project file does not define is an error wrapping
// ErrUnknown that names searched and the project file.
func resolveProject(
	ctx context.Context,
	host hostexec.Host,
	name, dir string,
	getenv func(string) string,
	searched []string,
) (Resolved, error) {
	files, err := pools.Discover(ctx, host, dir, getenv)
	if err != nil {
		return Resolved{}, fmt.Errorf("find the project for %s: %w", dir, err)
	}
	if files.ProjectFile != "" {
		searched = append(searched, files.ProjectFile)
		projectGates, readErr := readGates(ctx, host, files.ProjectFile, ParseProject)
		if readErr != nil {
			return Resolved{}, readErr
		}
		if g, ok := findGate(projectGates, name); ok {
			return Resolved{Gate: g, Source: SourceProject, File: files.ProjectFile}, nil
		}
	}
	if len(searched) == 0 {
		return Resolved{}, fmt.Errorf("gate %q: %w: no gates file or project file for %s", name, ErrUnknown, dir)
	}
	return Resolved{}, fmt.Errorf("gate %q: %w: searched %s", name, ErrUnknown, strings.Join(searched, ", "))
}

// projectRel is the path of the project file, relative to the root of its repository.
const projectRel = ".orrery/project.toml"

// ResolveAtBase finds the gate named name for an epic whose project file is read at base, the epic's base commit, in
// the git repository repository. A name defined in defined resolves from it with no read, as ResolveDefined resolves
// it. Otherwise the project file is read as it stands at base and never from the working tree, so an edit or a branch
// switch in the checkout does not change the gate. A base that holds no project file defines no gates. A name neither
// defines is an error wrapping ErrUnknown that names the epic's gates when defined is not empty, and the label
// <base>:.orrery/project.toml when base holds the file.
func ResolveAtBase(
	ctx context.Context,
	host hostexec.Host,
	name string,
	defined []Gate,
	repository, base string,
) (Resolved, error) {
	if g, ok := findGate(defined, name); ok {
		return Resolved{Gate: g, Source: SourceEpic}, nil
	}
	if base == "" {
		return Resolved{}, fmt.Errorf("gate %q: there is no base to read the project file at", name)
	}
	var searched []string
	if len(defined) > 0 {
		searched = append(searched, "the epic's gates")
	}
	data, found, err := readProjectAtBase(ctx, host, repository, base)
	if err != nil {
		return Resolved{}, err
	}
	if found {
		label := base + ":" + projectRel
		searched = append(searched, label)
		projectGates, parseErr := ParseProject(label, data)
		if parseErr != nil {
			return Resolved{}, parseErr
		}
		if g, ok := findGate(projectGates, name); ok {
			return Resolved{Gate: g, Source: SourceProject, File: label}, nil
		}
	}
	if len(searched) == 0 {
		return Resolved{}, fmt.Errorf("gate %q: %w: no gates file or project file at %s", name, ErrUnknown, base)
	}
	return Resolved{}, fmt.Errorf("gate %q: %w: searched %s", name, ErrUnknown, strings.Join(searched, ", "))
}

// readProjectAtBase reads the project file as it stands at base in repository, through host, and returns its exact
// bytes. found is false when base holds no project file. A listing that is not a regular file is an error.
func readProjectAtBase(
	ctx context.Context, host hostexec.Host, repository, base string,
) (data []byte, found bool, err error) {
	listing, err := host.Git(ctx, hostexec.GitCall{
		Dir:  repository,
		Args: []string{"ls-tree", "--full-tree", base, "--", projectRel},
	})
	if err != nil {
		return nil, false, fmt.Errorf("list %s at %s: %w", projectRel, base, err)
	}
	if len(listing) == 0 {
		return nil, false, nil
	}
	// A listing is "<mode> <type> <object>\t<path>", and its mode is the first field.
	mode, _, _ := strings.Cut(string(listing), " ")
	if mode != "100644" && mode != "100755" {
		return nil, false, fmt.Errorf("%s at %s is not a regular file: mode %s", projectRel, base, mode)
	}
	data, err = host.Git(ctx, hostexec.GitCall{
		Dir:  repository,
		Args: []string{"cat-file", "blob", base + ":" + projectRel},
	})
	if err != nil {
		return nil, false, fmt.Errorf("read %s at %s: %w", projectRel, base, err)
	}
	return data, true, nil
}

// readGates reads the file at path through host and parses it with parse. A parse error is returned as parse made it.
func readGates(
	ctx context.Context, host hostexec.Host, path string, parse func(string, []byte) ([]Gate, error),
) ([]Gate, error) {
	data, err := host.ReadFile(ctx, path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return parse(path, data)
}

// findGate returns the gate named name from gates and whether one exists.
func findGate(gates []Gate, name string) (Gate, bool) {
	i := slices.IndexFunc(gates, func(g Gate) bool { return g.Name == name })
	if i < 0 {
		return Gate{}, false
	}
	return gates[i], true
}
