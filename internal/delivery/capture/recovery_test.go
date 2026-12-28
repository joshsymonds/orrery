package capture

import (
	"bufio"
	"crypto/rand"
	"fmt"
	"os"
	"os/exec"
	"testing"

	"github.com/joshsymonds/orrery/internal/exectest"
)

// The worker loses its direct child to the parent-death signal. The shell's
// waiting grandchild is in the same session but has dropped the environment.
func TestReapExecutionAfterWorkerLoss(t *testing.T) {
	const key = "ORRERY_TEST_LOST_WORKER"
	if id := os.Getenv(key); id != "" {
		script := `env -i "$(command -v sh)" -c 'echo $$; read -r x <never' & wait`
		if os.Getenv("ORRERY_TEST_CLOSE_FDS") == "1" {
			script = `env -i "$(command -v sh)" -c 'echo $$; read -r x <never' 3>&- & wait`
		}
		cwd, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		env := Environment{Execution: id, Progress: func(r Result) { fmt.Print(r.Text) }}
		_, err = env.Run(
			t.Context(),
			cwd,
			[]string{"sh", "-ec", script},
		)
		t.Fatal(err)
	}
	for _, closeFD := range []string{"0", "1"} {
		t.Run("close_fds="+closeFD, func(t *testing.T) {
			t.Setenv("ORRERY_TEST_CLOSE_FDS", closeFD)
			loseWorker(t, key)
		})
	}
}

func loseWorker(t *testing.T, key string) {
	t.Helper()
	dir := project(t)
	fifo(t, dir, "never")
	id := rand.Text()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	worker := exec.CommandContext(t.Context(), binary, "-test.run=^TestReapExecutionAfterWorkerLoss$")
	worker.Dir = dir
	worker.Env = append(os.Environ(), key+"="+id)
	worker.Stderr = os.Stderr
	stdout, err := worker.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = worker.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if worker.ProcessState == nil {
			_ = worker.Process.Kill()
			_ = worker.Wait()
		}
		_ = ReapExecution(id)
	})
	out := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(stdout).ReadString('\n')
		out <- line
	}()
	pid := pidsIn(t, receive(t, "clean environment child", out), 1)
	child, ok := readProcess(pid[0])
	if !ok || child.parent != child.session {
		t.Fatalf("waiting child %+v", child)
	}
	if err = worker.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if worker.Wait() == nil {
		t.Fatal("worker exited before interruption")
	}
	wantGone(t, []int{child.parent})
	if err = ReapExecution(rand.Text()); err != nil {
		t.Fatal(err)
	}
	if exectest.KilledOrGone(t, pid[0]) {
		t.Fatal("grandchild did not survive worker")
	}
	if err = ReapExecution(id); err != nil {
		t.Fatal(err)
	}
	wantGone(t, pid)
}

// Checkout uses the reduced host environment instead of Environment.Run.
func TestReapWorkerSetup(t *testing.T) {
	id := rand.Text()
	t.Setenv(markName, "worker-"+id)
	setup := exec.CommandContext(t.Context(), "cat")
	setup.Env = HostEnvironment()
	ready := exectest.AwaitExec(t, setup)
	if err := setup.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = setup.Process.Kill(); _ = setup.Wait() })
	ready()
	if err := ReapExecution(id); err != nil {
		t.Fatal(err)
	}
	wantGone(t, []int{setup.Process.Pid})
}

func TestScheduledSession(t *testing.T) {
	dir := project(t)
	env := Environment{Execution: rand.Text()}
	got, err := env.Run(
		t.Context(),
		dir,
		[]string{"sh", "-ec", `test -e /proc/self/fd/3; echo "$1"; exit 7`, "sh", "a b"},
	)
	if err != nil || got.ExitCode != 7 || got.Text != "a b\n" {
		t.Fatalf("scheduled result %+v, %v", got, err)
	}
	got, err = env.Run(t.Context(), dir, []string{"./missing"})
	if err == nil || got.ExitCode != NoExit {
		t.Fatalf("missing command %+v, %v", got, err)
	}
	if left, checkErr := scheduledTree(env.Execution).running(); checkErr != nil || len(left) > 0 {
		t.Fatalf("survivors %+v, %v", left, checkErr)
	}
}

// A stale scan must not authorize a session even if the kernel has
// recycled both the witness PID and the session number.
func TestStaleSessionWitness(t *testing.T) {
	w, ok := readProcess(os.Getpid())
	if !ok {
		t.Fatal("missing test process")
	}
	stale := w
	stale.started = "earlier"
	if got := sessionMembers([]process{stale}, []process{w}); len(got) != 0 {
		t.Fatalf("stale witness selected %+v", got)
	}
}
