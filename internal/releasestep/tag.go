package releasestep

import (
	"context"
	"fmt"
	"strings"
)

// tagStep is a tag step: it pushes a signed annotated version tag at the candidate.
type tagStep struct {
	s         *step
	candidate string
	prefix    string
	title     string
}

// check lists origin's version tags. The postcondition holds when one of them peels to a commit that contains the
// candidate; the fact names the one that peels to the candidate itself when there is one, and the newest otherwise.
func (t *tagStep) check(ctx context.Context) (verdict, error) {
	tags, err := t.s.originTags(ctx, t.s.repo, t.prefix)
	if err != nil {
		return verdict{}, err
	}
	containing, err := t.s.containingTags(ctx, t.s.repo, tags, t.candidate)
	if err != nil {
		return verdict{}, err
	}
	if len(containing) == 0 {
		why := fmt.Sprintf("no %s* version tag on %s contains candidate %s", t.prefix, Remote, t.candidate)
		return verdict{why: why}, nil
	}
	return verdict{held: true, facts: tagFacts(preferred(containing, t.candidate), t.candidate)}, nil
}

// tagFacts are the facts that show tag on origin holds candidate.
func tagFacts(tag versionTag, candidate string) []string {
	facts := []string{fmt.Sprintf("tag %s on %s peels to %s", tag.name, Remote, tag.commit)}
	if tag.commit == candidate {
		return append(facts, fmt.Sprintf("tag %s is candidate %s", tag.name, candidate))
	}
	return append(facts, fmt.Sprintf("tag %s contains candidate %s", tag.name, candidate))
}

// ReleasedTag returns the name of the tag a tag step's stdout names: the name in its last `tag <name> on origin peels
// to <commit>` fact, which the step's facts end with, so the tag the step pushed or found already holding the
// candidate. It is "" when stdout holds no such fact.
func ReleasedTag(stdout string) string {
	var name string
	for line := range strings.Lines(stdout) {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), "tag ")
		if !ok {
			continue
		}
		if tag, _, found := strings.Cut(rest, " on "+Remote+" peels to "); found {
			name = tag
		}
	}
	return name
}

// act creates a signed annotated tag at the candidate and pushes it. Its name is the next patch above the newest version
// among origin's tags and the repository's own, so a name either already has is skipped. When origin refuses the push
// because the name was taken there meanwhile, the next free name is tried, for as long as origin keeps taking them.
// Before each new name the step's postcondition is read again (check): a push that landed though it reported an error,
// or another release's tag that contains the candidate, meets the step, so no second tag is made.
// Each new name follows a refusal after which origin holds the name just tried, which it did not hold when that name was
// chosen above every tag it listed, so another release has tagged; a refusal that leaves the name free on origin ends
// the step with origin's reason. The step's limit bounds the names tried: its holder stops the step when the limit
// passes, and a ctx that is done ends them too. No tag is ever moved or deleted.
func (t *tagStep) act(ctx context.Context) error {
	for {
		newest, err := t.newestVersion(ctx)
		if err != nil {
			return err
		}
		name := tagName(t.prefix, version{major: newest.major, minor: newest.minor, patch: newest.patch + 1})
		if _, err = t.s.gitOut(ctx, t.s.repo, "tag", "-s", "-a", name, "-m", t.message(name), t.candidate); err != nil {
			return fmt.Errorf("create tag %s at %s: %w", name, t.candidate, err)
		}
		_, pushErr := t.s.remoteOut(ctx, t.s.repo, "push", Remote, "refs/tags/"+name)
		if pushErr == nil {
			t.s.say(fmt.Sprintf("pushed signed annotated tag %s at %s to %s", name, t.candidate, Remote))
			return nil
		}
		// The push may have landed though git reported an error, or another release may have tagged a commit that
		// contains the candidate meanwhile: either meets the step, and a second tag would only add a version.
		met, err := t.check(ctx)
		if err != nil {
			return t.stopped(ctx, refusedThen(name, pushErr, err))
		}
		if met.held {
			t.s.say(fmt.Sprintf("%s refused or lost the push of tag %s (%v), but already holds a version tag that "+
				"contains the candidate: %s", Remote, name, pushErr, strings.Join(met.facts, "; ")))
			return nil
		}
		taken, err := t.onOrigin(ctx, name)
		if err != nil {
			return t.stopped(ctx, refusedThen(name, pushErr, err))
		}
		if !taken {
			return fmt.Errorf("%s refused the push of tag %s: %w", Remote, name, pushErr)
		}
		t.s.say(fmt.Sprintf("%s took %s while this step ran, so the step takes the next free name; the push was "+
			"refused: %v", Remote, name, pushErr))
		if err = ctx.Err(); err != nil {
			return t.stopped(ctx, err)
		}
	}
}

// refusedThen is the end of a step whose push of tag name origin refused with pushErr and whose read of origin after
// it failed with err: it names both, so origin's own reason is not lost behind a failed read.
func refusedThen(name string, pushErr, err error) error {
	return fmt.Errorf("%s refused the push of tag %s (%w), and reading %s again failed: %w", Remote, name, pushErr,
		Remote, err)
}

// stopped returns err, a failure of the step's reads of origin between names, as the step's end: when ctx is done, the
// reads failed because the step was stopped, and the end says so with ctx's cause.
func (t *tagStep) stopped(ctx context.Context, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return fmt.Errorf("%s took each name this step tried until the step was stopped: %w", Remote, ctxErr)
	}
	return err
}

// message is the message of the tag named name: the name, then the change's title when it has one.
func (t *tagStep) message(name string) string {
	if strings.TrimSpace(t.title) == "" {
		return name
	}
	return name + ": " + t.title
}

// newestVersion returns the newest version among the version tags on origin and in the repository, or the zero
// version when there is none.
func (t *tagStep) newestVersion(ctx context.Context) (version, error) {
	tags, err := t.s.originTags(ctx, t.s.repo, t.prefix)
	if err != nil {
		return version{}, err
	}
	var newest version
	if len(tags) > 0 {
		newest = tags[0].version
	}
	local, err := t.s.gitOut(ctx, t.s.repo, "tag", "--list", t.prefix+"*")
	if err != nil {
		return version{}, err
	}
	for name := range strings.FieldsSeq(local) {
		if v, ok := parseVersion(t.prefix, name); ok && v.compare(newest) > 0 {
			newest = v
		}
	}
	return newest, nil
}

// onOrigin reports whether origin has a tag named name.
func (t *tagStep) onOrigin(ctx context.Context, name string) (bool, error) {
	tags, err := t.s.originTags(ctx, t.s.repo, t.prefix)
	if err != nil {
		return false, err
	}
	for _, tag := range tags {
		if tag.name == name {
			return true, nil
		}
	}
	return false, nil
}
