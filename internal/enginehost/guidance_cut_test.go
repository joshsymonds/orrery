package enginehost

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// guidanceCutNow is the clock the cut tests' Steps read. It is fixed, so no test reads a real clock.
var guidanceCutNow = time.Date(2026, time.December, 11, 9, 0, 0, 0, time.UTC)

// newGuidanceCutFixture returns a guidance fixture whose Steps records long guidance in the store it runs over, at
// guidanceCutNow. It is closed at cleanup.
func newGuidanceCutFixture(t *testing.T) *guidanceFixture {
	t.Helper()
	s, _ := openStore(t)
	writer := NewWriter(WriterConfig{Applier: s})
	startRun(t, writer)
	judgeDir := haikuDir(t)
	logs := &guidanceLog{}
	sessions := &stepStartSessions{writer: writer}
	judge := haikuFake{stdout: stepReadoptMetLine}
	steps := NewSteps(StepsConfig{
		Sessions:     sessions,
		Store:        s,
		Writer:       writer,
		Worktrees:    t.TempDir(),
		Environ:      []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()},
		Logger:       slog.New(slog.NewTextHandler(logs, nil)),
		Haiku:        NewHaiku(HaikuConfig{Claude: haikuWriteFake(t, judgeDir, judge), Environ: haikuEnviron()}),
		GateStateDir: gateShortStateDir(t),
		Now:          func() time.Time { return guidanceCutNow },
		Upkeep:       s,
	})
	t.Cleanup(steps.Close)
	return &guidanceFixture{steps: steps, sessions: sessions, store: s, judgeDir: judgeDir, logs: logs}
}

// guidanceCutWant returns the prompt a judging step starts with when its guidance section ends with body.
func guidanceCutWant(body string) string {
	return guidancePrompt + "\n\n## Your owner's priorities\n" + guidanceLine + "\n\n" + body
}

// guidanceCutWantLine returns the engine line a cut section ends with, when shown of total bytes are given.
func guidanceCutWantLine(shown, total int) string {
	return fmt.Sprintf("cut, %d of %d bytes shown, the whole is .orrery/guidance.md on origin's default branch, "+
		"which you can read with git in your checkout", shown, total)
}

// guidanceCutStart starts a judging step of repo on f and returns the prompt its session is started with. The test
// fails if the start fails.
func guidanceCutStart(t *testing.T, f *guidanceFixture, repo string) string {
	t.Helper()
	id, err := f.steps.Start(t.Context(), guidanceStart(repo, "", "planner"))
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	return f.started(t, id).Prompt
}

// guidanceCutItems returns the open ledger items of repo. The test fails if the store cannot list them.
func guidanceCutItems(t *testing.T, s *store.Store, repo string) []store.FailureItem {
	t.Helper()
	items, err := s.FailureItems(t.Context(), store.FailureFilter{Repository: repo, Open: true})
	if err != nil {
		t.Fatalf("FailureItems of %s: %v", repo, err)
	}
	return items
}

// guidanceCutOccurrences returns the occurrences of the ledger item id. The test fails if the store cannot read them.
func guidanceCutOccurrences(t *testing.T, s *store.Store, id int64) []store.FailureOccurrence {
	t.Helper()
	_, occurrences, err := s.FailureItemOccurrences(t.Context(), id)
	if err != nil {
		t.Fatalf("FailureItemOccurrences of item %d: %v", id, err)
	}
	return occurrences
}

func TestGuidanceCut_ExactBoundGivenWhole(t *testing.T) {
	t.Parallel()
	text := strings.Repeat("a", guidanceBound-1) + "\n"
	if len(text) != guidanceBound {
		t.Fatalf("test file is %d bytes, want %d", len(text), guidanceBound)
	}
	repo := guidanceRepo(t, map[string]string{guidancePath: text}, true)
	resolved, err := filepath.EvalSymlinks(repo)
	if err != nil {
		t.Fatal(err)
	}
	f := newGuidanceCutFixture(t)

	guidanceStartAt(t, f, guidanceStart(repo, "", "planner"), guidanceCutWant(text))
	if items := guidanceCutItems(t, f.store, resolved); len(items) != 0 {
		t.Errorf("open ledger items = %d, want none for a file at the bound", len(items))
	}
}

func TestGuidanceCut_LongFileGivenToLastWholeLine(t *testing.T) {
	t.Parallel()
	crossing := strings.Repeat("b", 60) + "\n"
	cases := []struct {
		name string
		text string
		// shown is the prefix the section gives: the file's first bytes up to its last whole line within the bound.
		shown string
	}{
		{
			name:  "bound falls inside a line",
			text:  strings.Repeat("a", 1989) + "\n" + crossing + "more\n",
			shown: strings.Repeat("a", 1989) + "\n",
		},
		{
			name:  "bound falls at the end of a line",
			text:  strings.Repeat("a", 1999) + "\n" + "rest of the file\n",
			shown: strings.Repeat("a", 1999) + "\n",
		},
		{
			name:  "first line runs past the bound",
			text:  strings.Repeat("c", 2500) + "\n",
			shown: "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if len(tc.text) <= guidanceBound {
				t.Fatalf("test file is %d bytes, want more than %d", len(tc.text), guidanceBound)
			}
			repo := guidanceRepo(t, map[string]string{guidancePath: tc.text}, true)
			f := newGuidanceCutFixture(t)

			body := tc.shown + guidanceCutWantLine(len(tc.shown), len(tc.text)) + "\n"
			guidanceStartAt(t, f, guidanceStart(repo, "", "planner"), guidanceCutWant(body))
		})
	}
}

