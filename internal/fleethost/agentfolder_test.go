package fleethost_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/agents"
	"github.com/joshsymonds/orrery/internal/fleethost"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/node"
)

// agentFolderKind and fileKind are the kinds node.KindName gives the agent_folder and file Works.
const (
	agentFolderKind = "agent_folder"
	fileKind        = "file"
)

// agentFolderKeeper is the Keeper of a host whose answer to each agent_folder Work is reply. Each other Work is carried out on
// this machine as localKeeper carries it out. It records the kind of each Work it is asked, in order.
type agentFolderKeeper struct {
	*localKeeper
	// reply answers each agent_folder Work.
	reply func(ctx context.Context, work *fleetv1.Work) (*fleetv1.Result, error)
	// mu guards kinds, the kind of each Work asked.
	mu    sync.Mutex
	kinds []string
}

// CallHost records the kind of work, then answers an agent_folder Work with reply and any other Work as localKeeper does.
func (k *agentFolderKeeper) CallHost(ctx context.Context, host string, work *fleetv1.Work) (*fleetv1.Result, error) {
	k.mu.Lock()
	k.kinds = append(k.kinds, node.KindName(work))
	k.mu.Unlock()
	if work.GetAgentFolder() != nil {
		return k.reply(ctx, work)
	}
	return k.localKeeper.CallHost(ctx, host, work)
}

// askedKinds returns the kind of each Work the keeper was asked, in order.
func (k *agentFolderKeeper) askedKinds() []string {
	k.mu.Lock()
	defer k.mu.Unlock()
	return slices.Clone(k.kinds)
}

// agentFolderHost returns the Host of a fake host that answers each agent_folder Work with reply, and the keeper it runs on.
func agentFolderHost(
	reply func(ctx context.Context, work *fleetv1.Work) (*fleetv1.Result, error),
) (*fleethost.Host, *agentFolderKeeper) {
	keeper := &agentFolderKeeper{localKeeper: &localKeeper{local: hostexec.NewLocal()}, reply: reply}
	return newHost(keeper), keeper
}

// answerWith returns a reply that answers each agent_folder Work with res.
func answerWith(res *fleetv1.Result) func(context.Context, *fleetv1.Work) (*fleetv1.Result, error) {
	return func(context.Context, *fleetv1.Work) (*fleetv1.Result, error) {
		return res, nil
	}
}

// askedClock is a clock that counts each After it is asked for, and whose channels never fire.
type askedClock struct {
	mu    sync.Mutex
	asked int
}

// After counts the call and returns a channel that never fires.
func (c *askedClock) After(time.Duration) <-chan time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.asked++
	return make(chan time.Time)
}

// count returns how many After calls the clock was asked.
func (c *askedClock) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.asked
}

// writeFolderTree writes each file of files under a new temp directory, and returns the directory with its symlinks resolved.
func writeFolderTree(t *testing.T, files map[string]string) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("resolve temp dir: %v", err)
	}
	for rel, content := range files {
		path := filepath.Join(root, rel)
		if err = os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("mkdir for %s: %v", rel, err)
		}
		if err = os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}
	return root
}

// folderTree is the tree of the agent folder tests: a project whose work tree is home/proj, which defines the agent target
// under its .claude/agents, and whose user config lists its plugins in installed. A name the project does not define is checked
// in that plugin list, so installed decides whether such a name can be resolved.
func folderTree(installed string) map[string]string {
	return map[string]string{
		"home/proj/.git/HEAD":                         "ref: refs/heads/main\n",
		"home/proj/.claude/agents/target.md":          "---\nname: target\ndescription: Reviews code\n---\n",
		"home/.claude/plugins/installed_plugins.json": installed,
	}
}

