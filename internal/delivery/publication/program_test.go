package publication

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/joshsymonds/orrery/internal/delivery/capture"
	"github.com/joshsymonds/orrery/internal/waittest"
)

const (
	// impostor is another program that takes the destination's place. It leaves a file behind if it ever runs.
	impostor = "#!/bin/sh\necho ran > effect\necho impostor\n"
	// compiledArg makes the test binary, published as a compiled program, run TestCompiledProgram.
	compiledArg = "compiled-example"
	// compiledExit is the exit code of that program.
	compiledExit = 7
)

// published commits program and installs it at the destination of the returned target.
func (p *project) published(t *testing.T, program string) Target {
	t.Helper()
	target := p.target(p.commit(t, program))
	got, err := target.Install(t.Context())
	wantReceipt(t, got, err, Receipt{Digest: digestOf(program), Confirmed: true, Changed: true})
	return target
}

// replacements are the shell commands that put the impostor, kept at $root/next, at the destination.
func (p *project) replacements(t *testing.T) map[string]string {
	t.Helper()
	write(t, filepath.Join(p.root, "next"), impostor, 0o700)
	return map[string]string{
		"renamed over":     `mv "$root/next" "$installed/list"`,
		"written in place": `cat "$root/next" >"$installed/list"`,
	}
}

// wantImpostorNeverRan checks that the impostor holds the destination, so that the test did replace the program, and
// that it left nothing.
func wantImpostorNeverRan(t *testing.T, p *project) {
	t.Helper()
	held, err := os.ReadFile(filepath.Join(p.installed, "list"))
	if err != nil || string(held) != impostor {
		t.Fatalf("the destination was not replaced: %d bytes, error %v", len(held), err)
	}
	if _, err = os.Stat(filepath.Join(p.installed, "effect")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the program that replaced the accepted one ran: %v", err)
	}
}

// TestCaptureRunsTheProgramAsInstalled: the command is recorded as it runs for its owner, in the destination's
// directory, with the bounds, redaction and environment of every capture.
func TestCaptureRunsTheProgramAsInstalled(t *testing.T) {
	p := newProject(t)
	t.Setenv("EXAMPLE_SETTING", "withheld")
	target := p.published(t, `#!/bin/sh
pwd -P
echo "$PWD $# [$1] [$2] ${EXAMPLE_SETTING:-reduced}"
cat
echo DB_PASSWORD=hunter2 >&2
exit 97
`)
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	got, err := target.Capture(t.Context(), []string{target.Destination, "$HOME; exit 3", ""})
	want := capture.Result{
		Text: fmt.Sprintf("%s\n%[1]s 2 [$HOME; exit 3] [] reduced\nDB_PASSWORD=[redacted]\n", p.installed),
		Host: host, ExitCode: 97, Redacted: true,
	}
	if err != nil || got != want {
		t.Fatalf("Capture = %+v, %v; want %+v", got, err, want)
	}
	got, err = target.Capture(t.Context(), []string{target.Destination})
	if err != nil || !strings.Contains(got.Text, " 0 [] [] ") {
		t.Fatalf("a second Capture = %+v, %v; want the program run again without arguments", got, err)
	}
}

// TestCompiledProgram is not a test. The published test binary runs it to say how it was called.
func TestCompiledProgram(t *testing.T) {
	if flag.Arg(0) != compiledArg {
		return
	}
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	fmt.Printf("%s in %s\n", os.Args[0], dir)
	os.Exit(compiledExit)
}

// compiled publishes the test binary and returns the command that has it say how it was called.
func (p *project) compiled(t *testing.T) (Target, []string) {
	t.Helper()
	binary, err := os.ReadFile("/proc/self/exe")
	if err != nil {
		t.Fatal(err)
	}
	target := p.published(t, string(binary))
	return target, []string{target.Destination, "-test.run=^TestCompiledProgram$", compiledArg}
}