func TestGuidanceCut_LongFileRecordedOnceAcrossStepsAndVersions(t *testing.T) {
	t.Parallel()
	first := strings.Repeat("keep changes small\n", 150)
	second := strings.Repeat("review small changes\n", 130)
	repo := guidanceRepo(t, map[string]string{guidancePath: first}, true)
	resolved, err := filepath.EvalSymlinks(repo)
	if err != nil {
		t.Fatal(err)
	}
	f := newGuidanceCutFixture(t)

	// The first version is 2850 bytes; 105 of its 19-byte lines are shown, 1995 bytes.
	wantFirst := guidanceCutWant(
		strings.Repeat("keep changes small\n", 105) + guidanceCutWantLine(1995, len(first)) + "\n")
	for range 3 {
		if got := guidanceCutStart(t, f, repo); got != wantFirst {
			t.Fatalf("session prompt = %q, want %q", got, wantFirst)
		}
	}
	items := guidanceCutItems(t, f.store, resolved)
	if len(items) != 1 {
		t.Fatalf("open ledger items of %s = %d, want one", resolved, len(items))
	}
	item := items[0]
	if item.Identity.File != guidancePath || item.Identity.Kind != store.FailureKindOther {
		t.Errorf("item names file %q kind %q, want %q kind %q",
			item.Identity.File, item.Identity.Kind, guidancePath, store.FailureKindOther)
	}
	for _, want := range []string{"2850 bytes", "2000-byte bound"} {
		if !strings.Contains(item.Identity.Description, want) {
			t.Errorf("item description = %q, want it to name %q", item.Identity.Description, want)
		}
	}
	firstBlob := stepGitTestRun(t, repo, "rev-parse", "refs/remotes/origin/main:"+guidancePath)
	occurrences := guidanceCutOccurrences(t, f.store, item.ID)
	if len(occurrences) != 1 || occurrences[0].Source != "guidance:"+firstBlob {
		t.Fatalf("occurrences after three steps = %+v, want one from guidance:%s", occurrences, firstBlob)
	}

	guidanceMove(t, repo, guidanceCommit(t, repo, map[string]string{guidancePath: second}))
	wantSecond := guidanceCutWant(
		strings.Repeat("review small changes\n", 95) + guidanceCutWantLine(1995, len(second)) + "\n")
	if got := guidanceCutStart(t, f, repo); got != wantSecond {
		t.Fatalf("session prompt after the second version = %q, want %q", got, wantSecond)
	}
	if got := guidanceCutItems(t, f.store, resolved); len(got) != 1 || got[0].ID != item.ID {
		t.Fatalf("open ledger items after the second version = %d, want the same one item", len(got))
	}
	secondBlob := stepGitTestRun(t, repo, "rev-parse", "refs/remotes/origin/main:"+guidancePath)
	// Occurrences list oldest first, so the second version's comes last.
	occurrences = guidanceCutOccurrences(t, f.store, item.ID)
	if len(occurrences) != 2 || occurrences[0].Source != "guidance:"+firstBlob ||
		occurrences[1].Source != "guidance:"+secondBlob {
		t.Fatalf("occurrences after the second version = %+v, want guidance:%s then guidance:%s",
			occurrences, firstBlob, secondBlob)
	}
}

func TestGuidanceCut_NotTextGivenNoSectionAndRecordedOnce(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		text string
	}{
		{name: "NUL byte", text: "rules for the owner\x00 kept small\n"},
		{name: "invalid UTF-8", text: "rules for the owner \xff\xfe kept small\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			repo := guidanceRepo(t, map[string]string{guidancePath: tc.text}, true)
			resolved, err := filepath.EvalSymlinks(repo)
			if err != nil {
				t.Fatal(err)
			}
			f := newGuidanceCutFixture(t)

			for range 3 {
				guidanceStartAt(t, f, guidanceStart(repo, "", "planner"), guidancePrompt)
			}
			items := guidanceCutItems(t, f.store, resolved)
			if len(items) != 1 {
				t.Fatalf("open ledger items = %d, want one", len(items))
			}
			if !strings.Contains(items[0].Identity.Description, "not text") {
				t.Errorf("item description = %q, want it to say the file is not text", items[0].Identity.Description)
			}
			if occurrences := guidanceCutOccurrences(t, f.store, items[0].ID); len(occurrences) != 1 {
				t.Errorf("occurrences after three steps = %d, want one", len(occurrences))
			}
		})
	}
}
