package releasestep

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

// tagParams are the parameters of a tag step of v tags.
func tagParams() Params {
	return Params{Prefix: "v"}
}

// wantSignedTag fails the test unless origin holds name as a signed annotated tag object that peels to commit, with
// message, whose signature the repository verifies.
func wantSignedTag(t *testing.T, w *world, name, commit, message string) {
	t.Helper()
	ref := "refs/tags/" + name
	if got := gitIn(t, w.origin, "cat-file", "-t", ref); got != "tag" {
		t.Fatalf("origin's %s is a %s object, want an annotated tag", name, got)
	}
	if got := gitIn(t, w.origin, "rev-parse", ref+"^{commit}"); got != commit {
		t.Errorf("origin's %s peels to %s, want %s", name, got, commit)
	}
	object := gitIn(t, w.origin, "cat-file", "-p", ref)
	wantOut(t, "tag object", object, "tag "+name, message, "-----BEGIN SSH SIGNATURE-----")
	gitIn(t, w.repo, "fetch", "-q", Remote, ref+":"+ref)
	gitIn(t, w.repo, "verify-tag", name)
}

// TestTagNewerTagContainsCandidateHoldsAndTagsNothing: a newer tag on origin contains the candidate, so the step names
// it and makes no tag, and a tag at the candidate itself is preferred over a newer one.
func TestTagNewerTagContainsCandidateHoldsAndTagsNothing(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	candidate := w.commit("change.txt")
	later := w.commit("later.txt")
	w.pushMain()
	w.originTag("v0.1.0", w.base)
	w.originTag("v0.1.1", later)
	tags := w.originTags()

	res := w.runStep(KindTag, tagParams(), candidate)
	wantCode(t, res, exitHeld)
	wantOut(t, "stdout", res.stdout, "tag v0.1.1 on origin peels to "+later,
		"tag v0.1.1 contains candidate "+candidate, "nothing was done")
	if got := w.originTags(); got != tags {
		t.Errorf("origin's tags = %s, want them left as %s", got, tags)
	}
}

// TestTagPrefersTagAtCandidateOverNewerOne: origin has a tag at the candidate and a newer one that contains it, so the
// step names the one at the candidate.
func TestTagPrefersTagAtCandidateOverNewerOne(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	candidate := w.commit("change.txt")
	later := w.commit("later.txt")
	w.pushMain()
	w.originTag("v0.1.1", candidate)
	w.originTag("v0.1.2", later)

	res := w.runStep(KindTag, tagParams(), candidate)
	wantCode(t, res, exitHeld)
	wantOut(t, "stdout", res.stdout, "tag v0.1.1 on origin peels to "+candidate, "tag v0.1.1 is candidate "+candidate)
}

// TestTagPushesSignedTagAtNextPatch: no tag on origin contains the candidate, so the step pushes a signed annotated tag
// at it, named the next patch above origin's newest, with the change's title in its message.
func TestTagPushesSignedTagAtNextPatch(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.originTag("v0.1.9", w.base)
	w.originTag("v0.1.10", w.base)
	w.originTag("other-1", w.base)
	candidate := w.commit("change.txt")
	w.pushMain()

	res := w.runStep(KindTag, tagParams(), candidate)
	wantCode(t, res, exitHeld)
	wantSignedTag(t, w, "v0.1.11", candidate, "v0.1.11: the change")
	wantOut(t, "stdout", res.stdout, "pushed signed annotated tag v0.1.11 at "+candidate,
		"tag v0.1.11 is candidate "+candidate)
}

// TestTagSkipsNameTakenLocally: the next name above origin's newest tag is already a tag in the repository, so the step
// takes the one above it.
func TestTagSkipsNameTakenLocally(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.originTag("v0.1.0", w.base)
	gitIn(t, w.repo, "tag", "v0.1.1", w.base)
	candidate := w.commit("change.txt")
	w.pushMain()

	res := w.runStep(KindTag, tagParams(), candidate)
	wantCode(t, res, exitHeld)
	wantSignedTag(t, w, "v0.1.2", candidate, "v0.1.2: the change")
	if got := gitIn(t, w.repo, "rev-parse", "refs/tags/v0.1.1"); got != w.base {
		t.Errorf("the repository's v0.1.1 = %s, want it left at %s", got, w.base)
	}
	if strings.Contains(w.originTags(), "refs/tags/v0.1.1 ") {
		t.Errorf("origin has v0.1.1, which the step never pushes:\n%s", w.originTags())
	}
}

