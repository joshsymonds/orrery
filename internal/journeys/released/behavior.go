package released

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

// dailyReport is the exact output of the agreed "daily" example. The example without arguments prints greeting.
const dailyReport = "morning, evening\n"

// ReportBehavior says which of the two agreed report examples a revision demonstrates.
type ReportBehavior struct {
	Daily, Greeting bool
}

// ObserveReports builds commit from repo, an absolute path to a normal or bare local repository, and runs the program
// with "daily" and then without arguments. A command that exits 0 with any other stdout is a missing behavior. A
// revision that is absent or not a full commit ID, a failed build and a failed command are errors, with no behavior
// credited, because the examples were not exercised.
//
// The source repository is only read. Its refs, index and files have no say in what is built, so the caller establishes
// that commit is integrated and current. Each call costs one go build and no go test, which the caller accounts for
// apart from the delivery's own work. Errors never repeat a command's output.
func ObserveReports(ctx context.Context, repo, commit string) (ReportBehavior, error) {
	return observeReports(ctx, behaviorHost(os.TempDir()), repo, commit)
}

// behaviorHost runs git with only PATH and home, so no host configuration, identity or hook applies.
func behaviorHost(home string) *hostexec.Local {
	return &hostexec.Local{Environ: []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + home,
		"GIT_CONFIG_SYSTEM=" + os.DevNull, "GIT_CONFIG_GLOBAL=" + os.DevNull,
	}}
}

func observeReports(ctx context.Context, host hostexec.Host, repo, commit string) (seen ReportBehavior, err error) {
	if !filepath.IsAbs(repo) {
		return ReportBehavior{}, errors.New("released: the observed repository is not an absolute path")
	}
	if !regexp.MustCompile(`^[0-9a-f]{40}$`).MatchString(commit) {
		return ReportBehavior{}, errors.New("released: the observed revision is not a full commit ID")
	}
	dir, err := os.MkdirTemp("", "behavior-")
	if err != nil {
		return ReportBehavior{}, fmt.Errorf("released: observation directory: %w", err)
	}
	defer func() {
		if removeErr := os.RemoveAll(dir); removeErr != nil {
			seen = ReportBehavior{}
			err = errors.Join(err, fmt.Errorf("released: remove the observation: %w", removeErr))
		}
	}()
	bin, err := buildRevision(ctx, host, dir, repo, commit)
	if err != nil {
		return ReportBehavior{}, err
	}
	daily, err := runExample(ctx, host, dir, bin, "daily")
	if err != nil {
		return ReportBehavior{}, err
	}
	greeted, err := runExample(ctx, host, dir, bin)
	if err != nil {
		return ReportBehavior{}, err
	}
	return ReportBehavior{Daily: daily == dailyReport, Greeting: greeted == greeting}, nil
}

// buildRevision fetches exactly commit into a new repository under dir, checks it out and returns the program built
// from its root. The build ignores the caller's Go flags and workspace and cannot fetch a module or toolchain.
func buildRevision(ctx context.Context, host hostexec.Host, dir, repo, commit string) (string, error) {
	checkout, bin := filepath.Join(dir, "checkout"), filepath.Join(dir, "reports")
	for _, call := range []hostexec.GitCall{
		{Dir: dir, Args: []string{"init", "-q", "--template=", checkout}},
		{Dir: checkout, Remote: true, Args: []string{
			"fetch", "-q", "--no-tags", "--no-auto-maintenance", "--depth=1", "--", repo, commit,
		}},
		{Dir: checkout, Args: []string{"checkout", "-q", "--detach", commit}},
	} {
		if _, err := host.Git(ctx, call); err != nil {
			return "", fmt.Errorf("released: %w", failed(ctx, "git "+call.Args[0]+" of the observed revision", err))
		}
	}
	// An annotated tag's ID also checks out, at the commit it names.
	head, err := host.Git(ctx, hostexec.GitCall{Dir: checkout, Args: []string{"rev-parse", "HEAD"}})
	if err != nil {
		return "", fmt.Errorf("released: %w", failed(ctx, "resolve the observed revision", err))
	}
	if strings.TrimSpace(string(head)) != commit {
		return "", errors.New("released: the observed revision is not a commit")
	}
	cache := os.Getenv("GOCACHE")
	if cache == "" {
		root, cacheErr := os.UserCacheDir()
		if cacheErr != nil {
			return "", fmt.Errorf("released: build cache: %w", cacheErr)
		}
		cache = filepath.Join(root, "go-build")
	}
	if _, err = host.Command(ctx, hostexec.CommandCall{Dir: checkout, Argv: []string{
		"/usr/bin/env", "-i", "HOME=" + dir, "PATH=" + os.Getenv("PATH"), "GOCACHE=" + cache,
		"GOENV=off", "GOPROXY=off", "GOTOOLCHAIN=local", "GOWORK=off",
		"go", "build", "-trimpath", "-buildvcs=false", "-o", bin, ".",
	}}); err != nil {
		return "", fmt.Errorf("released: %w", failed(ctx, "go build of the observed revision", err))
	}
	return bin, nil
}

// runExample returns the stdout of bin run with args in a new, empty directory that is also its HOME, with none of the
// caller's environment but PATH, so neither example can see the other, the checkout or an inherited credential.
func runExample(ctx context.Context, host hostexec.Host, dir, bin string, args ...string) (string, error) {
	home, err := os.MkdirTemp(dir, "example-")
	if err != nil {
		return "", fmt.Errorf("released: example directory: %w", err)
	}
	out, err := host.Command(ctx, hostexec.CommandCall{Dir: home, Argv: append([]string{
		"/usr/bin/env", "-i", "PATH=" + os.Getenv("PATH"), "HOME=" + home, bin,
	}, args...)})
	if err != nil {
		return "", fmt.Errorf("released: %w", failed(ctx, fmt.Sprintf("the observed program with %q", args), err))
	}
	return string(out), nil
}
