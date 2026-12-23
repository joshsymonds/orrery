package enginehost

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

// stepStampRemoteHome is the HOME of the step's host in TestStepStampIsReadOnTheStepsHost. No such path exists on
// this machine, so a stamp found under it was read through the host's files.
const stepStampRemoteHome = "/orrery-test-remote-home"

// stepStampHostFiles is the file system of another host: each path under stepStampRemoteHome is read from the same
// path under root on this machine, and every other path is missing.
type stepStampHostFiles struct {
	hostexec.Files
	root string
}

// local maps path to this machine, or reports false for a path outside the host's home.
func (f stepStampHostFiles) local(path string) (string, bool) {
	rest, ok := strings.CutPrefix(path, stepStampRemoteHome)
	if !ok {
		return "", false
	}
	return filepath.Join(f.root, rest), true
}

// EvalSymlinks resolves path on the host.
func (f stepStampHostFiles) EvalSymlinks(_ context.Context, path string) (string, error) {
	local, ok := f.local(path)
	if !ok {
		return "", &fs.PathError{Op: "lstat", Path: path, Err: fs.ErrNotExist}
	}
	resolved, err := filepath.EvalSymlinks(local)
	if err != nil {
		return "", err
	}
	root, err := filepath.EvalSymlinks(f.root)
	if err != nil {
		return "", err
	}
	return stepStampRemoteHome + strings.TrimPrefix(resolved, root), nil
}

// Lstat describes path on the host.
func (f stepStampHostFiles) Lstat(_ context.Context, path string) (fs.FileInfo, error) {
	local, ok := f.local(path)
	if !ok {
		return nil, &fs.PathError{Op: "lstat", Path: path, Err: fs.ErrNotExist}
	}
	return os.Lstat(local)
}

// Stat describes path on the host.
func (f stepStampHostFiles) Stat(_ context.Context, path string) (fs.FileInfo, error) {
	local, ok := f.local(path)
	if !ok {
		return nil, &fs.PathError{Op: "stat", Path: path, Err: fs.ErrNotExist}
	}
	return os.Stat(local)
}

// ReadFile reads path on the host.
func (f stepStampHostFiles) ReadFile(_ context.Context, path string) ([]byte, error) {
	local, ok := f.local(path)
	if !ok {
		return nil, &fs.PathError{Op: "open", Path: path, Err: fs.ErrNotExist}
	}
	return os.ReadFile(filepath.Clean(local))
}

// TestStepStampIsReadOnTheStepsHost binds the Haiku caller of a step whose folder is on another host. The folder and
// its stamp exist only on that host, under a HOME this machine does not have, so the bound caller carries the stamp's
// env only when the stamp was read through the step host's files, and a folder the host lacks fails naming it.
func TestStepStampIsReadOnTheStepsHost(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	stepGitTestWrite(t, filepath.Join(root, "stamped"), filepath.Join(".claude", "settings.local.json"), stepStampValid)
	if err := os.MkdirAll(filepath.Join(root, "stamped", "repo"), 0o750); err != nil {
		t.Fatal(err)
	}
	host := stepStampHostFiles{root: root}
	s := &Steps{haiku: NewHaiku(HaikuConfig{}), environ: []string{"HOME=" + stepStampRemoteHome}}

	caller, err := s.bindHaiku(t.Context(), host, stepStampRemoteHome+"/stamped/repo")
	if err != nil {
		t.Fatalf("bindHaiku on the step's host: %v", err)
	}
	bound, ok := caller.(haikuBound)
	if !ok {
		t.Fatalf("haiku = %T, want the caller bound to the host folder's stamp", caller)
	}
	if bound.env["ORRERY_STAMP_MARK"] != "kept" {
		t.Errorf("bound env = %v, want the stamp's env read from the step's host", bound.env)
	}

	_, err = s.bindHaiku(t.Context(), host, stepStampRemoteHome+"/missing")
	if err == nil || !strings.Contains(err.Error(), stepStampRemoteHome+"/missing") {
		t.Errorf("bindHaiku of a folder the host lacks = %v, want an error naming it", err)
	}
}

// TestStepDirIsCheckedOnTheStepsHost checks a step's directory through the files of its host: a folder that exists only
// on that host is usable, one that is missing there is refused with ErrBadDir, and with no files the directory is
// checked on this machine.
func TestStepDirIsCheckedOnTheStepsHost(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "work"), 0o750); err != nil {
		t.Fatal(err)
	}
	host := stepStampHostFiles{root: root}
	if err := checkDirOn(t.Context(), host, stepStampRemoteHome+"/work"); err != nil {
		t.Errorf("checkDirOn of a folder on the host = %v, want nil", err)
	}
	if err := checkDirOn(t.Context(), host, stepStampRemoteHome+"/missing"); !errors.Is(err, ErrBadDir) {
		t.Errorf("checkDirOn of a folder the host lacks = %v, want ErrBadDir", err)
	}
	if err := checkDirOn(t.Context(), nil, stepStampRemoteHome+"/work"); !errors.Is(err, ErrBadDir) {
		t.Errorf("checkDirOn with no files of a folder this machine lacks = %v, want ErrBadDir", err)
	}
}