func (p *project) wantCompiled(t *testing.T, got capture.Result, err error) {
	t.Helper()
	want := fmt.Sprintf("%s/list in %[1]s\n", p.installed)
	if err != nil || got.ExitCode != compiledExit || !strings.HasPrefix(got.Text, want) {
		t.Fatalf("Capture = %+v, %v; want exit %d and %q", got, err, compiledExit, want)
	}
}

// TestCaptureKeepsACompiledProgramsName: a program that acts on the name it was called by gets the destination.
func TestCaptureKeepsACompiledProgramsName(t *testing.T) {
	p := newProject(t)
	target, argv := p.compiled(t)
	got, err := target.Capture(t.Context(), argv)
	p.wantCompiled(t, got, err)
}

// TestCaptureRefusesAnotherProgram: what the destination holds when the call is made is not the accepted program, so
// nothing runs, and nothing can be attributed to the Release.
func TestCaptureRefusesAnotherProgram(t *testing.T) {
	const accepted = "#!/bin/sh\necho ran > effect\necho accepted\n"
	for name, change := range map[string]func(t *testing.T, path string) error{
		"renamed over": func(t *testing.T, path string) error {
			t.Helper()
			write(t, path+"-next", impostor, 0o700)
			return os.Rename(path+"-next", path)
		},
		"written in place": func(_ *testing.T, path string) error {
			return os.WriteFile(path, []byte(impostor), 0)
		},
		"same size": func(_ *testing.T, path string) error {
			return os.WriteFile(path, []byte(strings.Replace(accepted, "accepted", "imitated", 1)), 0)
		},
		"not executable": func(_ *testing.T, path string) error { return os.Chmod(path, 0o600) },
		"removed":        func(_ *testing.T, path string) error { return os.Remove(path) },
		"symlink to the same program": func(_ *testing.T, path string) error {
			return errors.Join(os.Rename(path, path+"-kept"), os.Symlink(path+"-kept", path))
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := newProject(t)
			target := p.published(t, accepted)
			if err := change(t, target.Destination); err != nil {
				t.Fatal(err)
			}
			before := tree(t, p.installed)
			got, err := target.Capture(t.Context(), []string{target.Destination})
			if err == nil || got != (capture.Result{ExitCode: -1}) {
				t.Errorf("Capture = %+v, %v; want a refusal and exit code -1", got, err)
			}
			wantUnchanged(t, p.installed, before)
		})
	}
}

// TestCaptureRefusesAnotherCommand: only the destination itself names the accepted program.
func TestCaptureRefusesAnotherCommand(t *testing.T) {
	p := newProject(t)
	target := p.published(t, "#!/bin/sh\necho ran > effect\n")
	if err := os.Symlink("list", filepath.Join(p.installed, "alias")); err != nil {
		t.Fatal(err)
	}
	withdrawn := errors.New("authorization withdrawn")
	ended, cancel := context.WithCancelCause(t.Context())
	cancel(withdrawn)
	for name, tc := range map[string]struct {
		ctx  context.Context
		argv []string
		is   error
	}{
		"nothing":            {t.Context(), nil, nil},
		"an empty name":      {t.Context(), []string{""}, nil},
		"a relative path":    {t.Context(), []string{"./list"}, nil},
		"an unclean path":    {t.Context(), []string{p.installed + "/./list"}, nil},
		"an alias":           {t.Context(), []string{filepath.Join(p.installed, "alias")}, nil},
		"a shell":            {t.Context(), []string{"/bin/sh", target.Destination}, nil},
		"a canceled context": {ended, []string{target.Destination}, withdrawn},
	} {
		t.Run(name, func(t *testing.T) {
			before := tree(t, p.installed)
			got, err := target.Capture(tc.ctx, tc.argv)
			if err == nil || tc.is != nil && !errors.Is(err, tc.is) || got != (capture.Result{ExitCode: -1}) {
				t.Errorf("Capture = %+v, %v; want a refusal matching %v and exit code -1", got, err, tc.is)
			}
			wantUnchanged(t, p.installed, before)
		})
	}
}

