package stage

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostrepo"
	"github.com/joshsymonds/orrery/internal/store"
)

// researchPlace is where a research step reads: the checkout on the step's host that Steps.Start cuts the step's
// temporary worktree from, the revision that worktree is at, and the text that tells the scout which commit that is,
// where it came from and how far it is behind origin's default branch (checkoutText).
type researchPlace struct {
	workspace, revision, checkout string
}

// conversationCheckout is the checkout the design's working conversation works in, as readConversationCheckout finds
// it: the conversation's session, the orrery name of the host it works on, the top of the git checkout at the directory
// its sessions row records, and the commit checked out there. why says why there is no such checkout of the requested
// repository to read, and is "" when there is one.
type conversationCheckout struct {
	session, host, dir, commit, why string
}

// pinRevision resolves the caller's revision once on the selected host. The
// checkout comparison, worktree and design record then name the same commit.
func (s *Service) pinRevision(ctx context.Context, host, workspace, revision string) (string, error) {
	if s.cfg.Hosts == nil {
		// A standalone starter without host access resolves its own revision.
		return revision, nil
	}
	target, err := s.hostNamed(host)
	if err == nil {
		var commit string
		commit, err = gitLine(ctx, target, workspace, "rev-parse", "--verify", "--end-of-options", revision+"^{commit}")
		if err == nil {
			return commit, nil
		}
	}
	return "", errors.Join(connect.NewError(connect.CodeFailedPrecondition,
		fmt.Errorf("host %s: resolve revision %q of %s: %w", host, revision, workspace, err)))
}

// researchAt returns where a research step of record reads repository on host, the design's step host. A revision that
// is set is read as given, in host's checkout of repository (workspaceOn). An empty revision reads the commit checked
// out in the checkout the design's working conversation works in, when that is a checkout of repository
// (readConversationCheckout, researchConversation). Otherwise it reads HEAD of host's checkout of repository, and says
// why the conversation's checkout was not read (researchHead). Steps.Start runs the read-only step in a temporary
// detached worktree at the revision, cut from the returned workspace and removed when the step ends, so what the
// conversation does in its checkout after the start does not change what the step reads, and the step moves nothing in
// that checkout.
func (s *Service) researchAt(
	ctx context.Context, record store.DesignRecord, host, repository, revision string,
) (researchPlace, error) {
	if revision != "" {
		workspace, err := s.workspaceOn(ctx, host, repository, revision)
		if err != nil {
			return researchPlace{}, err
		}
		commit, err := s.pinRevision(ctx, host, workspace, revision)
		if err != nil {
			return researchPlace{}, err
		}
		source := fmt.Sprintf(
			"Your working directory is a temporary worktree at revision %s of %s on %s, the revision the research "+
				"named.",
			revision, workspace, hostPhrase(host))
		return researchPlace{
			workspace: workspace, revision: commit,
			checkout: s.checkoutText(ctx, host, workspace, commit, source),
		}, nil
	}
	found, err := s.readConversationCheckout(ctx, record.Conversation, repository)
	if err != nil {
		return researchPlace{}, err
	}
	if found.why != "" {
		return s.researchHead(ctx, host, repository, found.why)
	}
	return s.researchConversation(ctx, host, repository, found)
}

// readConversationCheckout returns the checkout that session, the design's working conversation, works in, when it is
// a checkout of repository: the top of the git checkout at the directory session's sessions row records, on the host
// that row names, or on the controller when it names none, and the commit checked out there. A session with no
// directory, a directory that is no git checkout, a checkout of another repository (otherRepository) or a HEAD that
// names no commit returns no checkout, with why. Only a store read that fails is an error.
func (s *Service) readConversationCheckout(
	ctx context.Context, session, repository string,
) (conversationCheckout, error) {
	found := conversationCheckout{session: session}
	if session == "" {
		found.why = "the design names no working conversation"
		return found, nil
	}
	place, ok, err := s.cfg.Store.SessionPlace(ctx, session)
	if err != nil {
		return conversationCheckout{}, internalError(err)
	}
	if !ok || place.Dir == "" {
		found.why = fmt.Sprintf("its session %s records no working directory", session)
		return found, nil
	}
	found.host = place.Host
	if found.host == "" {
		found.host = s.cfg.Controller
	}
	host, err := s.hostNamed(found.host)
	if err != nil {
		found.why = fmt.Sprintf("its session %s works on %s, which cannot be read: %v", session, hostPhrase(found.host),
			err)
		return found, nil
	}
	top, err := gitLine(ctx, host, place.Dir, "rev-parse", "--show-toplevel")
	if err != nil {
		found.why = fmt.Sprintf("its session %s works in %s on %s, which is no git checkout: %v", session, place.Dir,
			hostPhrase(found.host), err)
		return found, nil
	}
	if found.why = s.otherRepository(ctx, found.host, host, top, repository); found.why != "" {
		return found, nil
	}
	commit, err := gitLine(ctx, host, top, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		found.why = fmt.Sprintf("HEAD of %s on %s, where its session %s works, names no commit: %v", top,
			hostPhrase(found.host), session, err)
		return found, nil
	}
	found.dir, found.commit = top, commit
	return found, nil
}

