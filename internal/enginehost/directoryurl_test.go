package enginehost

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/donejudge"
)

// haikuDoneSuccessLine is a success result line whose structured output is a done judge's verdict.
const haikuDoneSuccessLine = `{"type":"result","subtype":"success","is_error":false,` +
	`"structured_output":{"needed":false,"why":"finished"}}`

// TestGatewayDirectoryOwnCallsDoneJudgeNamesDirectory checks that a done-judge call about a pane in /home/ada/Work/acme
// runs claude against the base URL that names that directory, both as its process env and in its --settings env, with
// the model of the base URL's context. A directory whose path holds a ctx segment still gets the model of the base URL's
// context, and a remote base URL is left as it is.
func TestGatewayDirectoryOwnCallsDoneJudgeNamesDirectory(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		base    string
		dir     string
		wantURL string
	}{
		{
			name:    "loopback base URL",
			base:    "http://127.0.0.1:4110/ctx/work",
			dir:     "/home/ada/Work/acme",
			wantURL: "http://127.0.0.1:4110/dir/%2Fhome%2Fada%2FWork%2Facme/ctx/work",
		},
		{
			name:    "directory with a ctx segment",
			base:    "http://127.0.0.1:4110/ctx/work",
			dir:     "/home/ada/ctx/acme",
			wantURL: "http://127.0.0.1:4110/dir/%2Fhome%2Fada%2Fctx%2Facme/ctx/work",
		},
		{
			name:    "remote base URL",
			base:    "https://proxy.example.com/ctx/work",
			dir:     "/home/ada/Work/acme",
			wantURL: "https://proxy.example.com/ctx/work",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := haikuDir(t)
			claude := haikuWriteFake(t, dir, haikuFake{stdout: haikuDoneSuccessLine})
			h := NewHaiku(HaikuConfig{Claude: claude, Environ: haikuEnviron()})
			judge := donejudge.New(h, map[string]string{"work": "example-work-model"})
			env := map[string]string{"ANTHROPIC_BASE_URL": tc.base, "CTX_EXAMPLE": "example"}

			verdict, err := judge.DoneIn(context.Background(), tc.dir, tc.base, env, "example final message")
			if err != nil {
				t.Fatalf("DoneIn: %v", err)
			}
			if verdict.Needed {
				t.Fatalf("Needed = true; want false")
			}

			wantBase := []string{"ANTHROPIC_BASE_URL=" + tc.wantURL}
			if got := haikuBaseURLEntries(t, dir); !slices.Equal(got, wantBase) {
				t.Fatalf("ANTHROPIC_BASE_URL entries = %q, want %q", got, wantBase)
			}
			argv := haikuReadFile(t, dir, "argv")
			if !strings.Contains(argv, "--model\nexample-work-model\n") {
				t.Fatalf("argv = %q, want the model of the base URL's context", argv)
			}
			if want := `"ANTHROPIC_BASE_URL":"` + tc.wantURL + `"`; !strings.Contains(argv, want) {
				t.Fatalf("argv = %q, want its --settings env to name %s", argv, want)
			}
		})
	}
}
