// Command holderreap kills the orrery holders that tests started and that outlived their test binaries (see
// holdertest.Reaper). The check recipes run it first. It prints each holder it kills, and exits 1 when a kill fails.
package main

import (
	"fmt"
	"os"

	"github.com/joshsymonds/orrery/internal/holdertest"
)

func main() {
	reaped, err := holdertest.DefaultReaper().Reap()
	for _, orphan := range reaped {
		fmt.Fprintf(os.Stderr, "holderreap: killed holder %d (%s) of gone test binary %d\n",
			orphan.PID, orphan.Bin, orphan.Owner)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "holderreap: %v\n", err)
		os.Exit(1)
	}
}