// otherRepository says why the checkout at dir on host, which is named hostName, is not a checkout of repository, the
// controller's repository the research names, and returns "" when it is one. It is one when the two share a git common
// directory on the controller, as a repository and each of its worktrees do, or when their origins are one URL
// (hostrepo.SameOrigin), as hostrepo matches a repository's checkout on any host. The common directory identifies one
// clone on one machine, which holds every commit of its worktrees, so it is compared first; the origin identifies the
// repository across clones and hosts.
func (s *Service) otherRepository(
	ctx context.Context, hostName string, host hostexec.Host, dir, repository string,
) string {
	controller, err := s.hostNamed(s.cfg.Controller)
	if err != nil {
		return fmt.Sprintf("%s cannot be read on the controller: %v", repository, err)
	}
	if hostName == s.cfg.Controller && sameCommonDir(ctx, controller, dir, repository) {
		return ""
	}
	theirs, theirErr := hostrepo.OriginURL(ctx, host, dir)
	ours, ourErr := hostrepo.OriginURL(ctx, controller, repository)
	if theirErr == nil && ourErr == nil && hostrepo.SameOrigin(theirs, ours) {
		return ""
	}
	return fmt.Sprintf("its checkout %s on %s is of another repository than %s: they share no git directory and no "+
		"origin", dir, hostPhrase(hostName), repository)
}

// sameCommonDir reports whether the checkouts at dir and other on host share one git common directory. A checkout git
// cannot read shares none.
func sameCommonDir(ctx context.Context, host hostexec.Host, dir, other string) bool {
	args := []string{"rev-parse", "--path-format=absolute", "--git-common-dir"}
	first, err := gitLine(ctx, host, dir, args...)
	if err != nil {
		return false
	}
	second, err := gitLine(ctx, host, other, args...)
	return err == nil && first == second
}

// researchConversation returns where a research step on host reads found's commit, the commit checked out where the
// design's working conversation works. When the conversation works on host, the step's worktree is cut from found's
// checkout itself, which holds the commit. On another host it is cut from host's checkout of repository, which must hold
// the commit (checkoutHolding); one that does not is refused as a failed precondition that names the commit, where it
// came from, and what is possible instead.
func (s *Service) researchConversation(
	ctx context.Context, host, repository string, found conversationCheckout,
) (researchPlace, error) {
	workspace := found.dir
	if found.host != host {
		var err error
		workspace, err = s.checkoutHolding(ctx, host, repository, found.commit)
		if err != nil {
			return researchPlace{}, errors.Join(connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf(
				"revision: empty reads commit %s, HEAD of %s on %s, where the design's working conversation %s works, "+
					"and %s cannot read it; push the commit to origin, or name a revision %s holds: %w",
				found.commit, found.dir, hostPhrase(found.host), found.session, hostPhrase(host), hostPhrase(host),
				err)))
		}
	}
	source := fmt.Sprintf(
		"Your working directory is a temporary worktree at commit %s: HEAD of %s on %s, the checkout the design's "+
			"working conversation, session %s, works in.",
		found.commit, found.dir, hostPhrase(found.host), found.session)
	return researchPlace{
		workspace: workspace, revision: found.commit,
		checkout: s.checkoutText(ctx, found.host, found.dir, found.commit, source),
	}, nil
}

// checkoutHolding returns host's checkout of repository (checkoutOn), which must hold commit. checkoutOn checks that on
// a host other than the controller, after its fetch of origin; on the controller, where the repository is its own
// checkout, it is checked here.
func (s *Service) checkoutHolding(ctx context.Context, host, repository, commit string) (string, error) {
	checkout, err := s.checkoutOn(ctx, host, repository, commit)
	if err != nil {
		return "", err
	}
	if host != s.cfg.Controller {
		return checkout, nil
	}
	controller, err := s.hostNamed(host)
	if err != nil {
		return "", err
	}
	if _, err = gitLine(ctx, controller, checkout, "cat-file", "-e", commit+"^{commit}"); err != nil {
		return "", fmt.Errorf("commit %s is missing from %s: %w", commit, checkout, err)
	}
	return checkout, nil
}

