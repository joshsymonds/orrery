package enginehost

import (
	"bytes"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/exectest"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// fakeGradleScript stands in for gradle. Its build runs until gradle.release exists in its working directory. As Gradle
// does, it reads org.gradle.daemon from $GRADLE_USER_HOME/gradle.properties, or from ~/.gradle's without one. With
// false the build runs in this process. Otherwise it runs in the user's shared daemon, registered in
// $FAKE_GRADLE_REGISTRY: the first build starts the daemon, in a session of its own with its stdio closed, and later
// builds reuse it. A build whose daemon has died fails. It writes gradle.started once its build runs.
const fakeGradleScript = `#!/bin/sh
props=${GRADLE_USER_HOME:-$HOME/.gradle}/gradle.properties
if grep -qx 'org.gradle.daemon=false' "$props" 2>/dev/null; then
	: > gradle.started
	until [ -e gradle.release ]; do sleep 0.01; done
	exit 0
fi
reg=$FAKE_GRADLE_REGISTRY
if ! { [ -f "$reg/daemon.pid" ] && kill -0 "$(cat "$reg/daemon.pid")" 2>/dev/null; }; then
	(setsid sh -c 'echo $$ > "$1/daemon.tmp" && mv "$1/daemon.tmp" "$1/daemon.pid"; exec sleep 3600' sh "$reg" \
		</dev/null >/dev/null 2>&1 &)
	until [ -f "$reg/daemon.pid" ]; do sleep 0.01; done
fi
daemon=$(cat "$reg/daemon.pid")
: > gradle.started
until [ -e gradle.release ]; do
	kill -0 "$daemon" 2>/dev/null || exit 1
	sleep 0.01
done
kill -0 "$daemon" 2>/dev/null
`

// gradleEnviron returns the environment of the sessions of a Gradle test: the fake gradle as FAKE_GRADLE, a HOME of their
// own, and a daemon registry both sessions share, as one user's builds share Gradle's. daemonless runs it through
// GradleEnviron, as orreryd does. The registry's daemon is killed at cleanup, should a test leave it running.
func gradleEnviron(t *testing.T, stateDir string, daemonless bool) []string {
	t.Helper()
	bin := t.TempDir()
	exectest.WriteFile(t, filepath.Join(bin, "gradle"), []byte(fakeGradleScript), 0o700)
	registry := t.TempDir()
	t.Cleanup(func() {
		if data, err := os.ReadFile(filepath.Join(registry, "daemon.pid")); err == nil {
			_ = exec.Command("kill", "-KILL", strings.TrimSpace(string(data))).Run()
		}
	})
	environ := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + t.TempDir(),
		"FAKE_GRADLE=" + filepath.Join(bin, "gradle"),
		"FAKE_GRADLE_REGISTRY=" + registry,
	}
	if !daemonless {
		return environ
	}
	environ, err := GradleEnviron(t.Context(), hostexec.NewLocal(), environ, stateDir, "", "", discardGradleLog())
	if err != nil {
		t.Fatalf("GradleEnviron: %v", err)
	}
	return environ
}

// newGradleManager returns a manager whose sessions run their holders under the test's fake scope with
// state dir root, in environ.
func newGradleManager(t *testing.T, root string, environ []string) (*Manager, string) {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	s, path := openStore(t)
	writer := NewWriter(WriterConfig{Applier: s})
	startRun(t, writer)
	m := newHostedManager(t, Config{
		Shell:       sh,
		Claude:      fakeClaudePath(t),
		Environ:     environ,
		Writer:      writer,
		Now:         fixedClock,
		Store:       s,
		HolderScope: fakeSystemdRunPath(t),
		StateDir:    root,
	})
	t.Cleanup(m.Close)
	return m, path
}

