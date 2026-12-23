package suite

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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

	publishRelease = "continue"
	// pushUnended is the exit of a push whose end Git never recorded.
	pushUnended = -1
)

// The private origin records every branch and tag update it commits. The first
// of each is then held before receive-pack can acknowledge the push. The hook
// keeps the token that let it go, then reports that it has.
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
    exec 3<>"$dir/$cut/release" 4<>"$dir/$cut/moved"
    echo $$ >"$dir/$cut/pid"
    printf '%s %s\n' "$old" "$new" >&4
    read -r reply <&3
    printf '%s\n' "$reply" >"$dir/$cut/released"
    echo released >&4
done
`

type publishCuts struct {
	dir  string
	cuts map[string]*advanceCut
}

// pushAttempt is one git push command, whether or not it changed origin.
type pushAttempt struct {
	Refspec string
	Exit    int
}

// armPublication holds origin's pushes and traces the commands of every Git
// process whose global configuration is config. Origin runs no hook for a push
// of refs it already holds, so only the client's side shows one.
func armPublication(ctx context.Context, origin, config string) (*publishCuts, error) {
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
	if _, err := findingGitHost().Git(ctx, hostexec.GitCall{Dir: origin, Args: []string{
		"config", "--file", config, "trace2.eventTarget", p.trace(),
	}}); err != nil {
		return nil, errors.Join(err, p.close())
	}
	return p, nil
}

func (p *publishCuts) trace() string { return filepath.Join(p.dir, "trace") }

// release lets the held push finish. It returns once the hook has recorded
// reading the token, so the push was held until then.
func (p *publishCuts) release(ctx context.Context, name string) error {
	return p.answer(ctx, name, publishRelease)
}

func (p *publishCuts) answer(ctx context.Context, name, token string) (err error) {
	cut := p.cuts[name]
	delete(p.cuts, name)
	defer func() { err = errors.Join(err, cut.release.Close(), cut.moved.Close()) }()
	if _, err = cut.release.WriteString(token + "\n"); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { _ = cut.moved.SetReadDeadline(time.Unix(1, 0)) })
	defer stop()
	if _, err = bufio.NewReader(cut.moved).ReadString('\n'); err != nil {
		return fmt.Errorf("%s hook acknowledged no release: %w", name, errors.Join(err, ctx.Err()))
	}
	read, err := os.ReadFile(filepath.Join(p.dir, name, "released"))
	if err != nil {
		return err
	}
	if string(read) != publishRelease+"\n" {
		return fmt.Errorf("%s hook read %q instead of its release", name, read)
	}
	return nil
}

func (p *publishCuts) close() error {
	var err error
	for name, cut := range p.cuts {
		delete(p.cuts, name)
		err = errors.Join(err, cut.close())
	}
	return err
}

// attempts returns every push command started since arming, in order.
func (p *publishCuts) attempts() (pushes []pushAttempt, err error) {
	file, err := os.Open(p.trace())
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	refspecs, started := map[string]string{}, map[string]int{}
	for events := json.NewDecoder(file); ; {
		var e struct {
			Event, SID, Name string
			Argv             []string
			Code             int
		}
		if err := events.Decode(&e); errors.Is(err, io.EOF) {
			return pushes, nil
		} else if err != nil {
			return nil, err
		}
		switch e.Event {
		case "start":
			refspecs[e.SID] = e.Argv[len(e.Argv)-1]
		case "cmd_name":
			if e.Name == "push" {
				started[e.SID] = len(pushes)
				pushes = append(pushes, pushAttempt{refspecs[e.SID], pushUnended})
			}
		case "exit":
			if i, ok := started[e.SID]; ok {
				pushes[i].Exit = e.Code
			}
		}
	}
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

// publishRepo is a disposable clone and its origin, armed after a first push.
// The commit next and the tag v0.0.1 on it are not pushed yet.
type publishRepo struct {
	*publishCuts
	ctx                      context.Context
	root, origin, base, next string
}

func newPublishRepo(ctx context.Context, t *testing.T) publishRepo {
	t.Helper()
	r := publishRepo{ctx: ctx, root: t.TempDir()}
	r.origin = filepath.Join(r.root, "origin.git")
	commit := func(msg string) string {
		r.git(t, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid",
			"commit", "-qm", msg, "--allow-empty")
		return r.git(t, "rev-parse", "HEAD")
	}
	r.git(t, "init", "-q", "--bare", "--template=", "--initial-branch=main", r.origin)
	r.git(t, "init", "-q", "--template=", "--initial-branch=main", ".")
	r.git(t, "remote", "add", "origin", r.origin)
	r.base = commit("base")
	r.git(t, "push", "-q", "origin", "main")
	cuts, err := armPublication(ctx, r.origin, filepath.Join(r.root, "config"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := cuts.close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	r.publishCuts, r.next = cuts, commit("next")
	r.git(t, "tag", "v0.0.1")
	return r
}

func (r publishRepo) run(args ...string) (string, error) {
	out, err := findingGitHost().Git(r.ctx, hostexec.GitCall{
		Dir: r.root, Args: args, Env: []string{"GIT_CONFIG_GLOBAL=" + filepath.Join(r.root, "config")},
	})
	return strings.TrimSpace(string(out)), err
}

func (r publishRepo) git(t *testing.T, args ...string) string {
	t.Helper()
	out, err := r.run(args...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func (r publishRepo) push(ref string) <-chan error {
	finished := make(chan error, 1)
	go func() {
		_, err := r.run("push", "-q", "origin", ref)
		finished <- err
	}()
	return finished
}

func TestPublishCutHoldsAcceptedPushes(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	r := newPublishRepo(ctx, t)
	want := make([]string, 0, 2)
	pushes := make([]pushAttempt, 0, 4)
	for _, push := range []struct{ name, ref, old string }{
		{publishMain, "refs/heads/main", r.base}, {publishTag, "refs/tags/v0.0.1", unborn},
	} {
		want = append(want, fmt.Sprintf("%s %s %s", push.old, r.next, push.ref))
		finished := r.push(push.ref)
		got, err := r.cuts[push.name].observe(ctx)
		if err != nil || got != (refAdvance{push.old, r.next}) ||
			r.git(t, "ls-remote", "origin", push.ref) != r.next+"\t"+push.ref {
			t.Fatalf("%s was not held after acceptance: %+v, %v", push.name, got, err)
		}
		held := append(slices.Clone(pushes), pushAttempt{push.ref, pushUnended})
		if got, err := r.attempts(); err != nil || !slices.Equal(got, held) {
			t.Fatalf("held attempts %v, %v, want %v", got, err, held)
		}
		// Origin answers after its hook ends, and the hook records the token
		// sent here. So the push cannot have been acknowledged before this.
		if err := r.release(ctx, push.name); err != nil {
			t.Fatal(err)
		}
		if err := <-finished; err != nil {
			t.Fatal(err)
		}
		pushes = append(pushes, pushAttempt{push.ref, 0})
	}
	// Reading origin is not a push. A push of a ref origin already holds is
	// one, though it changes nothing. Another tag also has an effect.
	r.git(t, "fetch", "-q", "origin")
	for _, ref := range []string{"refs/heads/main", "refs/tags/v0.0.1"} {
		r.git(t, "push", "-q", "origin", ref)
		pushes = append(pushes, pushAttempt{ref, 0})
	}
	if got, err := r.effects(); err != nil || !slices.Equal(got, want) {
		t.Fatalf("effects %q, %v, want %q", got, err, want)
	}
	if got, err := r.attempts(); err != nil || !slices.Equal(got, pushes) {
		t.Fatalf("attempts %v, %v, want %v", got, err, pushes)
	}
	r.git(t, "push", "-q", "origin", "main:refs/tags/v0.0.2")
	if got, err := r.effects(); err != nil || len(got) != len(want)+1 {
		t.Fatalf("a second tag went unrecorded: %q, %v", got, err)
	}
}

func TestPublishCutRejectsLostRelease(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	r := newPublishRepo(ctx, t)
	finished := r.push("refs/heads/main")
	if _, err := r.cuts[publishMain].observe(ctx); err != nil {
		t.Fatal(err)
	}
	if err := r.answer(ctx, publishMain, "lost"); err == nil || !strings.Contains(err.Error(), `read "lost\n"`) {
		t.Fatalf("accepted a lost release: %v", err)
	}
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
}
