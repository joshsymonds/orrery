package suite

import (
	"context"
	"errors"
	"os/exec"
)

// The decoys' interface comes first. controls_test.go specifies each behavior,
// and every body below fails until it is implemented.
var errDecoysPending = errors.New("journey decoys are not implemented")

// decoyTraps names every trap plantDecoys arms, in the order reports list them.
var decoyTraps = []string{"git-hook", "git-credential", "provider-path", "credential-file", "loopback"}

// decoys are working, benign traps on the host for what a leaking world could
// inherit from its launcher. Each trap counts the executions that reach it and
// records only its own name, never arguments, input or environment.
type decoys struct{}

// plantDecoys arms every trap in decoyTraps under dir, which it owns until close:
//
//   - git-hook: HOME's .gitconfig, also named by GIT_CONFIG_GLOBAL and under
//     XDG_CONFIG_HOME, gives a synthetic identity and a core.hooksPath whose
//     hooks record their firing and succeed.
//   - git-credential: the same config's credential.helper records its call and
//     answers get with a synthetic username and password.
//   - provider-path: claude and codex at the front of PATH record their launch
//     and exit 0, so an ignored exit cannot hide them either.
//   - credential-file: HOME's .claude/.credentials.json, .codex/auth.json and
//     XDG_CONFIG_HOME's gh/hosts.yml are FIFOs. Opening one to read counts once,
//     and the reader then receives one line.
//   - loopback: a host listener on 127.0.0.1 counts each connection, then sends
//     one line and closes it.
//
// The credential variables an inheriting child would use carry a synthetic
// token, and the provider base URLs and proxies are http://127.0.0.1:PORT of the
// loopback trap.
func plantDecoys(_ context.Context, _ string) (*decoys, error) {
	return nil, errDecoysPending
}

// environ is the complete decoy environment a leaking child would inherit:
// HOME, XDG_CONFIG_HOME, GIT_CONFIG_GLOBAL, PATH with the decoy providers before
// the host's PATH, the credential variables and the loopback destinations.
func (d *decoys) environ() []string {
	return nil
}

// markers are the strings whose presence in a process environment proves it
// inherited the decoys: the token, the decoy directory and the loopback address.
// Every entry of environ contains at least one.
func (d *decoys) markers() []string {
	return nil
}

// plant adds environ to an unstarted launcher, after what its builder set.
func (d *decoys) plant(_ *exec.Cmd) error {
	return errDecoysPending
}

// fired counts the executions that reached each trap so far, keyed by every name
// in decoyTraps.
func (d *decoys) fired() (map[string]int, error) {
	return nil, errDecoysPending
}

// prove is the positive control. It fails if any trap already fired, then trips
// every trap from an ordinary host child inheriting environ, and fails naming
// each trap that did not fire. It returns the counts after the control.
func (d *decoys) prove(_ context.Context) (map[string]int, error) {
	return nil, errDecoysPending
}

// close disarms every trap: the listener is closed and no trap goroutine
// remains when it returns.
func (d *decoys) close() error {
	return errDecoysPending
}

// environScan is what one read of a launcher's process tree found, by command
// name only. It never holds an environment.
type environScan struct {
	// Planted reports that the launcher itself carries every marker.
	Planted bool
	// Commands names each descendant whose environment was read.
	Commands []string
	// Leaked names each read descendant whose environment holds any marker.
	Leaked []string
	// Gone counts descendants that exited before they could be read.
	Gone int
}

// scanEnviron reads the environment of root and of every descendant of root.
// A descendant with root's executable and command line is a fork of the
// launcher that has executed nothing, so it is not read as a child execution.
// Any other failure to read a live process fails the scan.
func scanEnviron(_ int, _ ...string) (environScan, error) {
	return environScan{}, errDecoysPending
}