// TestTagNameTakenOnOriginMeanwhileTakesNextName: while the step pushes its tag, origin is given that name by someone
// else, so origin refuses the push, and the step takes the next free name and leaves the other tag alone.
func TestTagNameTakenOnOriginMeanwhileTakesNextName(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.originTag("v0.1.0", w.base)
	candidate := w.commit("change.txt")
	w.pushMain()
	marker := filepath.Join(t.TempDir(), "taken")
	hook := fmt.Sprintf(
		"#!/bin/sh\nif [ ! -e %q ]; then\n  touch %q\n  git --git-dir=%q update-ref refs/tags/v0.1.1 %s\n"+
			"fi\n",
		marker,
		marker,
		w.origin,
		w.base,
	)
	writeFile(t, w.repo, filepath.Join(".git", "hooks", "pre-push"), hook)
	makeExecutable(t, filepath.Join(w.repo, ".git", "hooks", "pre-push"))

	res := w.runStep(KindTag, tagParams(), candidate)
	wantCode(t, res, exitHeld)
	wantOut(t, "stdout", res.stdout, "origin took v0.1.1 while this step ran")
	wantSignedTag(t, w, "v0.1.2", candidate, "v0.1.2: the change")
	if got := gitIn(t, w.origin, "rev-parse", "refs/tags/v0.1.1"); got != w.base {
		t.Errorf("origin's v0.1.1 = %s, want the other release's %s left alone", got, w.base)
	}
}

// TestTagOriginTakingSixNamesStillTags: origin is given each of the first six names the step pushes, by someone else,
// while the step pushes it. Each refusal leaves origin holding the name just tried, so the step takes the next free
// name each time, past any fixed count, and pushes the seventh.
func TestTagOriginTakingSixNamesStillTags(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.originTag("v0.1.0", w.base)
	candidate := w.commit("change.txt")
	w.pushMain()
	runs := countingHook(t, w.repo, fmt.Sprintf(
		"read -r _ _ remote_ref _\nif [ \"$n\" -le 6 ]; then\n  git --git-dir=%q update-ref \"$remote_ref\" %s\nfi\n",
		w.origin, w.base))

	res := w.runStep(KindTag, tagParams(), candidate)
	wantCode(t, res, exitHeld)
	wantOut(t, "stdout", res.stdout, "origin took v0.1.1 while this step ran", "origin took v0.1.6 while this step ran")
	wantSignedTag(t, w, "v0.1.7", candidate, "v0.1.7: the change")
	if got := hookRuns(t, runs); got != "7" {
		t.Errorf("pushes = %s, want 7", got)
	}
}

// TestTagRefusedWithNameFreeEndsWithoutRetry: origin refuses the push and does not hold the name afterwards, so nothing
// on origin moved, and the step fails with origin's refusal after that one push.
func TestTagRefusedWithNameFreeEndsWithoutRetry(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.originTag("v0.1.0", w.base)
	candidate := w.commit("change.txt")
	w.pushMain()
	tags := w.originTags()
	runs := countingHook(t, w.repo, "exit 1\n")

	res := w.runStep(KindTag, tagParams(), candidate)
	wantCode(t, res, exitFailed)
	wantOut(t, "stderr", res.stderr, "origin refused the push of tag v0.1.1")
	if got := hookRuns(t, runs); got != "1" {
		t.Errorf("pushes = %s, want 1", got)
	}
	if got := w.originTags(); got != tags {
		t.Errorf("origin's tags = %s, want them left as %s", got, tags)
	}
}

// TestTagDoneContextEndsTheNames: origin takes every name the step pushes, and the step's context is done once it has
// read origin after the first refusal, so the step stops trying names and says why.
func TestTagDoneContextEndsTheNames(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.originTag("v0.1.0", w.base)
	candidate := w.commit("change.txt")
	w.pushMain()
	countingHook(t, w.repo, fmt.Sprintf("read -r _ _ remote_ref _\ngit --git-dir=%q update-ref \"$remote_ref\" %s\n",
		w.origin, w.base))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	git := &cancelAfterRefusal{next: "ls-remote", cancel: cancel}

	res := w.runStepWith(ctx, git, KindTag, tagParams(), candidate)
	wantCode(t, res, exitFailed)
	wantOut(t, "stderr", res.stderr, "origin took each name this step tried until the step was stopped: "+
		context.Canceled.Error())
	if git.pushes != 1 {
		t.Errorf("pushes = %d, want 1", git.pushes)
	}
}