// errText returns err's text, or "" when err is nil, so that two results compare as text.
func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// TestAgentFolderUnknownHostWalksTheFiles checks that a host whose build does not know agent_folder, and answers it UNKNOWN or
// UNIMPLEMENTED, is resolved through the file calls of agents.Resolve: a defined name resolves, an undefined one is refused, and
// each gives the result that walking the same tree through hostexec.Local gives, including a tree whose plugin list cannot be
// parsed. The call is asked once, before any file Work.
func TestAgentFolderUnknownHostWalksTheFiles(t *testing.T) {
	t.Parallel()
	const valid = `{"version":2,"plugins":{}}`
	const malformed = "{not json"
	cases := []struct {
		name      string
		installed string
		agent     string
		resolves  bool
		// unresolved is whether the name is refused as undefined; otherwise a refused name fails on the plugin list it cannot read.
		unresolved bool
	}{
		{name: "defined name", installed: valid, agent: "target", resolves: true},
		{name: "undefined name", installed: valid, agent: "nobody", unresolved: true},
		{name: "defined name past an unparsable plugin list", installed: malformed, agent: "target", resolves: true},
		{name: "undefined name past an unparsable plugin list", installed: malformed, agent: "nobody"},
	}
	for _, code := range []fleetv1.ResultCode{fleetv1.ResultCode_RESULT_CODE_UNKNOWN, fleetv1.ResultCode_RESULT_CODE_UNIMPLEMENTED} {
		for _, tc := range cases {
			t.Run(fmt.Sprintf("%s %s", code, tc.name), func(t *testing.T) {
				t.Parallel()
				root := writeFolderTree(t, folderTree(tc.installed))
				where := agents.Where{
					Dir:   filepath.Join(root, "home", "proj"),
					Home:  filepath.Join(root, "home"),
					Files: hostexec.NewLocal(),
				}
				walked := agents.Resolve(t.Context(), tc.agent, where)

				host, keeper := agentFolderHost(answerWith(&fleetv1.Result{ResultCode: code, Detail: "an older build"}))
				where.Files = host.Exec()
				got := agents.Resolve(t.Context(), tc.agent, where)

				if errText(got) != errText(walked) {
					t.Errorf(
						"Resolve(%s) through the host = %q, want the walk's %q",
						tc.agent, errText(got), errText(walked),
					)
				}
				switch {
				case tc.resolves && got != nil:
					t.Errorf("Resolve(%s) through the host = %v, want nil", tc.agent, got)
				case tc.unresolved && !errors.Is(got, agents.ErrUnresolved):
					t.Errorf("Resolve(%s) through the host = %v, want an error wrapping ErrUnresolved", tc.agent, got)
				case !tc.resolves && !tc.unresolved && (got == nil || !strings.Contains(got.Error(), "installed_plugins.json")):
					t.Errorf(
						"Resolve(%s) through the host = %v, want the error naming the unparsable plugin list",
						tc.agent,
						got,
					)
				}
				kinds := keeper.askedKinds()
				if len(kinds) < 2 || kinds[0] != agentFolderKind || !slices.Contains(kinds[1:], fileKind) {
					t.Errorf("Works asked = %q, want the agent_folder Work and then file Works", kinds)
				}
			})
		}
	}
}

