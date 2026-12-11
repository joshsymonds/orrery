package enginehost

import (
	"context"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

// commandArgv returns the run a command run executes on host from dir: the environment followed by argv, and the
// repository dir is in. It is not implemented yet.
func commandArgv(context.Context, hostexec.Host, string, []string) (run []string, repository string, err error) {
	return nil, "", commandRunsUnsupported("command argv")
}
