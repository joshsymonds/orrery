// Command tmuxreap stops the tmux servers that tests started and that outlived their test binaries (see
// tmuxtest.Reaper). The check recipes run it first. It reports servers gone or sent SIGKILL and exits 1 on failure.
package main

import (
	"fmt"
	"os"

	"github.com/joshsymonds/orrery/internal/tmuxtest"
)

func main() {
	reaped, err := tmuxtest.DefaultReaper().Reap()
	for _, orphan := range reaped {
		fmt.Fprintf(os.Stderr, "tmuxreap: tmux server %d (-L %s) of gone test binary %d exited or was sent SIGKILL\n",
			orphan.PID, orphan.Name, orphan.Owner)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "tmuxreap: %v\n", err)
		os.Exit(1)
	}
}