// TestCaptureRunsTheAcceptedScriptWhateverReplacesIt replaces the script at the one moment a path cannot survive: the
// kernel has started its interpreter, which has not opened the script yet.
func TestCaptureRunsTheAcceptedScriptWhateverReplacesIt(t *testing.T) {
	for _, name := range []string{"renamed over", "written in place"} {
		t.Run(name, func(t *testing.T) {
			p := newProject(t)
			interpreter := filepath.Join(p.root, "interpreter")
			write(t, interpreter, fmt.Sprintf("#!/bin/sh\nroot='%s' installed='%s'\n%s\nexec /bin/sh \"$@\"\n",
				p.root, p.installed, p.replacements(t)[name]), 0o700)
			target := p.published(t, "#!"+interpreter+"\necho \"accepted [$1]\"\n")
			got, err := target.Capture(t.Context(), []string{target.Destination, "3"})
			if err != nil || got.Text != "accepted [3]\n" || got.ExitCode != 0 {
				t.Errorf("Capture = %+v, %v; want the accepted script's output", got, err)
			}
			wantImpostorNeverRan(t, p)
		})
	}
}

// TestCaptureRunsTheAcceptedProgramWhateverReplacesIt replaces a compiled program between its verification at the
// destination and its start.
func TestCaptureRunsTheAcceptedProgramWhateverReplacesIt(t *testing.T) {
	for _, name := range []string{"renamed over", "written in place"} {
		t.Run(name, func(t *testing.T) {
			p := newProject(t)
			target, argv := p.compiled(t)
			p.interceptStaging(t, p.replacements(t)[name])
			got, err := target.Capture(t.Context(), argv)
			p.wantCompiled(t, got, err)
			wantImpostorNeverRan(t, p)
		})
	}
}

// TestCaptureLetsNoProcessChangeTheProgram: a script holds the only name of what runs, and cannot write to it.
func TestCaptureLetsNoProcessChangeTheProgram(t *testing.T) {
	p := newProject(t)
	const script = `#!/bin/sh
{ echo changed >"$0"; } 2>/dev/null && echo truncated
{ echo changed >>"$0"; } 2>/dev/null && echo extended
{ echo changed 1<>"$0"; } 2>/dev/null && echo overwritten
cat "$0"
`
	target := p.published(t, script)
	got, err := target.Capture(t.Context(), []string{target.Destination})
	if err != nil || got.Text != script {
		t.Fatalf("Capture = %+v, %v; want every write refused and the script unchanged", got, err)
	}
}

// TestCaptureCanceled: ending the context stops the program, and what it had written is kept with the cause.
func TestCaptureCanceled(t *testing.T) {
	p := newProject(t)
	target := p.published(t, "#!/bin/sh\necho started\necho >../ready\nread -r _ <../never\n")
	for _, name := range []string{"ready", "never"} {
		if err := unix.Mkfifo(filepath.Join(p.root, name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	withdrawn := errors.New("authorization withdrawn")
	go func() {
		// Opening the pipe waits for the program. A program that never starts leaves Capture to report why.
		if _, err := os.ReadFile(filepath.Join(p.root, "ready")); err == nil {
			cancel(withdrawn)
		}
	}()
	type outcome struct {
		result capture.Result
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		result, err := target.Capture(ctx, []string{target.Destination})
		done <- outcome{result, err}
	}()
	guard, stop := waittest.Guard(t)
	defer stop()
	select {
	case got := <-done:
		if !errors.Is(got.err, withdrawn) || got.result.Text != "started\n" || !got.result.Truncated ||
			got.result.ExitCode != 128+int32(syscall.SIGKILL) {
			t.Fatalf("Capture = %+v, %v; want the partial output, killed for %v", got.result, got.err, withdrawn)
		}
	case <-guard:
		t.Fatal("the canceled program is still running")
	}
}
