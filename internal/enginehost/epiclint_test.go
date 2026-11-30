package enginehost

import (
	"errors"
	"slices"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// TestContractLintArgvRefusesElements asserts that an argv element holding white space outside a line after -c, or a
// quote the splitter cannot close, is refused under the field that names it. A clustered flag before the line does not
// exempt it, and the reason names the fix.
func TestContractLintArgvRefusesElements(t *testing.T) {
	t.Parallel()
	repo := stepGitTestRepo(t)
	runEpicRefusals(t, repo, []epicRefusal{
		{
			name: "capture element holds white space",
			mutate: func(req *epicCreate) {
				req.Contract.Requirements[0].Item.Capture = []string{"scripts/in-devenv", "go test -run X ./pkg/"}
			},
			want: "requirements[0].item.capture[1]: holds white space: split the element into argv elements, " +
				"or pass the line to a shell after -c",
		},
		{
			name: "capture element holds an unclosed quote after -c",
			mutate: func(req *epicCreate) {
				req.Contract.Requirements[0].Item.Capture = []string{"scripts/in-devenv", "-c", "echo 'open"}
			},
			want: "requirements[0].item.capture[2]: holds a quote the shell cannot close: split the element into " +
				"argv elements, or pass the line to a shell after -c",
		},
		{
			name: "gate argv element holds white space",
			mutate: func(req *epicCreate) {
				req.Contract.Gates[0].Argv = []string{"scripts/check", "go test ./pkg/"}
			},
			want: "gates[0].argv[1]: holds white space: split the element into argv elements, " +
				"or pass the line to a shell after -c",
		},
		{
			name: "white space after clustered -lc",
			mutate: func(req *epicCreate) {
				req.Contract.Requirements[0].Item.Capture = []string{
					"scripts/in-devenv", "-lc", "go test -run X ./pkg/",
				}
			},
			want: "requirements[0].item.capture[2]: holds white space after -lc, and only -c exempts it: " +
				"write the flags apart, as -l -c",
		},
	})
}

// TestContractLintArgvAcceptsLineAfterDashC asserts that a line right after -c passes, including one that holds an
// apostrophe inside double quotes.
func TestContractLintArgvAcceptsLineAfterDashC(t *testing.T) {
	t.Parallel()
	repo := stepGitTestRepo(t)
	for _, tc := range []struct {
		name    string
		capture []string
	}{
		{name: "plain line", capture: []string{"scripts/in-devenv", "-c", "go test -run X ./pkg/"}},
		{name: "apostrophe inside double quotes", capture: []string{"scripts/in-devenv", "-c", `echo "it's fine"`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := epicTestRequest(repo)
			req.Contract.Requirements[0].Item.Capture = tc.capture
			if err := checkEpic(
				t.Context(), hostexec.NewLocal(), req.Contract, req.Decisions, epicTestGetenv,
			); err != nil {
				t.Fatalf("checkEpic refused %q: %v", tc.capture, err)
			}
			t.Logf("checkEpic accepted capture %q", tc.capture)
		})
	}
}

// TestContractLintArgvSplitsShellWords asserts the splitter reads words the way a POSIX shell does, and refuses a quote
// it cannot close.
func TestContractLintArgvSplitsShellWords(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		line    string
		want    []string
		wantErr bool
	}{
		{name: "plain words", line: "go test -run X ./pkg/", want: []string{"go", "test", "-run", "X", "./pkg/"}},
		{name: "single quotes keep white space", line: "echo 'a b' c", want: []string{"echo", "a b", "c"}},
		{name: "single quotes keep a double quote", line: `echo 'say "hi"'`, want: []string{"echo", `say "hi"`}},
		{name: "double quotes keep an apostrophe", line: `echo "it's"`, want: []string{"echo", "it's"}},
		{
			name: "double quotes escape a quote and a backslash",
			line: `echo "a \"b\" \\c"`,
			want: []string{"echo", `a "b" \c`},
		},
		{name: "double quotes keep other backslashes", line: `echo "a\nb"`, want: []string{"echo", `a\nb`}},
		{name: "backslash outside quotes escapes white space", line: `echo a\ b`, want: []string{"echo", "a b"}},
		{name: "backslash outside quotes escapes an apostrophe", line: `echo it\'s`, want: []string{"echo", "it's"}},
		{name: "empty quotes make empty words", line: `a '' ""`, want: []string{"a", "", ""}},
		{name: "trailing backslash is kept", line: `echo open\`, want: []string{"echo", `open\`}},
		{name: "unclosed single quote", line: "echo 'open", wantErr: true},
		{name: "unclosed double quote", line: `echo "open`, wantErr: true},
		{name: "escaped quote does not close", line: `echo "a\"`, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := splitShellWords(tc.line)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("splitShellWords(%q) = %q, want an error", tc.line, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("splitShellWords(%q): %v", tc.line, err)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("splitShellWords(%q) = %q, want %q", tc.line, got, tc.want)
			}
		})
	}
}

