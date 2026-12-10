package agents

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostexec/hostexectest"
)

// TestAgentFolderUnknownHostWalksTheFiles checks that a Files whose AgentFolder call fails with an error wrapping
// hostexec.ErrCallUnknown is resolved through its file calls, and that each name gives the result that walking the same tree
// through hostexec.Local gives: a defined name resolves, an undefined one is refused, and a tree whose plugin list cannot be
// parsed resolves a name the project defines and fails on one it does not. The call is asked once, before any file call.
func TestAgentFolderUnknownHostWalksTheFiles(t *testing.T) {
	t.Parallel()
	project := map[string]string{
		"home/proj/.git/HEAD":           gitHead,
		"home/proj/.claude/agents/t.md": agentMD("target"),
	}
	withPlugins := func(installed string) map[string]string {
		files := map[string]string{"home/.claude/plugins/installed_plugins.json": installed}
		for rel, content := range project {
			files[rel] = content
		}
		return files
	}
	cases := []struct {
		name      string
		files     map[string]string
		agent     string
		resolves  bool
		unparsing bool
	}{
		{name: "defined name", files: withPlugins(`{"version":2,"plugins":{}}`), agent: "target", resolves: true},
		{name: "undefined name", files: withPlugins(`{"version":2,"plugins":{}}`), agent: "nobody"},
		{
			name:     "defined name past an unparsable plugin list",
			files:    withPlugins("{not json"),
			agent:    "target",
			resolves: true,
		},
		{
			name:      "undefined name past an unparsable plugin list",
			files:     withPlugins("{not json"),
			agent:     "nobody",
			unparsing: true,
		},
	}
	unknown := fmt.Errorf("fleethost: agent folder: %w", hostexec.ErrCallUnknown)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, where := setUp(t, tc.files, place{dir: "home/proj", home: "home"})
			walked := Resolve(t.Context(), tc.agent, where)

			recorder := hostexectest.NewRecorder(scriptedHost{Local: hostexec.NewLocal(), err: unknown})
			where.Files = recorder
			got := Resolve(t.Context(), tc.agent, where)

			if errText(got) != errText(walked) {
				t.Errorf(
					"Resolve(%s) through the files = %q, want the walk's %q",
					tc.agent,
					errText(got),
					errText(walked),
				)
			}
			switch {
			case tc.resolves && got != nil:
				t.Errorf("Resolve(%s) = %v, want nil", tc.agent, got)
			case tc.unparsing && (got == nil || errors.Is(got, ErrUnresolved) || !strings.Contains(got.Error(), "installed_plugins.json")):
				t.Errorf("Resolve(%s) = %v, want the error naming the unparsable plugin list", tc.agent, got)
			case !tc.resolves && !tc.unparsing && !errors.Is(got, ErrUnresolved):
				t.Errorf("Resolve(%s) = %v, want an error wrapping ErrUnresolved", tc.agent, got)
			}
			calls := recorder.Calls()
			if len(calls) < 2 || calls[0].Op != "AgentFolder" || calls[1].Op == "AgentFolder" {
				t.Errorf("host calls = %+v, want the AgentFolder call and then file calls", calls)
			}
		})
	}
}

// TestAgentFolderUnknownHostOtherErrorGetsNoSecondRead checks that a Files whose AgentFolder call ends with its deadline, which is
// an error other than one wrapping hostexec.ErrCallUnknown, gets Resolve's error wrapping that deadline, and no file call after
// the failed call.
func TestAgentFolderUnknownHostOtherErrorGetsNoSecondRead(t *testing.T) {
	t.Parallel()
	deadline := fmt.Errorf("agent folder: %w", context.DeadlineExceeded)
	_, where := setUp(t, manyAgentsFiles(), place{dir: "home/proj", home: "home"})
	recorder := hostexectest.NewRecorder(scriptedHost{Local: hostexec.NewLocal(), err: deadline})
	where.Files = recorder

	err := Resolve(t.Context(), "target", where)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Resolve(target) = %v, want an error wrapping %v", err, context.DeadlineExceeded)
	}
	if errors.Is(err, hostexec.ErrCallUnknown) {
		t.Errorf("Resolve(target) = %v, want an error that does not wrap ErrCallUnknown", err)
	}
	if calls := recorder.Calls(); len(calls) != 1 || calls[0].Op != "AgentFolder" {
		t.Errorf("host calls = %+v, want the AgentFolder call alone", calls)
	}
}

// errText returns err's text, or "" when err is nil, so that two results compare as text.
func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