// startGradle starts a session in a fresh directory whose first prompt runs a gradle build, and returns its id and
// directory once the build runs.
func startGradle(t *testing.T, m *Manager, root string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	id, err := m.Start(t.Context(), StartRequest{Dir: dir, Prompt: "GRADLE"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { closeAndClear(t, m, root, id) })
	waitUntil(t, engineOf(m), "the session's gradle build to run", func() bool {
		_, err := os.Stat(filepath.Join(dir, "gradle.started"))
		return err == nil
	})
	return id, dir
}

// release lets the gradle build in dir finish.
func release(t *testing.T, dir string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "gradle.release"), nil, 0o600); err != nil {
		t.Fatalf("release the gradle build: %v", err)
	}
}

// TestOneStepsEndLeavesAnotherStepsGradleBuildRunning runs a gradle build in each of two sessions, the second while the
// first's runs. The first session's build ends and its session is stopped, which stops its holder's scope. The second
// build then finishes. Under GradleEnviron no build runs in a daemon, so the stop ends nothing the second build needs.
// Without it, the first build starts the user's shared daemon in its own scope, the second build runs in that daemon,
// and the stop ends it under the second build.
func TestOneStepsEndLeavesAnotherStepsGradleBuildRunning(t *testing.T) {
	t.Parallel()
	root := holderRoot(t)
	m, path := newGradleManager(t, root, gradleEnviron(t, root, true))
	first, firstDir := startGradle(t, m, root)
	second, secondDir := startGradle(t, m, root)

	release(t, firstDir)
	waitHistory(t, engineOf(m), path, first, "the first build's reply", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake gradle ok 1")
	})
	if err := m.Stop(t.Context(), first); err != nil {
		t.Fatalf("Stop the first session: %v", err)
	}

	release(t, secondDir)
	history := waitHistory(t, engineOf(m), path, second, "the second build's reply", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake gradle ok 1") || hasBlock(t, h, "fake gradle failed 1")
	})
	if !hasBlock(t, history, "fake gradle ok 1") {
		t.Fatal("the second session's build failed once the first session was stopped")
	}
}

