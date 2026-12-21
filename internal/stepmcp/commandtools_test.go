package stepmcp

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
)

type commandPeer struct {
	enginev1connect.CommandsClient
	related string
	starts  chan *v1.RunCommandRequest
	reads   chan *v1.ReadCommandRequest
}

func (f *commandPeer) StartCommand(
	_ context.Context,
	req *connect.Request[v1.StartCommandRequest],
) (*connect.Response[v1.StartCommandResponse], error) {
	f.related = req.Header().Get(protocol.HeaderCommandRelated)
	f.starts <- req.Msg.GetRun()
	return connect.NewResponse(&v1.StartCommandResponse{Id: "c7"}), nil
}

func (f *commandPeer) ReadCommand(
	_ context.Context,
	req *connect.Request[v1.ReadCommandRequest],
) (*connect.Response[v1.ReadCommandResponse], error) {
	f.reads <- req.Msg
	var code int32
	return connect.NewResponse(
		&v1.ReadCommandResponse{Id: req.Msg.GetId(), State: "exited", Exit: &code, Stdout: "output"},
	), nil
}

func TestCommandCorrection(t *testing.T) {
	for _, text := range []string{serverInstructions, stepInstructions} {
		if !strings.Contains(text, "correct the input") || !strings.Contains(text, "nothing started") {
			t.Error("missing pre-launch correction guidance")
		}
	}
}

func TestCommandTools(t *testing.T) {
	t.Parallel()
	f := &commandPeer{starts: make(chan *v1.RunCommandRequest, 2), reads: make(chan *v1.ReadCommandRequest, 3)}
	p := stepPeerWith(t, WithCommands(f))
	result := p.tool("command_start", `{"dir":"/src","argv":["make","a b"],"limit":60,"cores":0}`)
	if strings.Contains(result.text, "Do not resubmit.") || result.isError ||
		!strings.Contains(result.text, "command_end") ||
		len(f.starts) != 1 {
		t.Fatal(result)
	}
	run := <-f.starts
	if run.GetDir() != "/src" || run.GetLimit() != 60 || run.GetArgv()[1] != "a b" ||
		run.GetEstimate().CpuCores == nil ||
		run.GetEstimate().RamBytes != nil {
		t.Fatal(run)
	}
	wait := p.tool("command_wait", `{"id":"c7"}`)
	if wait.isError || strings.Contains(wait.text, "stdout") || len(f.reads) != 1 || !(<-f.reads).GetWait() {
		t.Fatal(wait)
	}
	out := p.tool("command_result", `{"id":"c7","offset":0}`)
	if out.isError || !strings.Contains(out.text, "output") || len(f.reads) != 1 {
		t.Fatal(out)
	}
	if r := <-f.reads; r.GetWait() || r.GetId() != "c7" || r.Offset == nil || len(f.starts) != 0 {
		t.Fatal(r)
	}
}

func TestCommandRelated(t *testing.T) {
	f := &commandPeer{starts: make(chan *v1.RunCommandRequest, 2)}
	p := stepPeerWith(t, WithCommands(f))
	result := p.tool(
		"command_start",
		`{"dir":"/src","argv":["make","a b"],"limit":60,"cores":2,"memory":4096,"related":[["make","test"],["make","a b"]]}`,
	)
	if result.isError || len(f.starts) != 1 {
		t.Fatalf("only the requested command should start, got %+v", result)
	}
	plan, err := protocol.DecodeRelated(f.related)
	if err != nil || !reflect.DeepEqual(plan, [][]string{{"make", "test"}, {"make", "a b"}}) {
		t.Fatalf("wrong declaration: %v", err)
	}
	for _, raw := range []string{`[["cmd","--token","secret-value"]]`, `[["` + strings.Repeat("x", protocol.WardenPromptBytes) + `"]]`, `[[]]`} {
		bad := p.tool("command_start", `{"dir":"/src","argv":["make"],"limit":60,"related":`+raw+`}`)
		if !bad.isError || strings.Contains(bad.text, "secret-value") || len(f.starts) != 1 {
			t.Fatal("invalid plan sent")
		}
	}
}
