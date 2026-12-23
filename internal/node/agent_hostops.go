package node

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"time"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// git answers with the result of the git run that spec describes, which the agent's Local runs inside its allowed
// directories, with spec's WaitDelay. A run that git ends with a non-zero exit, or a kill, answers with git's exit
// code, stdout and stderr. A git that could not start answers with Started false, and the Result's detail says why.
func (a *Agent) git(ctx context.Context, spec *fleetv1.GitSpec, result *fleetv1.Result) error {
	if spec == nil {
		return errors.New("node: git op names no git run")
	}
	if err := a.checkPaths(spec.GetDir()); err != nil {
		return err
	}
	out, err := a.cfg.Local.Git(ctx, hostexec.GitCall{
		Dir:       spec.GetDir(),
		Args:      spec.GetArgs(),
		Env:       spec.GetEnv(),
		Stdin:     spec.GetStdin(),
		Remote:    spec.GetRemote(),
		WaitDelay: time.Duration(spec.GetWaitDelay()),
	})
	var gitErr *hostexec.GitError
	switch {
	case err == nil:
		result.Answer = &fleetv1.Result_Git{Git: &fleetv1.GitAnswer{Started: true, Stdout: out}}
	case errors.As(err, &gitErr):
		result.Answer = &fleetv1.Result_Git{Git: &fleetv1.GitAnswer{
			Started:  true,
			ExitCode: int64(gitErr.ExitCode),
			Stdout:   gitErr.Stdout,
			Stderr:   gitErr.Stderr,
		}}
	default:
		result.Answer = &fleetv1.Result_Git{Git: &fleetv1.GitAnswer{}}
		result.Detail = err.Error()
	}
	return nil
}

// file answers with the result of the file-system method that spec names, which the agent's Local calls inside its
// allowed directories. An fs error of a kind FileErrno names is answered in the result's error, and any other error
// fails.
func (a *Agent) file(ctx context.Context, spec *fleetv1.FileSpec, result *fleetv1.Result) error {
	if spec == nil {
		return errors.New("node: file op names no file spec")
	}
	if err := a.checkFile(spec); err != nil {
		return err
	}
	answer, err := a.runFile(ctx, spec)
	if err != nil {
		errno := fileErrno(err)
		if errno == fleetv1.FileErrno_FILE_ERRNO_UNSPECIFIED {
			return err
		}
		answer = &fleetv1.FileAnswer{Error: errno}
	}
	result.Answer = &fleetv1.Result_File{File: answer}
	return nil
}

// checkFile returns nil when every path that spec names lies under one of the agent's allowed directories, or, for an op
// that only reads, in a place checkRead allows. A read rooted names its root, which the read opens without following a
// symlink.
func (a *Agent) checkFile(spec *fleetv1.FileSpec) error {
	switch op := spec.GetOperation(); op {
	case fleetv1.FileOperation_FILE_OPERATION_READ_ROOTED:
		return a.checkRead(op, spec.GetRoot())
	case fleetv1.FileOperation_FILE_OPERATION_READ, fleetv1.FileOperation_FILE_OPERATION_STAT,
		fleetv1.FileOperation_FILE_OPERATION_LSTAT, fleetv1.FileOperation_FILE_OPERATION_READ_DIR,
		fleetv1.FileOperation_FILE_OPERATION_EVAL_SYMLINKS:
		return a.checkRead(op, spec.GetPath())
	default:
		return a.checkPaths(spec.GetPath())
	}
}

// runFile calls the one file-system method that spec names on the agent's Local, and returns the answer it gives. An op
// that names no method this agent serves is an error.
func (a *Agent) runFile(ctx context.Context, spec *fleetv1.FileSpec) (*fleetv1.FileAnswer, error) {
	switch spec.GetOperation() {
	case fleetv1.FileOperation_FILE_OPERATION_READ,
		fleetv1.FileOperation_FILE_OPERATION_READ_ROOTED,
		fleetv1.FileOperation_FILE_OPERATION_STAT,
		fleetv1.FileOperation_FILE_OPERATION_LSTAT,
		fleetv1.FileOperation_FILE_OPERATION_READ_DIR,
		fleetv1.FileOperation_FILE_OPERATION_EVAL_SYMLINKS:
		return a.readFile(ctx, spec)
	case fleetv1.FileOperation_FILE_OPERATION_WRITE, fleetv1.FileOperation_FILE_OPERATION_MKDIR_ALL,
		fleetv1.FileOperation_FILE_OPERATION_REMOVE_ALL:
		return a.changeFile(ctx, spec)
	default:
		return nil, fmt.Errorf("node: file op %s is not served", spec.GetOperation())
	}
}