// TestAgentFolderUnknownHostOtherFailureIsReturned checks that a failure of the agent_folder call other than an unknown call is
// returned as its own error, which does not wrap hostexec.ErrCallUnknown, and that Resolve makes no file Work after the call.
func TestAgentFolderUnknownHostOtherFailureIsReturned(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		// canceled is whether Resolve's ctx has ended before the call.
		canceled bool
		reply    func(ctx context.Context, work *fleetv1.Work) (*fleetv1.Result, error)
		detail   string
		cause    error
	}{
		{
			name: "refused",
			reply: answerWith(
				&fleetv1.Result{ResultCode: fleetv1.ResultCode_RESULT_CODE_REFUSED, Detail: "refused by the host"},
			),
			detail: "refused by the host",
		},
		{
			name: "failed",
			reply: answerWith(
				&fleetv1.Result{ResultCode: fleetv1.ResultCode_RESULT_CODE_FAILED, Detail: "failed on the host"},
			),
			detail: "failed on the host",
		},
		{
			name:     "call ends with its context",
			canceled: true,
			reply: func(ctx context.Context, _ *fleetv1.Work) (*fleetv1.Result, error) {
				return nil, ctx.Err()
			},
			cause: context.Canceled,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := writeFolderTree(t, folderTree(`{"version":2,"plugins":{}}`))
			host, keeper := agentFolderHost(tc.reply)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.canceled {
				cancel()
			}
			err := agents.Resolve(ctx, "target", agents.Where{
				Dir:   filepath.Join(root, "home", "proj"),
				Home:  filepath.Join(root, "home"),
				Files: host.Exec(),
			})
			if err == nil {
				t.Fatalf("Resolve(target) = nil, want the call's failure")
			}
			if errors.Is(err, hostexec.ErrCallUnknown) {
				t.Errorf("Resolve(target) = %v, want a failure that does not wrap ErrCallUnknown", err)
			}
			if tc.detail != "" && !strings.Contains(err.Error(), tc.detail) {
				t.Errorf("Resolve(target) = %v, want the error to carry %q", err, tc.detail)
			}
			if tc.cause != nil && !errors.Is(err, tc.cause) {
				t.Errorf("Resolve(target) = %v, want the error to wrap %v", err, tc.cause)
			}
			if kinds := keeper.askedKinds(); !slices.Equal(kinds, []string{agentFolderKind}) {
				t.Errorf("Works asked = %q, want the agent_folder Work alone", kinds)
			}
		})
	}
}

// TestAgentFolderUnknownHostOkAnswerIsReturned checks that an ok agent_folder Result gives its answer as the call's answer: a
// name that resolves is found with the one Work and no file Work, and the Work carries the call's fields with no time limit set.
func TestAgentFolderUnknownHostOkAnswerIsReturned(t *testing.T) {
	t.Parallel()
	var sent *fleetv1.AgentFolder
	clock := &askedClock{}
	keeper := &agentFolderKeeper{localKeeper: &localKeeper{local: hostexec.NewLocal()}}
	keeper.reply = func(_ context.Context, work *fleetv1.Work) (*fleetv1.Result, error) {
		sent = work.GetAgentFolder()
		return &fleetv1.Result{Ok: true, Answer: &fleetv1.Result_AgentFolder{
			AgentFolder: &fleetv1.AgentFolderAnswer{Resolves: true},
		}}, nil
	}
	host := fleethost.New(fleethost.Config{Name: "h1", Keeper: keeper, Clock: clock})
	call := hostexec.AgentFolderCall{Name: "target", Dir: "/w/proj", Home: "/h", ConfigDir: "/c", Managed: "/m"}

	answer, err := host.Exec().AgentFolder(t.Context(), call)
	if err != nil || !answer.Resolves {
		t.Fatalf("AgentFolder(target) = %+v, %v; want a resolved answer", answer, err)
	}
	want := &fleetv1.AgentFolder{Name: "target", Dir: "/w/proj", Home: "/h", ConfigDir: "/c", Managed: "/m"}
	if !proto.Equal(sent, want) {
		t.Errorf("agent_folder Work = %v, want %v", sent, want)
	}
	if n := clock.count(); n != 0 {
		t.Errorf("AgentFolder asked the clock for %d time limits, want none", n)
	}

	resolved := writeFolderTree(t, folderTree(`{"version":2,"plugins":{}}`))
	keeper.reply = answerWith(&fleetv1.Result{Ok: true, Answer: &fleetv1.Result_AgentFolder{
		AgentFolder: &fleetv1.AgentFolderAnswer{Resolves: true},
	}})
	err = agents.Resolve(t.Context(), "target", agents.Where{
		Dir: filepath.Join(resolved, "home", "proj"), Home: filepath.Join(resolved, "home"), Files: host.Exec(),
	})
	if err != nil {
		t.Errorf("Resolve(target) = %v, want nil", err)
	}
	if kinds := keeper.askedKinds(); !slices.Equal(kinds, []string{agentFolderKind, agentFolderKind}) {
		t.Errorf("Works asked = %q, want one agent_folder Work per call and no file Work", kinds)
	}
}
