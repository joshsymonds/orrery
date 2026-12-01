package releasestep

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

// TestProblemAcceptsEachKindAndAgentStep: an agent step with no parameters and each kind with exactly its own
// parameters are well formed.
func TestProblemAcceptsEachKindAndAgentStep(t *testing.T) {
	t.Parallel()
	cases := map[string]Params{
		"":           {},
		KindPushMain: {Branch: "main"},
		KindTag:      {Prefix: "v"},
		KindCommand:  commandParams(),
	}
	for kind, params := range cases {
		if field, reason := Problem(kind, params); field != "" || reason != "" {
			t.Errorf("Problem(%q, %+v) = %q, %q, want none", kind, params, field, reason)
		}
	}
}

// TestProblemRefusesEachMalformedStep: each refusal names the first refused parameter and why.
func TestProblemRefusesEachMalformedStep(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, kind string
		params     Params
		field      string
		reason     string
	}{
		{"unknown kind", "deploy", Params{}, "kind", `unknown kind "deploy"`},
		{"agent step with a parameter", "", Params{Prefix: "v"}, ParamPrefix, reasonNoKind},
		{"missing branch", KindPushMain, Params{}, ParamBranch, "missing: a push-main step needs it"},
		{"blank branch is missing", KindPushMain, Params{Branch: "  "}, ParamBranch, "missing"},
		{"parameter of another kind", KindTag, Params{Prefix: "v", Branch: "main"}, ParamBranch,
			"not a parameter of a tag step"},
		{"glob in prefix", KindTag, Params{Prefix: "v*"}, ParamPrefix, reasonPrefix},
		{"run on a push", KindPushMain, Params{Branch: "main", Run: []string{"update"}}, ParamRun,
			"not a parameter of a push-main step"},
		{"check on a tag", KindTag, Params{Prefix: "v", Check: []string{"check-it"}}, ParamCheck,
			"not a parameter of a tag step"},
	}
	for _, c := range cases {
		field, reason := Problem(c.kind, c.params)
		if field != c.field || !strings.Contains(reason, c.reason) {
			t.Errorf("%s: Problem = %q, %q, want field %q with a reason holding %q", c.name, field, reason, c.field,
				c.reason)
		}
	}
}

// TestArgvNamesEachKindsFlags: Argv builds `release-step <kind> -candidate <sha>` and then the kind's flags, with a
// command step's check as repeated -check flags and its run argv after `--`. Its program is hostexec.Orrery, which the
// host the step runs on resolves to its own orrery binary, so no path of the controller's reaches another host.
func TestArgvNamesEachKindsFlags(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		params Params
		want   []string
	}{
		KindPushMain: {Params{Branch: "main"}, []string{"-branch", "main"}},
		KindTag:      {Params{Prefix: "v"}, []string{"-prefix", "v", "-title", "the change"}},
		KindCommand: {commandParams(), []string{"-check=check-it", "-check={candidate}", "--", "fix-it",
			"{candidate}"}},
	}
	for kind, c := range cases {
		got := Argv(kind, c.params, "abc123", "the change")
		want := append([]string{hostexec.Orrery, Command, kind, "-candidate", "abc123"}, c.want...)
		if !slices.Equal(got, want) {
			t.Errorf("Argv(%s) = %q, want %q", kind, got, want)
		}
	}
}

// TestParseArgsReadsWhatArgvWrites: the command reads back the kind, candidate, title and parameters of every argv
// Argv builds.
func TestParseArgsReadsWhatArgvWrites(t *testing.T) {
	t.Parallel()
	cases := map[string]Params{
		KindPushMain: {Branch: "main"},
		KindTag:      {Prefix: "v"},
		KindCommand:  commandParams(),
	}
	for kind, params := range cases {
		inv, err := parseArgs(Argv(kind, params, "abc123", "a title")[2:])
		if err != nil {
			t.Errorf("%s: parseArgs: %v", kind, err)
			continue
		}
		wantTitle := ""
		if kind == KindTag {
			wantTitle = "a title"
		}
		if inv.kind != kind || inv.candidate != "abc123" || inv.title != wantTitle ||
			inv.params.Branch != params.Branch || inv.params.Prefix != params.Prefix ||
			!slices.Equal(inv.params.Run, params.Run) || !slices.Equal(inv.params.Check, params.Check) {
			t.Errorf("%s: parseArgs = %+v, want kind %s, candidate abc123, title %q and %+v", kind, inv, kind,
				wantTitle, params)
		}
	}
}

