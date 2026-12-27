package capture

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// markName names the environment entry that every process of one run inherits.
const markName = "ORRERY_CAPTURE"

// newMark returns an environment entry no other run has.
func newMark() string {
	return markName + "=" + rand.Text()
}

// WorkerMark also identifies checkout helpers. Keep it distinct from the
// command mark so a capture never targets its own supervisor.
func WorkerMark(id string) string { return markName + "=worker-" + id }

func scheduledMark(id string) string { return markName + "=scheduled-" + id }

// A scheduled command inherits an empty anonymous file at fd 3. Its name
// survives env -i and the loss of the worker and spool. Never reap by a
// session number saved on disk, which the kernel could have reused.
func executionFile(id string) string {
	return fmt.Sprintf("orrery-%x", sha256.Sum256([]byte(id)))
}

func markFile(name string) (*os.File, error) {
	fd, err := unix.MemfdCreate(name, unix.MFD_CLOEXEC)
	if err != nil {
		return nil, fmt.Errorf("capture: mark scheduled process: %w", err)
	}
	return os.NewFile(uintptr(fd), name), nil
}

// ReapExecution stops surviving descendants of an interrupted scheduled worker.
func ReapExecution(id string) error {
	if id == "" {
		return errors.New("missing scheduled execution")
	}
	tree := scheduledTree(id)
	tree.worker = WorkerMark(id)
	return tree.stop()
}

func scheduledTree(id string) processTree {
	return processTree{
		root:    -1,
		mark:    scheduledMark(id),
		witness: "/memfd:" + witnessMark(id),
		file:    "/memfd:" + executionFile(id) + " (deleted)",
	}
}

// command returns argv ready to start in dir, at the head of its own session so that it has no terminal to ask. A name
// without a slash is looked up on PATH, and a relative path names a file in dir.
func command(dir string, argv []string, mark string, extra ...string) (*exec.Cmd, error) {
	path := argv[0]
	if !strings.Contains(path, "/") {
		var err error
		if path, err = lookup(path, extra); err != nil {
			return nil, fmt.Errorf("capture: find the command: %w", err)
		}
	}
	return &exec.Cmd{
		Path: path,
		Args: argv,
		Dir:  dir,
		Env: append(append(reducedEnvironment(os.Environ()), extra...),
			"PWD="+dir, "TERM=dumb", "GIT_TERMINAL_PROMPT=0", mark),
		SysProcAttr: &syscall.SysProcAttr{Setsid: true},
	}, nil
}

// reducedEnvironment returns the entries of environ a command needs to find its tools, caches, certificates and locale.
// Everything else stays with the controller: a credential has no reliable name, and a setting such as GIT_DIR or
// BASH_ENV would change what the command acts on.
func reducedEnvironment(environ []string) []string {
	kept := []string{
		"PATH", "HOME", "USER", "LOGNAME", "SHELL", "TMPDIR", "XDG_CACHE_HOME",
		"LANG", "LANGUAGE", "LOCALE_ARCHIVE", "TZ", "TZDIR",
		"SSL_CERT_FILE", "SSL_CERT_DIR", "NIX_SSL_CERT_FILE", "NIX_LD", "NIX_LD_LIBRARY_PATH",
	}
	var out []string
	for _, entry := range environ {
		name, _, _ := strings.Cut(entry, "=")
		if slices.Contains(kept, name) || strings.HasPrefix(name, "LC_") {
			out = append(out, entry)
		}
	}
	return out
}

func lookup(file string, extra []string) (string, error) {
	for _, kv := range slices.Backward(extra) {
		if path, ok := strings.CutPrefix(kv, "PATH="); ok {
			for _, dir := range filepath.SplitList(path) {
				if filepath.IsAbs(dir) {
					if p, err := exec.LookPath(filepath.Join(dir, file)); err == nil {
						return p, nil
					}
				}
			}
			return "", fmt.Errorf("activated path: %w", exec.ErrNotFound)
		}
	}
	p, err := exec.LookPath(file)
	return p, errors.Join(err)
}

// HostEnvironment is the baseline shared by activation and command hosts.
func HostEnvironment() []string {
	env := reducedEnvironment(os.Environ())
	if value := os.Getenv(markName); strings.HasPrefix(value, "worker-") {
		env = append(env, markName+"="+value)
	}
	return env
}
