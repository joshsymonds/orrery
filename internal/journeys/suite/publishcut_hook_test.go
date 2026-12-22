package suite

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

const (
	publishMain = "main"
	publishTag  = "tag"
	unborn      = "0000000000000000000000000000000000000000"
)

// The private origin records every branch and tag update it commits. The first
// of each is then held before receive-pack can acknowledge the push.
const publishHook = `#!/usr/bin/env bash
set -eu
[[ $1 == committed ]] || exit 0
dir=$(dirname "$0")/publication
while read -r old new ref; do
    case $ref in
    refs/heads/*) cut=main ;;
    refs/tags/*) cut=tag ;;
    *) continue ;;
    esac
    printf '%s %s %s\n' "$old" "$new" "$ref" >>"$dir/effects"
    mkdir "$dir/$cut/claimed" 2>/dev/null || continue
    exec 3<>"$dir/$cut/release"
    echo $$ >"$dir/$cut/pid"
    printf '%s %s\n' "$old" "$new" >"$dir/$cut/moved"
    read -r reply <&3
done
`

type publishCuts struct {
	dir  string
	cuts map[string]*advanceCut
}

func armPublication(origin string) (*publishCuts, error) {
	hooks := filepath.Join(origin, "hooks")
	p := &publishCuts{dir: filepath.Join(hooks, "publication"), cuts: map[string]*advanceCut{}}
	for _, name := range []string{publishMain, publishTag} {
		cut, err := openCut(filepath.Join(p.dir, name))
		if err != nil {
			return nil, errors.Join(err, p.close())
		}
		p.cuts[name] = cut
	}
	if err := os.WriteFile(filepath.Join(hooks, "reference-transaction"), []byte(publishHook), 0700); err != nil {
		return nil, errors.Join(err, p.close())
	}
	return p, nil
}

func (p *publishCuts) release(name string) error {
	cut := p.cuts[name]
	delete(p.cuts, name)
	return cut.close()
}

func (p *publishCuts) close() error {
	var err error
	for name := range p.cuts {
		err = errors.Join(err, p.release(name))
	}
	return err
}

// effects returns every update origin committed, in order.
func (p *publishCuts) effects() ([]string, error) {
	raw, err := os.ReadFile(filepath.Join(p.dir, "effects"))
	return strings.Split(strings.TrimSpace(string(raw)), "\n"), err
}

// loseClient kills everything waiting for the held push, from the Git client
// up to its holder. Origin's receive-pack belongs to the remote and lives on.
func (p *publishCuts) loseClient(name string) (err error) {
	raw, err := os.ReadFile(filepath.Join(p.dir, name, "pid"))
	if err != nil {
		return err
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		return err
	}
	var client []int
	defer func() {
		for _, fd := range client {
			err = errors.Join(err, unix.Close(fd))
		}
	}()
	for holder := false; !holder; {
		argv, parent, readErr := readProcess(pid)
		if readErr != nil {
			return readErr
		}
		program := filepath.Base(argv[0])
		holder = program == "orrery" && len(argv) > 1 && argv[1] == "holder"
		if holder || len(client) > 0 || program == "git" && slices.Contains(argv, "push") {
			fd, openErr := unix.PidfdOpen(pid, 0)
			if openErr != nil {
				return openErr
			}
			client = append(client, fd)
		}
		pid = parent
	}
	// The holder goes first, so it cannot record how its command ended.
	for _, fd := range slices.Backward(client) {
		if killErr := unix.PidfdSendSignal(fd, unix.SIGKILL, nil, 0); killErr != nil &&
			!errors.Is(killErr, unix.ESRCH) {
			return killErr
		}
		for {
			// A process descriptor becomes readable at exit.
			_, pollErr := unix.Poll([]unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}, -1)
			if pollErr == nil {
				break
			}
			if !errors.Is(pollErr, unix.EINTR) {
				return pollErr
			}
		}
	}
	return nil
}

func readProcess(pid int) (argv []string, parent int, err error) {
	dir := filepath.Join("/proc", strconv.Itoa(pid))
	cmdline, err := os.ReadFile(filepath.Join(dir, "cmdline"))
	if err != nil {
		return nil, 0, err
	}
	status, err := os.ReadFile(filepath.Join(dir, "status"))
	if err != nil {
		return nil, 0, err
	}
	_, rest, found := strings.Cut(string(status), "\nPPid:")
	line, _, _ := strings.Cut(rest, "\n")
	parent, err = strconv.Atoi(strings.TrimSpace(line))
	if !found || err != nil || parent == 0 {
		return nil, 0, errors.New("no holder above the push")
	}
	return strings.Split(strings.TrimRight(string(cmdline), "\x00"), "\x00"), parent, nil
}

func TestPublishCutHoldsAcceptedPushes(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	root := t.TempDir()
	origin, repo := filepath.Join(root, "origin.git"), filepath.Join(root, "repo")
	git := func(dir string, args ...string) string {
		t.Helper()
		out, err := findingGitHost().Git(ctx, hostexec.GitCall{Dir: dir, Args: args})
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	commit := func(msg string) string {
		git(repo, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid",
			"commit", "-qm", msg, "--allow-empty")
		return git(repo, "rev-parse", "HEAD")
	}
	git(root, "init", "-q", "--bare", "--template=", "--initial-branch=main", origin)
	git(root, "init", "-q", "--template=", "--initial-branch=main", repo)
	git(repo, "remote", "add", "origin", origin)
	base := commit("base")
	git(repo, "push", "-q", "origin", "main")
	cuts, err := armPublication(origin)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if closeErr := cuts.close(); closeErr != nil {
			t.Error(closeErr)
		}
	}()
	next := commit("next")
	git(repo, "tag", "v0.0.1")
	var want []string
	for _, push := range []struct{ name, ref, old string }{
		{publishMain, "refs/heads/main", base}, {publishTag, "refs/tags/v0.0.1", unborn},
	} {
		want = append(want, fmt.Sprintf("%s %s %s", push.old, next, push.ref))
		finished := make(chan error, 1)
		go func() {
			_, pushErr := findingGitHost().Git(ctx, hostexec.GitCall{Dir: repo, Args: []string{"push", "-q", "origin", push.ref}})
			finished <- pushErr
		}()
		got, observeErr := cuts.cuts[push.name].observe(ctx)
		if observeErr != nil || got != (refAdvance{push.old, next}) || git(origin, "rev-parse", push.ref) != next {
			t.Fatalf("%s was not held after acceptance: %+v, %v", push.name, got, observeErr)
		}
		select {
		case early := <-finished:
			t.Fatalf("%s push was acknowledged while held: %v", push.name, early)
		default:
		}
		if err = cuts.release(push.name); err != nil {
			t.Fatal(err)
		}
		if err = <-finished; err != nil {
			t.Fatal(err)
		}
	}
	// A push of refs origin already holds changes nothing. Another tag does.
	git(repo, "push", "-q", "origin", "main", "v0.0.1")
	if got, err := cuts.effects(); err != nil || !slices.Equal(got, want) {
		t.Fatalf("effects %q, %v, want %q", got, err, want)
	}
	git(repo, "push", "-q", "origin", "main:refs/tags/v0.0.2")
	if got, err := cuts.effects(); err != nil || len(got) != len(want)+1 {
		t.Fatalf("a second tag went unrecorded: %q, %v", got, err)
	}
}
