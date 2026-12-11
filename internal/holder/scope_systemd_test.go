//go:build systemd

package holder

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
)

// TestScopeKeepsItsCommandLiteral runs a command in a real user scope with scopeFlags, under this machine's own
// systemd-run, so it needs one: it is built only with the systemd tag (`just sandbox-test`). The command prints its
// arguments, and each comes back as written: systemd-run expands no variable in a scope's command and turns no $$
// into $, as it does by default.
func TestScopeKeepsItsCommandLiteral(t *testing.T) {
	systemdRun, err := exec.LookPath("systemd-run")
	if err != nil {
		t.Fatalf("find systemd-run: %v", err)
	}
	printf, err := exec.LookPath("printf")
	if err != nil {
		t.Fatalf("find printf: %v", err)
	}
	literal := []string{`$$`, `${HOME##*/}`, `$HOME`, `"$@"`, `$1`}
	unit := "orrery-scope-literal-test-" + strconv.Itoa(os.Getpid())
	argv := append(scopeFlags(false, unit), printf, `%s\n`)
	cmd := exec.Command(systemdRun, append(argv, literal...)...)
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err = cmd.Run(); err != nil {
		t.Fatalf("scoped printf: %v; stderr %q", err, stderr.String())
	}
	if got, want := stdout.String(), strings.Join(literal, "\n")+"\n"; got != want {
		t.Fatalf("scoped printf printed %q, want its arguments as written %q; stderr %q", got, want, stderr.String())
	}
}
