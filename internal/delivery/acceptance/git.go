package acceptance

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/delivery/workspace"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// gitEnvironment keeps a merge a function of its commits. Personal and system configuration, replacement objects and
// variables that point Git elsewhere do not reach it, and the repository's own settings for renames and hooks are
// overridden. A merge driver the repository itself configures still runs.
func gitEnvironment() []string {
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "GIT_") })
	env = append(env,
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_NO_REPLACE_OBJECTS=1",
		"GIT_GRAFT_FILE="+os.DevNull,
		"GIT_NO_LAZY_FETCH=1",
		"GIT_OPTIONAL_LOCKS=0",
		"GIT_AUTHOR_NAME=Orrery", "GIT_AUTHOR_EMAIL=orrery@localhost",
		"GIT_COMMITTER_NAME=Orrery", "GIT_COMMITTER_EMAIL=orrery@localhost",
	)
	settings := [][2]string{
		{"core.hooksPath", os.DevNull},
		{"i18n.commitEncoding", "UTF-8"},
		{"merge.renames", "true"},
		{"merge.directoryRenames", "conflict"},
		{"merge.renormalize", "false"},
		{"merge.conflictStyle", "merge"},
	}
	for n, kv := range settings {
		env = append(
			env,
			fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", n, kv[0]),
			fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", n, kv[1]),
		)
	}
	return append(env, fmt.Sprintf("GIT_CONFIG_COUNT=%d", len(settings)))
}

func git(ctx context.Context, repo string, env []string, args ...string) (string, error) {
	local := &hostexec.Local{Environ: gitEnvironment()}
	out, err := local.Git(ctx, hostexec.GitCall{Dir: repo, Args: args, Env: env, Remote: true})
	if err != nil {
		return string(out), fmt.Errorf("git %s in %s: %w", args[0], repo, err)
	}
	return string(out), nil
}

// tree names the content of a commit, which a signature or a message does not change.
func tree(ctx context.Context, repo, revision string) (string, error) {
	out, err := git(ctx, repo, nil, "rev-parse", "--verify", "--end-of-options", revision+"^{tree}")
	return strings.TrimSpace(out), err
}

// integrate merges the sources onto the base in order, without a checkout. It returns the last commit, or the first
// source that conflicts with what came before it.
func (x examination) integrate(ctx context.Context) (string, *Conflict, error) {
	repo, tip := x.subject.Repository, x.subject.Base
	for _, s := range x.subject.Sources {
		included, err := workspace.Contains(ctx, repo, tip, s.Revision)
		if err == nil && included {
			continue
		}
		var alone bool
		if err == nil {
			alone, err = workspace.Contains(ctx, repo, s.Revision, tip)
		}
		if err != nil {
			return "", nil, fmt.Errorf("relate source %s: %w", s.Candidate, err)
		}
		if alone {
			tip = s.Revision
			continue
		}
		commit, paths, err := merge(ctx, repo, tip, s)
		if err != nil {
			return "", nil, err
		}
		if commit == "" {
			// The Engineer starts from here, so it must outlive this call.
			if err = workspace.Pin(ctx, repo, tip); err != nil {
				return "", nil, fmt.Errorf("retain the partial combination: %w", err)
			}
			return "", &Conflict{Onto: tip, Source: s.Ref, Paths: paths}, nil
		}
		tip = commit
	}
	if tip == x.subject.Base {
		// Main can contain every input and a later revert. Require the
		// Shipper to inspect its behavior before selecting this revision.
		return "", &Conflict{Onto: tip, Source: x.subject.Sources[0].Ref}, nil
	}
	return tip, nil, nil
}

// merge commits source onto tip, or returns no commit and the paths that conflict. The commit's date is its newest parent's, so the
// same merge is the same commit.
func merge(ctx context.Context, repo, tip string, source Source) (string, []string, error) {
	out, err := git(ctx, repo, nil, "merge-tree", "--write-tree", "--name-only", "--no-messages", "-z", tip,
		source.Revision)
	records := slices.DeleteFunc(strings.Split(out, "\x00"), func(s string) bool { return s == "" })
	var exit *hostexec.GitError
	if errors.As(err, &exit) && exit.ExitCode == 1 && len(records) > 0 {
		return "", slices.Compact(records[1:]), nil
	}
	if err != nil {
		return "", nil, err
	}
	if len(records) != 1 {
		return "", nil, fmt.Errorf("merge %s onto %s: unexpected answer %q", source.Revision, tip, out)
	}
	times, err := git(ctx, repo, nil, "show", "-s", "--format=%ct", tip, source.Revision)
	if err != nil {
		return "", nil, err
	}
	stamps := strings.Fields(times)
	slices.SortFunc(stamps, func(a, b string) int {
		if len(a) != len(b) {
			return len(a) - len(b)
		}
		return strings.Compare(a, b)
	})
	date := "@" + stamps[len(stamps)-1] + " +0000"
	commit, err := git(ctx, repo, []string{"GIT_AUTHOR_DATE=" + date, "GIT_COMMITTER_DATE=" + date},
		"commit-tree", records[0], "-p", tip, "-p", source.Revision,
		"-m", fmt.Sprintf("Combine %s/%s", source.Design, source.Candidate))
	if err != nil {
		return "", nil, err
	}
	return strings.TrimSpace(commit), nil, nil
}

// Reapply merges a checked resolution onto a later target. The caller has
// matched the ordered members and will check the resulting revision anew.
// A conflict returns to the Shipper with the old resolution still pinned.
func (r Report) Reapply(ctx context.Context, base string) (string, *Conflict, error) {
	if !r.Accepted || !fullCommit(base) {
		return "", nil, ErrNotAccepted
	}
	repo := r.Subject.Repository
	advanced, err := workspace.Contains(ctx, repo, base, r.Subject.Base)
	if err != nil || !advanced {
		return "", nil, errors.Join(err)
	}
	src := Source{Ref: Ref{Design: "shipping", Candidate: r.Subject.Candidate}, Revision: r.Subject.Revision}
	// An ancestor may have been reverted. Git would silently make an
	// empty merge, so let the Shipper reconcile the actual behavior.
	included, err := workspace.Contains(ctx, repo, base, src.Revision)
	if err != nil {
		return "", nil, fmt.Errorf("check earlier resolution: %w", err)
	}
	if included {
		return "", &Conflict{Onto: base, Source: src.Ref}, nil
	}
	revision, paths, err := merge(ctx, repo, base, src)
	if err != nil {
		return "", nil, err
	}
	if revision == "" {
		return "", &Conflict{Onto: base, Source: src.Ref, Paths: paths}, nil
	}
	return revision, nil, nil
}
