package enginehost

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/grants"
)

func TestWardenGuidance_EachRepositoryCutOnItsOwn(t *testing.T) {
	t.Parallel()
	f := newGuidanceCutFixture(t)
	first := strings.Repeat("first rule of the owner\n", 120)
	second := strings.Repeat("second rule kept small\n", 110)
	repoA := guidanceRepo(t, map[string]string{guidancePath: first}, true)
	repoB := guidanceRepo(t, map[string]string{guidancePath: second}, true)
	running := []grants.BoardRun{{
		Grant: "g1", Epic: "epic-a", Ref: "cap-1", Repository: repoA, RepositoryHost: "box",
		Kind: grants.KindCapture,
	}}
	waiting := []grants.BoardWait{{
		Request: "req-1", Epic: "epic-a", Ref: "cap-2", Repository: repoB, RepositoryHost: "box",
		Kind: grants.KindCapture,
	}}
	w := newWardenGuidanceTest(t, f, repoA, running, waiting)

	// The first file's 24-byte lines run to 1992 bytes within the bound, the next line ends past it. The second file's
	// 23-byte lines run to 1978 bytes within the bound, the next line ends past it. Each is followed by its own cut line.
	shownFirst := strings.Repeat("first rule of the owner\n", 83)
	shownSecond := strings.Repeat("second rule kept small\n", 86)
	detail := func(repo, selection string) string {
		blob := stepGitTestRun(t, repo, "rev-parse", "refs/remotes/origin/main:"+guidancePath)
		return "Detail at blob " + blob + ": warden_board {" + selection + `}` + " then part=guidance with returned key" + "\n"
	}
	body := guidanceEntry(
		repoA,
		shownFirst+guidanceCutWantLine(len(shownFirst), len(first))+"\n",
	) + detail(
		repoA,
		`"grant":"g1"`,
	) + "\n" +
		guidanceEntry(
			repoB,
			shownSecond+guidanceCutWantLine(len(shownSecond), len(second))+"\n",
		) + detail(
		repoB,
		`"request":"req-1"`,
	)
	if len(body) > judgeGuidanceBytes {
		t.Fatal("individual cuts exceed aggregate bound")
	}
	got := wardenGuidancePrompt(t, f, w)
	if want := guidanceSection(body); !strings.HasSuffix(got, want) {
		t.Errorf("warden prompt does not end with each repository's cut section:\n%s\nwant suffix:\n%s", got, want)
	}
}

func TestWardenGuidance_LongRepositoryRecordedInLedger(t *testing.T) {
	t.Parallel()
	text := strings.Repeat("keep changes small\n", 150)
	repo := guidanceRepo(t, map[string]string{guidancePath: text}, true)
	resolved, err := filepath.EvalSymlinks(repo)
	if err != nil {
		t.Fatal(err)
	}
	f := newGuidanceCutFixture(t)
	running := []grants.BoardRun{{
		Grant: "g1", Epic: "epic-a", Ref: "cap-1", Repository: repo, RepositoryHost: "box",
		Kind: grants.KindCapture,
	}}
	waiting := []grants.BoardWait{{
		Request: "req-1", Epic: "epic-a", Ref: "cap-2", Repository: repo, RepositoryHost: "box",
		Kind: grants.KindCapture,
	}}
	for range 2 {
		w := newWardenGuidanceTest(t, f, repo, running, waiting)
		wardenGuidancePrompt(t, f, w)
	}

	items := guidanceCutItems(t, f.store, resolved)
	if len(items) != 1 {
		t.Fatalf("open ledger items of %s = %d, want one", resolved, len(items))
	}
	item := items[0]
	if item.Identity.File != guidancePath {
		t.Errorf("item names file %q, want %q", item.Identity.File, guidancePath)
	}
	blob := stepGitTestRun(t, repo, "rev-parse", "refs/remotes/origin/main:"+guidancePath)
	occurrences := guidanceCutOccurrences(t, f.store, item.ID)
	if len(occurrences) != 1 || occurrences[0].Source != "guidance:"+blob {
		t.Errorf("occurrences after two warden steps = %+v, want one from guidance:%s", occurrences, blob)
	}
}