// TestMainRefusesMalformedCommandLineWithUsageStatus: a command line with no kind, an unknown kind, no candidate, a
// missing or foreign flag, a parameter of the wrong form or a stray argument exits 2 and runs nothing.
func TestMainRefusesMalformedCommandLineWithUsageStatus(t *testing.T) {
	t.Parallel()
	cases := [][]string{
		{},
		{"deploy", "-candidate", "abc"},
		{"pin-flake", "-candidate", "abc", "-branch", "main"},
		{KindPushMain, "-branch", "main"},
		{KindPushMain, "-candidate", "abc"},
		{KindPushMain, "-candidate", "abc", "-branch", "main", "-prefix", "v"},
		{KindTag, "-candidate", "abc", "-prefix", "v*"},
		{KindPushMain, "-candidate", "abc", "-branch", "main", "extra"},
		{KindCommand, "-candidate", "abc", "-branch", "main", "--", "fix-it"},
		{KindCommand, "-candidate", "abc", "-check=check-it"},
	}
	for _, args := range cases {
		if _, err := parseArgs(args); !errors.Is(err, errUsage) {
			t.Errorf("parseArgs(%q) = %v, want a usage error", args, err)
		}
	}
	w := newWorld(t)
	res := w.run(KindPushMain, "-candidate", w.base)
	wantCode(t, res, exitUsage)
	wantOut(t, "stderr", res.stderr, "branch: missing", usageLine)
	if res.stdout != "" || len(w.machine.calls) != 0 {
		t.Errorf("a refused command line printed %q and ran %v", res.stdout, w.machine.calls)
	}
}

// TestParseTagListingReadsPeeledVersionTagsNewestFirst: an annotated tag's commit is its peeled line's, a lightweight
// tag's is its own line's, a tag that is not prefix then three plain numbers is left out, and versions order
// numerically.
func TestParseTagListingReadsPeeledVersionTagsNewestFirst(t *testing.T) {
	t.Parallel()
	listing := strings.Join([]string{
		"aaaa\trefs/tags/v0.9.0",
		"bbbb\trefs/tags/v0.10.0",
		"cccc\trefs/tags/v0.10.0^{}",
		"dddd\trefs/tags/v0.10.1-rc1",
		"eeee\trefs/tags/v01.0.0",
		"ffff\trefs/tags/vx.1.2",
		"1111\trefs/tags/v0.2.0^{}",
		"2222\trefs/tags/v0.2.0",
		"3333\trefs/heads/v9.9.9",
	}, "\n")
	got := parseTagListing("v", listing)
	want := []versionTag{
		{name: "v0.10.0", version: version{0, 10, 0}, commit: "cccc"},
		{name: "v0.9.0", version: version{0, 9, 0}, commit: "aaaa"},
		{name: "v0.2.0", version: version{0, 2, 0}, commit: "1111"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("parseTagListing = %+v, want %+v", got, want)
	}
}

// TestOnControllerNamesTheKindsThatDoTheControllersWork: the kinds that push the candidate do not do the controller's
// work, even with the parameters of a command step on the controller, since until it is pushed the candidate lies only
// in the epic's host's repository. A command step's place is tested with the command step's own parameters.
func TestOnControllerNamesTheKindsThatDoTheControllersWork(t *testing.T) {
	t.Parallel()
	controller := Params{On: OnControllerValue}
	for _, kind := range []string{KindPushMain, KindTag} {
		if OnController(kind, controller) {
			t.Errorf("OnController(%q, on the controller) = true, want false: the kind pushes the candidate", kind)
		}
	}
}