func TestGradleEnvironMakesADaemonlessHomeSharingTheUsersCaches(t *testing.T) {
	t.Parallel()
	stateDir := t.TempDir()
	user := t.TempDir()
	for _, name := range []string{"caches", "wrapper"} {
		if err := os.Mkdir(filepath.Join(user, name), 0o700); err != nil {
			t.Fatalf("make the user's %s: %v", name, err)
		}
	}
	environ, err := GradleEnviron(
		t.Context(), hostexec.NewLocal(), []string{"HOME=/synthetic/home", "GRADLE_USER_HOME=" + user, "KEEP=1"},
		stateDir, user, t.TempDir(), discardGradleLog(),
	)
	if err != nil {
		t.Fatalf("GradleEnviron: %v", err)
	}
	home := filepath.Join(stateDir, "gradle")
	if want := []string{"HOME=/synthetic/home", "KEEP=1", "GRADLE_USER_HOME=" + home}; !slices.Equal(environ, want) {
		t.Fatalf("environ = %q, want %q", environ, want)
	}
	props, err := os.ReadFile(filepath.Join(home, "gradle.properties"))
	if err != nil {
		t.Fatalf("read gradle.properties: %v", err)
	}
	if string(props) != "org.gradle.daemon=false\n" {
		t.Fatalf("gradle.properties = %q, want only org.gradle.daemon=false for a machine with no settings", props)
	}
	entries, err := os.ReadDir(home)
	if err != nil {
		t.Fatalf("read the gradle home: %v", err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	if want := []string{"caches", "gradle.properties", "wrapper"}; !slices.Equal(names, want) {
		t.Fatalf("gradle home holds %q, want %q", names, want)
	}
	for _, name := range []string{"caches", "wrapper"} {
		target, linkErr := os.Readlink(filepath.Join(home, name))
		if linkErr != nil || target != filepath.Join(user, name) {
			t.Fatalf("%s links to %q (%v), want the user's", name, target, linkErr)
		}
	}
	// A second start keeps the links and rewrites the properties.
	if _, err = GradleEnviron(
		t.Context(), hostexec.NewLocal(), []string{"GRADLE_USER_HOME=" + user}, stateDir, user, "", discardGradleLog(),
	); err != nil {
		t.Fatalf("GradleEnviron again: %v", err)
	}
}

// TestGradleEnvironTakesTheMachinesGradleSettings gives GradleEnviron a machine Gradle directory holding properties and
// an init script, over a home an earlier orreryd left with its own build lock script in init.d. The home's properties
// are the machine's with the daemon turned off last, even against a machine line that turns it on, and its init.d
// holds exactly the machine's scripts, so the stale lock script is gone. A second call with a machine that no longer
// holds the script removes it from the home.
func TestGradleEnvironTakesTheMachinesGradleSettings(t *testing.T) {
	t.Parallel()
	stateDir, machine := t.TempDir(), t.TempDir()
	initDir := filepath.Join(stateDir, "gradle", "init.d")
	if err := os.MkdirAll(initDir, 0o700); err != nil {
		t.Fatalf("make the stale init.d: %v", err)
	}
	stale := filepath.Join(initDir, "orrery-build-lock.gradle")
	if err := os.WriteFile(stale, []byte("// stale lock\n"), 0o600); err != nil {
		t.Fatalf("write %s: %v", stale, err)
	}
	machineProps := "org.gradle.workers.max=8\norg.gradle.daemon=true"
	if err := os.WriteFile(filepath.Join(machine, "gradle.properties"), []byte(machineProps), 0o600); err != nil {
		t.Fatalf("write the machine's properties: %v", err)
	}
	if err := os.Mkdir(filepath.Join(machine, "init.d"), 0o700); err != nil {
		t.Fatalf("make the machine's init.d: %v", err)
	}
	const script = "// the machine's lock\n"
	if err := os.WriteFile(filepath.Join(machine, "init.d", "lock.gradle"), []byte(script), 0o600); err != nil {
		t.Fatalf("write the machine's init script: %v", err)
	}

	if _, err := GradleEnviron(
		t.Context(),
		hostexec.NewLocal(),
		nil,
		stateDir,
		"",
		machine,
		discardGradleLog(),
	); err != nil {
		t.Fatalf("GradleEnviron: %v", err)
	}
	props, err := os.ReadFile(filepath.Join(stateDir, "gradle", "gradle.properties"))
	if err != nil {
		t.Fatalf("read gradle.properties: %v", err)
	}
	if want := machineProps + "\n\norg.gradle.daemon=false\n"; string(props) != want {
		t.Fatalf("gradle.properties = %q, want %q: the machine's, a blank line, then the daemon off", props, want)
	}
	if _, err = os.Lstat(stale); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("stat the stale build lock script = %v, want it removed", err)
	}
	got, err := os.ReadFile(filepath.Join(initDir, "lock.gradle"))
	if err != nil || string(got) != script {
		t.Fatalf("the home's lock.gradle = %q (%v), want the machine's script", got, err)
	}

	if err = os.Remove(filepath.Join(machine, "init.d", "lock.gradle")); err != nil {
		t.Fatalf("remove the machine's init script: %v", err)
	}
	if _, err = GradleEnviron(
		t.Context(),
		hostexec.NewLocal(),
		nil,
		stateDir,
		"",
		machine,
		discardGradleLog(),
	); err != nil {
		t.Fatalf("GradleEnviron again: %v", err)
	}
	if _, err = os.Lstat(filepath.Join(initDir, "lock.gradle")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("stat the home's lock.gradle once the machine dropped it = %v, want it removed", err)
	}
}

func TestMachineGradleDirIsInTheOrreryConfigDirectory(t *testing.T) {
	t.Parallel()
	env := func(vars map[string]string) func(string) string { return func(k string) string { return vars[k] } }
	for _, tc := range []struct {
		vars map[string]string
		want string
	}{
		{map[string]string{"XDG_CONFIG_HOME": "/cfg", "HOME": "/home/u"}, "/cfg/orrery/gradle"},
		{map[string]string{"HOME": "/home/u"}, "/home/u/.config/orrery/gradle"},
		{map[string]string{}, ""},
	} {
		if got := MachineGradleDir(env(tc.vars)); got != tc.want {
			t.Errorf("MachineGradleDir(%v) = %q, want %q", tc.vars, got, tc.want)
		}
	}
}

// discardGradleLog returns a logger that writes nothing, for a GradleEnviron whose warnings a test does not read.
func discardGradleLog() *slog.Logger {
	return slog.New(slog.DiscardHandler)
}

// TestGradleEnvironLeavesOutMachineSettingsItCannotRead: the machine's gradle.properties is a link to a file that is
// gone and its one init script is unreadable. GradleEnviron logs each, writes the home with the daemon off alone and no
// init script, and returns no error, so a broken optional file does not keep orreryd from starting.
func TestGradleEnvironLeavesOutMachineSettingsItCannotRead(t *testing.T) {
	t.Parallel()
	stateDir, machine := t.TempDir(), t.TempDir()
	if err := os.Symlink(
		filepath.Join(machine, "gone.properties"),
		filepath.Join(machine, "gradle.properties"),
	); err != nil {
		t.Fatalf("link the machine's properties: %v", err)
	}
	if err := os.Mkdir(filepath.Join(machine, "init.d"), 0o700); err != nil {
		t.Fatalf("make the machine's init.d: %v", err)
	}
	if err := os.Symlink(
		filepath.Join(machine, "gone.gradle"),
		filepath.Join(machine, "init.d", "lock.gradle"),
	); err != nil {
		t.Fatalf("link the machine's init script: %v", err)
	}
	var logged bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logged, nil))

	if _, err := GradleEnviron(t.Context(), hostexec.NewLocal(), nil, stateDir, "", machine, logger); err != nil {
		t.Fatalf("GradleEnviron with unreadable machine settings = %v, want no error", err)
	}
	props, err := os.ReadFile(filepath.Join(stateDir, "gradle", "gradle.properties"))
	if err != nil || string(props) != "org.gradle.daemon=false\n" {
		t.Fatalf("gradle.properties = %q (%v), want the daemon off alone", props, err)
	}
	if _, err = os.Lstat(filepath.Join(stateDir, "gradle", "init.d", "lock.gradle")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("stat the home's lock.gradle = %v, want none", err)
	}
	for _, want := range []string{
		"machine gradle properties are a link to no file", "machine gradle init script cannot be read",
	} {
		if !strings.Contains(logged.String(), want) {
			t.Errorf("log lacks %q:\n%s", want, logged.String())
		}
	}
}

// TestGradleEnvironEndsAMachineLineThatRunsOn: the machine's last property ends in a backslash, which Java reads as
// running on to the next line. The blank line GradleEnviron writes after it ends that line, so the daemon setting is a
// line of its own.
func TestGradleEnvironEndsAMachineLineThatRunsOn(t *testing.T) {
	t.Parallel()
	stateDir, machine := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(machine, "gradle.properties"), []byte("org.gradle.jvmargs=-Xmx2g \\\n"),
		0o600); err != nil {
		t.Fatalf("write the machine's properties: %v", err)
	}
	if _, err := GradleEnviron(
		t.Context(),
		hostexec.NewLocal(),
		nil,
		stateDir,
		"",
		machine,
		discardGradleLog(),
	); err != nil {
		t.Fatalf("GradleEnviron: %v", err)
	}
	props, err := os.ReadFile(filepath.Join(stateDir, "gradle", "gradle.properties"))
	if err != nil {
		t.Fatalf("read gradle.properties: %v", err)
	}
	if !strings.HasSuffix(string(props), "\\\n\norg.gradle.daemon=false\n") {
		t.Fatalf("gradle.properties = %q, want a blank line between the running-on line and the daemon off", props)
	}
}
