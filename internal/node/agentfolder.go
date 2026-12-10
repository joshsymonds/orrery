package node

import (
	"context"
	"errors"
	"fmt"
	"io/fs"

	"github.com/joshsymonds/orrery/internal/agents"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// errAgentFolderWrite is the error of each write that agentFiles refuses: resolving an agent name only reads.
var errAgentFolderWrite = errors.New("node: agent folder resolution reads files and writes none")

// agentFolder answers agent_folder: whether the agent name spec names resolves on this machine, as agents.Resolve walks it
// through the agent's read roots. The directories the name is resolved in are checked first, the way a read-only file call
// naming them is checked, so a directory outside the roots is refused with errOutside and nothing is read. Each read the walk
// makes is then checked by agentFiles. A name that does not resolve is answered with the places checked for it, and any other
// error the walk meets, a read or parse error or a read it refuses, is answered as its text.
func (a *Agent) agentFolder(ctx context.Context, spec *fleetv1.AgentFolder, result *fleetv1.Result) error {
	if spec == nil {
		return errors.New("node: agent_folder names no agent")
	}
	paths := []string{spec.GetDir(), spec.GetHome()}
	for _, optional := range []string{spec.GetConfigDir(), spec.GetManaged()} {
		if optional != "" {
			paths = append(paths, optional)
		}
	}
	for _, path := range paths {
		if err := a.checkRead(fleetv1.FileOperation_FILE_OPERATION_EVAL_SYMLINKS, path); err != nil {
			return err
		}
	}
	err := agents.Resolve(ctx, spec.GetName(), agents.Where{
		Dir:       spec.GetDir(),
		Home:      spec.GetHome(),
		ConfigDir: spec.GetConfigDir(),
		Managed:   spec.GetManaged(),
		Files:     agentFiles{agent: a},
	})
	if ctxErr := ctx.Err(); ctxErr != nil {
		return fmt.Errorf("node: agent folder %s: %w", spec.GetName(), ctxErr)
	}
	var unresolved *agents.UnresolvedError
	answer := &fleetv1.AgentFolderAnswer{}
	switch {
	case err == nil:
		answer.Resolves = true
	case errors.As(err, &unresolved):
		answer.Checked = unresolved.Checked
	default:
		answer.ReadError = err.Error()
	}
	result.Answer = &fleetv1.Result_AgentFolder{AgentFolder: answer}
	return nil
}

// agentFiles is the hostexec.Files that agent_folder resolves a name through: this machine's files, each read checked for its
// operation by checkRead, as a File Work of that operation is checked, and each write refused. It is not an AgentFolders, so
// agents.Resolve walks it as it walks a local file system, and reads no place the walk would not reach.
type agentFiles struct {
	agent *Agent
}

// check returns nil when the read op may name path, and the error that ends the read when ctx has ended or checkRead refuses
// path. A read that is not begun once ctx ends is not begun at all, so the walk stops at its next read.
func (f agentFiles) check(ctx context.Context, op fleetv1.FileOperation, path string) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("node: agent folder read of %s: %w", path, err)
	}
	return f.agent.checkRead(op, path)
}

// ReadFile reads the file at path, when checkRead admits it.
func (f agentFiles) ReadFile(ctx context.Context, path string) ([]byte, error) {
	if err := f.check(ctx, fleetv1.FileOperation_FILE_OPERATION_READ, path); err != nil {
		return nil, err
	}
	data, err := f.agent.cfg.Local.ReadFile(ctx, path)
	return data, fileErr(err)
}

// ReadRooted reads the regular file name inside root, when checkRead admits root, as a read-rooted File Work does.
func (f agentFiles) ReadRooted(ctx context.Context, root, name string) ([]byte, error) {
	if err := f.check(ctx, fleetv1.FileOperation_FILE_OPERATION_READ_ROOTED, root); err != nil {
		return nil, err
	}
	data, err := f.agent.cfg.Local.ReadRooted(ctx, root, name)
	return data, fileErr(err)
}

// Stat describes the file at path, following symlinks, when checkRead admits it.
func (f agentFiles) Stat(ctx context.Context, path string) (fs.FileInfo, error) {
	if err := f.check(ctx, fleetv1.FileOperation_FILE_OPERATION_STAT, path); err != nil {
		return nil, err
	}
	info, err := f.agent.cfg.Local.Stat(ctx, path)
	return info, fileErr(err)
}

// Lstat describes the file at path without following a final symlink, when checkRead admits it.
func (f agentFiles) Lstat(ctx context.Context, path string) (fs.FileInfo, error) {
	if err := f.check(ctx, fleetv1.FileOperation_FILE_OPERATION_LSTAT, path); err != nil {
		return nil, err
	}
	info, err := f.agent.cfg.Local.Lstat(ctx, path)
	return info, fileErr(err)
}

// ReadDir lists the directory at path, when checkRead admits it.
func (f agentFiles) ReadDir(ctx context.Context, path string) ([]fs.DirEntry, error) {
	if err := f.check(ctx, fleetv1.FileOperation_FILE_OPERATION_READ_DIR, path); err != nil {
		return nil, err
	}
	entries, err := f.agent.cfg.Local.ReadDir(ctx, path)
	return entries, fileErr(err)
}

// EvalSymlinks returns path with every symlink in it resolved, when checkRead admits it.
func (f agentFiles) EvalSymlinks(ctx context.Context, path string) (string, error) {
	if err := f.check(ctx, fleetv1.FileOperation_FILE_OPERATION_EVAL_SYMLINKS, path); err != nil {
		return "", err
	}
	resolved, err := f.agent.cfg.Local.EvalSymlinks(ctx, path)
	return resolved, fileErr(err)
}

// WriteFile refuses: resolving an agent name writes nothing.
func (agentFiles) WriteFile(context.Context, string, []byte, fs.FileMode) error {
	return errAgentFolderWrite
}

// Symlink refuses: resolving an agent name writes nothing.
func (agentFiles) Symlink(context.Context, string, string) error {
	return errAgentFolderWrite
}

// MkdirTemp refuses: resolving an agent name writes nothing.
func (agentFiles) MkdirTemp(context.Context, string, string) (string, error) {
	return "", errAgentFolderWrite
}

// MkdirAll refuses: resolving an agent name writes nothing.
func (agentFiles) MkdirAll(context.Context, string, fs.FileMode) error {
	return errAgentFolderWrite
}

// Remove refuses: resolving an agent name writes nothing.
func (agentFiles) Remove(context.Context, string) error {
	return errAgentFolderWrite
}

// RemoveAll refuses: resolving an agent name writes nothing.
func (agentFiles) RemoveAll(context.Context, string) error {
	return errAgentFolderWrite
}
