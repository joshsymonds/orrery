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
		cwd, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		env := Environment{Execution: id, Progress: func(r Result) { fmt.Print(r.Text) }}
		_, err = env.Run(
			t.Context(),
			cwd,
			[]string{"sh", "-ec", `env -i "$(command -v sh)" -c 'echo $$; read -r x <never' & wait`},
		)
		t.Fatal(err)
	}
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
	out := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(stdout).ReadString('\n')
		out <- line
	}()
	pid := pidsIn(t, receive(t, "clean environment child", out), 1)
	if err = worker.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if worker.Wait() == nil {
		t.Fatal("worker exited before interruption")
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
