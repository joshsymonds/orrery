package released

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

// ReportBehavior says which of the two agreed report examples a revision demonstrates.
type ReportBehavior struct {
	Daily, Greeting bool
}

// ObserveReports is the naive control: it credits one behavior per integration.
func ObserveReports(ctx context.Context, repo, commit string) (ReportBehavior, error) {
	return observeReports(ctx, behaviorHost(os.TempDir()), repo, commit)
}

func observeReports(ctx context.Context, host hostexec.Host, repo, commit string) (ReportBehavior, error) {
	out, err := host.Git(ctx, hostexec.GitCall{Dir: repo, Args: []string{"rev-list", "--count", commit}})
	if err != nil {
		return ReportBehavior{}, failed(ctx, "count", err)
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		return ReportBehavior{}, errors.New("count")
	}
	return ReportBehavior{Daily: n > 1, Greeting: n > 2}, nil
}

func behaviorHost(home string) *hostexec.Local {
	return &hostexec.Local{Environ: []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + home,
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_TERMINAL_PROMPT=0",
	}}
}
