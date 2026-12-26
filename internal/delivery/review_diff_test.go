package delivery

import (
	"fmt"
	"net/url"
	"strings"
	"testing"
	"unicode/utf8"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func TestReviewDiffPages(t *testing.T) {
	y := &yard{t: t, repo: t.TempDir()}
	y.git("init", "-q")
	y.git("config", "user.name", "Example")
	y.git("config", "user.email", "author@example.test")
	const removed = ":(glob)*\t\n%\xff"
	before := strings.Repeat("🌍", 20000) + " end\n"
	y.write(removed, before)
	y.write("replace", "previous\n")
	y.write("file", "former file\n")
	y.git("add", "-A")
	y.git("commit", "-qm", "base")
	base := y.git("rev-parse", "HEAD")
	y.git("--literal-pathspecs", "rm", "-q", "--", removed, "file")
	y.write("file/child", "new child\n")
	y.write("replace", "current\n")
	var want strings.Builder
	fmt.Fprintf(&want, "D\t%s\n", (&url.URL{Path: removed}).EscapedPath())
	for n := range 240 {
		name := fmt.Sprintf("added/%s/%03d-%s", strings.Repeat("a", 140), n, strings.Repeat("b", 140))
		y.write(name, "other\n")
		fmt.Fprintf(&want, "A\t%s\n", name)
	}
	want.WriteString("D\tfile\nA\tfile/child\nM\treplace\n")
	y.git("add", "-A")
	y.git("commit", "-qm", "Candidate")
	head := y.git("rev-parse", "HEAD")
	y.write("replace", "uncommitted\n")
	y.write(".gitattributes", "replace -diff\n")

	s := sampleState()
	s.agreement().Repository = y.repo
	s.Candidates = []*v1.Candidate{{Submission: &v1.Submission{Id: "k", Base: base}, Revision: head, Generation: 1}}
	r := &v1.Review{Candidate: "k", Generation: 1, Stage: discovery}
	s.Reviews = []*v1.Review{r}
	s.task(r, conformanceScope, nil, nil)
	actor := r.Assignments[0]
	s.invocation(actor).State = running
	c := new(Controller)
	read := func(part, id string) string {
		t.Helper()
		var all strings.Builder
		req := &v1.InspectRequest{Part: part, Id: id}
		for {
			res, err := c.view(t.Context(), s, actor, req)
			if err != nil {
				t.Fatal(part, err)
			}
			page := res.Msg
			if part != "diff" && len(page.Diff) > 16<<10 || !utf8.ValidString(page.Diff) {
				t.Fatalf("invalid %s page of %d bytes", part, len(page.Diff))
			}
			all.WriteString(page.Diff)
			if page.Cursor == 0 {
				return all.String()
			}
			if page.Cursor <= req.Cursor || page.Diff == "" || part == "files" && !strings.HasSuffix(page.Diff, "\n") {
				t.Fatalf("bad %s continuation %d -> %d", part, req.Cursor, page.Cursor)
			}
			req.Cursor = page.Cursor
		}
	}
	if preview := read("diff", "k"); !strings.Contains(preview, "truncated") || strings.Contains(preview, "run git") {
		t.Fatal("expected a truncated preview without shell instructions")
	}
	files := read("files", "")
	if files != want.String() {
		t.Fatalf("changed paths differ, got %d bytes starting %.100q", len(files), files)
	}
	first, _, _ := strings.Cut(files, "\n")
	if diff := read("patch", strings.TrimPrefix(first, "D\t")); !strings.HasSuffix(diff, "\n-"+before) {
		t.Fatalf("deleted line lost or mixed with another file (%d bytes)", len(diff))
	}
	if diff := read("patch", "replace"); !strings.HasSuffix(diff, "\n-previous\n+current\n") {
		t.Fatal(diff)
	}
	if diff := read("patch", "file"); !strings.HasSuffix(diff, "\n-former file\n") {
		t.Fatal(diff)
	}
	for _, req := range []*v1.InspectRequest{
		{Part: "diff", Id: "foreign"}, {Part: "files", Cursor: -1}, {Part: "files", Id: "foreign"},
		{Part: "patch", Id: "../outside"}, {Part: "patch", Id: "added"}, {Part: "patch", Id: "missing"},
	} {
		if _, err := c.view(t.Context(), s, actor, req); err == nil {
			t.Errorf("accepted %v", req)
		}
	}
	r.Sealed = 1
	if _, err := c.view(t.Context(), s, actor, &v1.InspectRequest{Part: "files"}); err == nil {
		t.Fatal("read after Review closed")
	}
}