// readFile calls the method that reads or describes what spec names. It returns what the method returned, with its fs
// errors kept for fileErrno.
func (a *Agent) readFile(ctx context.Context, spec *fleetv1.FileSpec) (*fleetv1.FileAnswer, error) {
	files := a.cfg.Local
	switch spec.GetOperation() {
	case fleetv1.FileOperation_FILE_OPERATION_READ:
		data, err := files.ReadFile(ctx, spec.GetPath())
		return &fleetv1.FileAnswer{Data: data}, fileErr(err)
	case fleetv1.FileOperation_FILE_OPERATION_READ_ROOTED:
		data, err := files.ReadRootedLimit(spec.GetRoot(), spec.GetName(), spec.GetMaxBytes())
		return &fleetv1.FileAnswer{Data: data}, fileErr(err)
	case fleetv1.FileOperation_FILE_OPERATION_STAT:
		return infoAnswer(files.Stat(ctx, spec.GetPath()))
	case fleetv1.FileOperation_FILE_OPERATION_LSTAT:
		return infoAnswer(files.Lstat(ctx, spec.GetPath()))
	case fleetv1.FileOperation_FILE_OPERATION_READ_DIR:
		return entriesAnswer(files.ReadDir(ctx, spec.GetPath()))
	default: // FILE_OPERATION_EVAL_SYMLINKS, the only other op readFile is called with.
		resolved, err := files.EvalSymlinks(ctx, spec.GetPath())
		return &fleetv1.FileAnswer{Path: resolved}, fileErr(err)
	}
}

// changeFile calls the method that writes or removes what spec names. Its answer carries no value.
func (a *Agent) changeFile(ctx context.Context, spec *fleetv1.FileSpec) (*fleetv1.FileAnswer, error) {
	files := a.cfg.Local
	perm := fs.FileMode(spec.GetPerm())
	switch spec.GetOperation() {
	case fleetv1.FileOperation_FILE_OPERATION_WRITE:
		return &fleetv1.FileAnswer{}, fileErr(files.WriteFile(ctx, spec.GetPath(), spec.GetData(), perm))
	case fleetv1.FileOperation_FILE_OPERATION_MKDIR_ALL:
		return &fleetv1.FileAnswer{}, fileErr(files.MkdirAll(ctx, spec.GetPath(), perm))
	default: // FILE_OPERATION_REMOVE_ALL, the only other op changeFile is called with.
		return &fleetv1.FileAnswer{}, fileErr(files.RemoveAll(ctx, spec.GetPath()))
	}
}

// infoAnswer is the answer of a stat or lstat that returned info and err.
func infoAnswer(info fs.FileInfo, err error) (*fleetv1.FileAnswer, error) {
	if err != nil {
		return nil, fileErr(err)
	}
	return &fleetv1.FileAnswer{Info: protoFileInfo(info)}, nil
}

// entriesAnswer is the answer of a read-dir that returned entries and err. Each entry's info is read, as the answer
// lists it.
func entriesAnswer(entries []fs.DirEntry, err error) (*fleetv1.FileAnswer, error) {
	if err != nil {
		return nil, fileErr(err)
	}
	answer := &fleetv1.FileAnswer{Entries: make([]*fleetv1.FileInfo, 0, len(entries))}
	for _, entry := range entries {
		info, infoErr := entry.Info()
		if infoErr != nil {
			return nil, fileErr(infoErr)
		}
		answer.Entries = append(answer.Entries, protoFileInfo(info))
	}
	return answer, nil
}

// fileErr names err as a file op's error, so that its message says where it came from. A nil err stays nil, and fileErrno
// still matches the error it wraps.
func fileErr(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("node: file op: %w", err)
}

// fileErrno returns the FileErrno of the kind of fs error err is, or FILE_ERRNO_UNSPECIFIED when err is none of the
// kinds FileErrno names.
func fileErrno(err error) fleetv1.FileErrno {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return fleetv1.FileErrno_FILE_ERRNO_NOT_EXIST
	case errors.Is(err, fs.ErrExist):
		return fleetv1.FileErrno_FILE_ERRNO_EXIST
	case errors.Is(err, fs.ErrPermission):
		return fleetv1.FileErrno_FILE_ERRNO_PERMISSION
	case errors.Is(err, hostexec.ErrNotRegular):
		return fleetv1.FileErrno_FILE_ERRNO_NOT_REGULAR
	default:
		return fleetv1.FileErrno_FILE_ERRNO_UNSPECIFIED
	}
}