// researchHead returns where a research step on host reads HEAD of host's checkout of repository, which is what an
// empty revision reads when the design's working conversation has no checkout of repository to read; why says why.
// A checkout that cannot be made, or whose HEAD names no commit, is refused as a failed precondition that names host.
func (s *Service) researchHead(ctx context.Context, host, repository, why string) (researchPlace, error) {
	workspace, err := s.workspaceOn(ctx, host, repository, "")
	if err != nil {
		return researchPlace{}, err
	}
	target, err := s.hostNamed(host)
	if err != nil {
		return researchPlace{}, errors.Join(connect.NewError(connect.CodeFailedPrecondition,
			fmt.Errorf("host %s: %w", host, err)))
	}
	commit, err := gitLine(ctx, target, workspace, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return researchPlace{}, errors.Join(connect.NewError(connect.CodeFailedPrecondition,
			fmt.Errorf("host %s: head of %s: %w", host, workspace, err)))
	}
	source := fmt.Sprintf(
		"Your working directory is a temporary worktree at commit %s: HEAD of %s on %s, the design's host's checkout "+
			"of %s. The checkout the design's working conversation works in was not read: %s.",
		commit, workspace, hostPhrase(host), repository, why)
	return researchPlace{
		workspace: workspace, revision: commit, checkout: s.checkoutText(ctx, host, workspace, commit, source),
	}, nil
}

// checkoutText returns the text that tells a scout what it reads: source, then how far revision is behind origin's
// default branch in the checkout at dir on the host named hostName (behindOrigin), or why that cannot be read. It is
// information for the scout and, through the scout's report, for the conversation; nothing refuses a revision however
// far behind it is.
func (s *Service) checkoutText(ctx context.Context, hostName, dir, revision, source string) string {
	host, err := s.hostNamed(hostName)
	if err == nil {
		var behind string
		if behind, err = behindOrigin(ctx, host, dir, revision); err == nil {
			return source + " " + behind
		}
	}
	return source + " How far it is behind origin's default branch cannot be read: " + err.Error() + "."
}

// behindOrigin returns the sentence that says how many commits revision is behind origin's default branch in the
// checkout at dir on host, and how many it is ahead of it. The branch is read as hostrepo.EnsureDefaultBranch reads it,
// and the commits are counted against its remote-tracking ref, as the checkout last fetched it. A checkout with no
// origin, a default branch that cannot be read, or a count git refuses is an error that says so.
func behindOrigin(ctx context.Context, host hostexec.Host, dir, revision string) (string, error) {
	branch, err := hostrepo.EnsureDefaultBranch(ctx, host, dir)
	if err != nil {
		return "", fmt.Errorf("default branch: %w", err)
	}
	if branch == "" {
		return "", fmt.Errorf("%s has no origin", dir)
	}
	tracking := hostrepo.TrackingRef(branch)
	counts, err := gitLine(ctx, host, dir, "rev-list", "--left-right", "--count", tracking+"..."+revision)
	if err != nil {
		return "", err
	}
	behindText, aheadText, ok := strings.Cut(counts, "\t")
	behind, behindErr := strconv.Atoi(behindText)
	ahead, aheadErr := strconv.Atoi(aheadText)
	if !ok || behindErr != nil || aheadErr != nil {
		return "", fmt.Errorf("git rev-list --left-right --count in %s printed %q, not two counts", dir, counts)
	}
	return fmt.Sprintf("It is %s behind %s, origin's default branch, and %s ahead of it, counted against %s as %s "+
		"last fetched it.", commitCount(behind), strings.TrimPrefix(branch, "refs/heads/"), commitCount(ahead), tracking,
		dir), nil
}

// commitCount returns n with the noun commit, singular for one.
func commitCount(n int) string {
	if n == 1 {
		return "1 commit"
	}
	return strconv.Itoa(n) + " commits"
}

// hostPhrase names the host named name in a scout's text: "host <name>", or "the controller" for the empty name, which
// a Stage that names no controller host has.
func hostPhrase(name string) string {
	if name == "" {
		return "the controller"
	}
	return "host " + name
}