// testXRepo returns a synthetic repository whose base declares TestX in pkg, the test a capture's go test -run X names.
func testXRepo(t *testing.T) string {
	t.Helper()
	repo := stepGitTestRepo(t)
	stepGitTestCommit(t, repo, map[string]string{
		"pkg/x_test.go": "package pkg\n\nimport \"testing\"\n\nfunc TestX(t *testing.T) {}\n",
	})
	return repo
}

// TestEpicCreateStoresCapturesAndReleaseStepsAsWritten asserts that CreateEpic stores, as written and with no lint, a
// capture whose go test has a -run pattern that matches a test at the base and a release step that names a fixed
// version. Whether either suits the epic is the contract's call, not a rule over its words.
func TestEpicCreateStoresCapturesAndReleaseStepsAsWritten(t *testing.T) {
	t.Parallel()
	st := epicTestStore(t)
	client := newEpicsClient(t, startEpicServer(t, st))
	req := fullEpicRequest(testXRepo(t), epicServiceID)
	capture := []string{"/usr/bin/env", "go", "test", "-run", "X", "./pkg/"}
	req.Contract.Requirements[0].Item.Capture = capture
	const step = "Tag v0.86.3 at the release candidate, then push it."
	req.Contract.ReleaseSteps = []*v1.EpicReleaseStep{{Step: step, Target: "origin", Undo: "Synthetic undo."}}

	acceptEpicContract(t, st, req.Contract)

	if _, err := client.CreateEpic(t.Context(), connect.NewRequest(req.request())); err != nil {
		t.Fatalf("CreateEpic: %v", err)
	}
	stored := getEpicOK(t, client).GetContract()
	if got := stored.GetRequirements()[0].GetItem().GetCapture(); !slices.Equal(got, capture) {
		t.Fatalf("stored capture = %q, want %q", got, capture)
	}
	if got := stored.GetReleaseSteps()[0].GetStep(); got != step {
		t.Fatalf("stored release step = %q, want %q", got, step)
	}
}

// TestEpicCreateReleaseContinueRefusesBadArgv asserts that CreateEpic still refuses a capture whose argv element holds
// white space outside a line after -c, and stores nothing.
func TestEpicCreateReleaseContinueRefusesBadArgv(t *testing.T) {
	t.Parallel()
	st := epicTestStore(t)
	client := newEpicsClient(t, startEpicServer(t, st))
	req := fullEpicRequest(stepGitTestRepo(t), epicServiceID)
	req.Contract.Requirements[0].Item.Capture = []string{"scripts/in-devenv", "go test -run X ./pkg/"}

	acceptEpicContract(t, st, req.Contract)

	_, err := client.CreateEpic(t.Context(), connect.NewRequest(req.request()))
	wantConnectError(t, err, connect.CodeInvalidArgument,
		"requirements[0].item.capture[1]: holds white space: split the element into argv elements, "+
			"or pass the line to a shell after -c")
	if _, err := st.Epic(t.Context(), epicServiceID); !errors.Is(err, store.ErrNoEpic) {
		t.Fatalf("store Epic after a refusal: %v, want store.ErrNoEpic", err)
	}
}