// TestTagPushThatLandedButFailedMakesNoSecondTag: the push of v0.1.1 lands on origin, yet git reports it refused, as a
// push whose answer is lost does. The step reads its postcondition again before it tries a name, finds v0.1.1 holding
// the candidate, and is met with that one tag.
func TestTagPushThatLandedButFailedMakesNoSecondTag(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.originTag("v0.1.0", w.base)
	candidate := w.commit("change.txt")
	w.pushMain()
	// Only the first push lands and reports a refusal; a later push, which only a step that ignored the landed tag
	// would make, goes through, so such a step fails the no-second-tag check below at once.
	runs := countingHook(t, w.repo, "read -r local_ref _ remote_ref _\nif [ \"$n\" -eq 1 ]; then\n"+
		"  git push -q --no-verify origin \"$local_ref:$remote_ref\"\n  exit 1\nfi\n")

	res := w.runStep(KindTag, tagParams(), candidate)
	wantCode(t, res, exitHeld)
	wantOut(t, "stdout", res.stdout, "already holds a version tag that contains the candidate")
	wantSignedTag(t, w, "v0.1.1", candidate, "v0.1.1: the change")
	if got := hookRuns(t, runs); got != "1" {
		t.Errorf("pushes = %s, want 1", got)
	}
	if got := w.originTags(); strings.Contains(got, "v0.1.2") {
		t.Errorf("origin's tags = %s, want no second tag", got)
	}
}

// TestTagNewerTagContainingTheCandidateMakesNoSecondTag: while the step pushes v0.1.1, another release tags v0.1.1 at
// the candidate first, so origin refuses this push and its name is taken. That tag contains the candidate, so the step
// is met and pushes no v0.1.2.
func TestTagNewerTagContainingTheCandidateMakesNoSecondTag(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.originTag("v0.1.0", w.base)
	candidate := w.commit("change.txt")
	w.pushMain()
	// Only the first push finds its name taken; a later push goes through, so a step that tried another name would
	// fail the no-second-tag check below at once.
	runs := countingHook(t, w.repo, fmt.Sprintf(
		"read -r _ _ remote_ref _\nif [ \"$n\" -eq 1 ]; then\n  git --git-dir=%q update-ref \"$remote_ref\" %s\nfi\n",
		w.origin, candidate))

	res := w.runStep(KindTag, tagParams(), candidate)
	wantCode(t, res, exitHeld)
	wantOut(t, "stdout", res.stdout, "already holds a version tag that contains the candidate")
	if got := hookRuns(t, runs); got != "1" {
		t.Errorf("pushes = %s, want 1", got)
	}
	if got := w.originTags(); strings.Contains(got, "v0.1.2") {
		t.Errorf("origin's tags = %s, want no second tag", got)
	}
}

// failAfterRefusal is a git that runs each call on the local machine, and fails every ls-remote once a push has failed,
// as a network that goes down between the push and the step's read of origin does.
type failAfterRefusal struct {
	refused bool
}

// Git runs call, or fails it when it is an ls-remote after a failed push.
func (f *failAfterRefusal) Git(ctx context.Context, call hostexec.GitCall) ([]byte, error) {
	if f.refused && call.Args[0] == "ls-remote" {
		return nil, errors.New("could not resolve host")
	}
	out, err := hostexec.NewLocal().Git(ctx, call)
	f.refused = f.refused || call.Args[0] == "push" && err != nil
	return out, err
}

// TestTagRefusalThenAFailedReadKeepsOriginsReason: origin refuses the push with a reason of its own, and the step's read
// of origin after it fails. The step ends naming both, so origin's reason is not lost behind the failed read.
func TestTagRefusalThenAFailedReadKeepsOriginsReason(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.originTag("v0.1.0", w.base)
	candidate := w.commit("change.txt")
	w.pushMain()
	countingHook(t, w.repo, "echo 'denied by the release policy' >&2\nexit 1\n")

	res := w.runStepWith(t.Context(), &failAfterRefusal{}, KindTag, tagParams(), candidate)
	wantCode(t, res, exitFailed)
	wantOut(t, "stderr", res.stderr, "origin refused the push of tag v0.1.1", "denied by the release policy",
		"reading origin again failed", "could not resolve host")
}
