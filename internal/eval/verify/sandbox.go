package verify

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type runner struct {
	gates
	root, modules string
	profile       runtimeProfile
}

func sandbox(ctx context.Context, tmp string, g gates) (runner, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "env", "GOROOT", "GOMODCACHE")
	cmd.Dir = tmp
	cmd.Env = []string{"GOENV=off", "GOTOOLCHAIN=local", "GOWORK=off", "GOPROXY=off", "GOTELEMETRY=off",
		"HOME=" + os.Getenv("HOME"), "GOPATH=" + os.Getenv("GOPATH"), "GOMODCACHE=" + os.Getenv("GOMODCACHE")}
	out, err := cmd.Output()
	root, modules, ok := strings.Cut(strings.TrimSuffix(string(out), "\n"), "\n")
	if err != nil || !ok || !filepath.IsAbs(root) || !filepath.IsAbs(modules) {
		return runner{}, errors.New("cannot locate offline Go toolchain and module cache")
	}
	profile, err := runtimeFor(ctx, tmp)
	if err != nil {
		return runner{}, err
	}
	return runner{gates: g, root: root, modules: modules, profile: profile}, nil
}

func (r runner) run(ctx context.Context, tree, failure string) (Result, error) {
	behavior, err := r.test(ctx, tree, checkTest, failure)
	if err != nil {
		return Result{}, fmt.Errorf("behavior: %w", err)
	}
	preservation, err := r.test(ctx, tree, preserveTest, "")
	if err != nil {
		return Result{}, fmt.Errorf("preservation: %w", err)
	}
	return Result{Behavior: behavior, Preservation: preservation}, nil
}

func (r runner) test(ctx context.Context, tree, name, failure string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	const bind = "--ro-bind"
	args := []string{
		"--unshare-all", "--die-with-parent", "--new-session", "--clearenv",
		bind, r.root, "/go", bind, r.modules, "/modules",
		bind, tree, "/src", "--tmpfs", "/tmp", "--proc", "/proc", "--dev", "/dev", "--chdir", "/src",
	}
	args = append(args, r.profile.args...)
	for _, pair := range []string{"HOME=/tmp", "GOROOT=/go", "PATH=" + r.profile.path, "GOMODCACHE=/modules",
		"GOCACHE=/tmp/build", "GOPROXY=off", "GOSUMDB=off", "GOENV=off", "GOWORK=off",
		"GOTOOLCHAIN=local", "GOTELEMETRY=off", "CGO_ENABLED=0", "GOMAXPROCS=4"} {
		key, value, _ := strings.Cut(pair, "=")
		args = append(args, "--setenv", key, value)
	}
	if r.experiment {
		args = append(args, "--setenv", "GOEXPERIMENT", "jsonv2")
	}
	args = append(args, testArgs(name, r.target, "-json")...)
	// #nosec G204 -- fixed bwrap options and Go invocation with an allowlisted package.
	cmd := exec.CommandContext(ctx, "bwrap", args...)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	var events output
	cmd.Stdout = &events
	err := cmd.Run()
	if ctx.Err() != nil {
		return false, fmt.Errorf("sandbox interrupted: %w", ctx.Err())
	}
	if events.exceeded || (err != nil && (cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 1)) {
		return false, errors.New("isolated Go test unavailable")
	}
	return verdict(events.data.Bytes(), cmd.ProcessState.ExitCode(), name, failure)
}

// Bound retained output even if the candidate continuously writes to stdout.
type output struct {
	data     bytes.Buffer
	exceeded bool
}

func (o *output) Write(p []byte) (int, error) {
	const limit = 8 << 20
	if o.data.Len()+len(p) > limit {
		o.exceeded = true
		return 0, errors.New("verifier output limit exceeded")
	}
	o.data.Write(p)
	return len(p), nil
}

type testEvent struct {
	Action string `json:"action"`
	Test   string `json:"test"`
	Output string `json:"output"`
}

const (
	passed = "pass"
	failed = "fail"
)

// Go emits a run and a terminal event for the selected test, then a
// package result. Both results must agree with the process exit status.
type observation struct {
	running, finished, packageDone, matched bool
}

func (o *observation) accept(e testEvent, name, want, failure string) bool {
	child := strings.HasPrefix(e.Test, name+"/")
	if o.packageDone || !e.valid(name, o.running && child) {
		return false
	}
	switch e.Action {
	case "run":
		return child || o.start(e.Test)
	case "output":
		if o.running && e.Test != "" && strings.Contains(e.Output, failure) {
			o.matched = true
		}
	case passed, failed:
		if child {
			return e.Action == passed || want == failed
		}
		return e.Action == want && o.finish(e.Test)
	case "start", "pause", "cont", "build-output":
		// Informational events.
	default:
		return false
	}
	return true
}

func (e testEvent) valid(name string, child bool) bool {
	return (e.Test == "" || e.Test == name || child) && !strings.Contains(e.Output, "panic:")
}

func (o *observation) start(test string) bool {
	if test == "" || o.running || o.finished {
		return false
	}
	o.running = true
	return true
}

func (o *observation) finish(test string) bool {
	if test == "" {
		o.packageDone = o.finished
		return o.finished
	}
	if !o.running {
		return false
	}
	o.running, o.finished = false, true
	return true
}

func verdict(events []byte, code int, name, failure string) (bool, error) {
	invalid := errors.New("missing or inconsistent Go test verdict")
	want := passed
	if code == 1 {
		want = failed
	} else if code != 0 {
		return false, invalid
	}
	var observed observation
	lines := bufio.NewScanner(bytes.NewReader(events))
	for lines.Scan() {
		var e testEvent
		if json.Unmarshal(lines.Bytes(), &e) != nil || !observed.accept(e, name, want, failure) {
			return false, invalid
		}
	}
	if lines.Err() != nil || !observed.packageDone {
		return false, invalid
	}
	if failure != "" && (!observed.matched || code != 1) {
		return false, errors.New("expected baseline failure not observed")
	}
	return code == 0, nil
}
