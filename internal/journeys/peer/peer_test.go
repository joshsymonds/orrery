package peer

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/engine/codex"
	"github.com/joshsymonds/orrery/internal/engine/session"
)

const (
	fixturePrompt = "fixture prompt PRIVATE-7f3a"
	fixtureAnswer = "fixture answer"
)

// recorder is the backend side of the turn callback: it answers every turn with reply and err, and keeps each
// request the peer actually made.
type recorder struct {
	mu    sync.Mutex
	reply Reply
	err   error
	seen  []Request
}

func (r *recorder) turn(_ context.Context, req Request) (Reply, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	req.Args = slices.Clone(req.Args)
	r.seen = append(r.seen, req)
	return r.reply, r.err
}

func (r *recorder) requests() []Request {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.seen)
}

// peerProcess runs the peer in this process behind the stdin and stdout pipes a holder gives its child, so the
// production drivers talk to it as they talk to a real harness. Stop closes stdin, as a holder does.
type peerProcess struct {
	stdin  *io.PipeWriter
	stdout *io.PipeReader
	done   chan struct{}
	err    error
}

func startPeer(
	t *testing.T,
	harness string,
	args []string,
	turn func(context.Context, Request) (Reply, error),
) *peerProcess {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	p := &peerProcess{stdin: inW, stdout: outR, done: make(chan struct{})}
	ctx := t.Context()
	go func() {
		defer close(p.done)
		p.err = run(ctx, harness, args, noEnv, inR, outW, turn)
		outW.Close()
		inR.Close()
	}()
	t.Cleanup(func() {
		inW.Close()
		outR.Close()
		<-p.done
	})
	return p
}

func (p *peerProcess) Stdin() io.WriteCloser { return p.stdin }
func (p *peerProcess) Stdout() io.ReadCloser { return p.stdout }
func (p *peerProcess) Stderr() string        { return "" }
func (p *peerProcess) Stop() error           { return p.stdin.Close() }
func (p *peerProcess) Wait() error           { <-p.done; return p.err }

// conversation is one harness opened through its production driver.
type conversation struct {
	process *peerProcess
	lines   <-chan session.Line
	prompt  func(id, text string) error
}

func openClaude(t *testing.T, cfg session.Config, turn func(context.Context, Request) (Reply, error)) conversation {
	t.Helper()
	p := startPeer(t, "claude", claudeArgs(t, cfg), turn)
	s, err := session.New(p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Stop() })
	return conversation{process: p, lines: s.Lines(), prompt: s.Prompt}
}

func openCodex(
	t *testing.T,
	cfg codex.Config,
	args []string,
	turn func(context.Context, Request) (Reply, error),
) conversation {
	t.Helper()
	p := startPeer(t, "codex", args, turn)
	d, err := codex.New(t.Context(), p, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Stop() })
	return conversation{process: p, lines: d.Lines(), prompt: func(id, text string) error {
		d.ExpectPrompt(id)
		return d.Prompt(id, text)
	}}
}

// claudeArgs returns the argument vector production gives the claude binary: what follows its path in the
// login shell's exec form.
func claudeArgs(t *testing.T, cfg session.Config) []string {
	t.Helper()
	command, err := session.Command(cfg)
	if err != nil {
		t.Fatal(err)
	}
	at := slices.Index(command.Args, cfg.Claude)
	if at < 0 {
		t.Fatalf("claude path missing from %q", command.Args)
	}
	return command.Args[at+1:]
}

func claudeConfig(t *testing.T) session.Config {
	t.Helper()
	return session.Config{
		Shell:          "/bin/sh",
		Claude:         "/bin/claude",
		Dir:            t.TempDir(),
		PermissionMode: "default",
		Name:           "journey-claude",
		Model:          "fixture-claude",
	}
}

// codexLaunch is the leading argv production gives the Codex app-server.
func codexLaunch() []string {
	return []string{"app-server", "--stdio", "-c", "agents.enabled=false", "-c", `sandbox_mode="read-only"`}
}

// turnEvents reads lines until a turn ends and returns every event read, the turn end included. A line the
// production translator could not read fails the test, as does an exit before the turn ends.
func turnEvents(t *testing.T, lines <-chan session.Line) []session.Event {
	t.Helper()
	var events []session.Event
	for line := range lines {
		for _, event := range line.Events {
			events = append(events, event)
			switch got := event.(type) {
			case session.Unknown:
				t.Fatalf("production driver could not read a peer frame: %v", got.Err)
			case session.Exited:
				t.Fatalf("peer exited before its turn ended: exit %v, stream %v", got.ExitErr, got.StreamErr)
			case session.TurnEnded:
				return events
			}
		}
	}
	t.Fatal("lines closed before the turn ended")
	return nil
}

// awaitCleanExit closes the peer's stdin, as a holder's shutdown does, and requires the peer to end without an
// error and the driver to report a clean exit with no unread frame before it.
func awaitCleanExit(t *testing.T, c conversation) {
	t.Helper()
	if err := c.process.stdin.Close(); err != nil {
		t.Fatal(err)
	}
	for line := range c.lines {
		for _, event := range line.Events {
			switch got := event.(type) {
			case session.Unknown:
				t.Fatalf("production driver could not read a peer frame: %v", got.Err)
			case session.Exited:
				if got.ExitErr != nil {
					t.Fatalf("peer exit: %v", got.ExitErr)
				}
				return
			}
		}
	}
	t.Fatal("lines closed without an exit")
}

func only[T session.Event](t *testing.T, events []session.Event) T {
	t.Helper()
	var found []T
	for _, event := range events {
		if got, ok := event.(T); ok {
			found = append(found, got)
		}
	}
	if len(found) != 1 {
		var zero T
		t.Fatalf("want one %T, got %d in %#v", zero, len(found), events)
	}
	return found[0]
}

func lifecycleOf(events []session.Event, id string) []session.LifecycleState {
	var states []session.LifecycleState
	for _, event := range events {
		if got, ok := event.(session.Lifecycle); ok && got.CommandUUID == id {
			states = append(states, got.State)
		}
	}
	return states
}

func assistantTexts(events []session.Event) []string {
	var texts []string
	for _, event := range events {
		if got, ok := event.(session.Block); ok && got.Kind == session.BlockText && got.Role == "assistant" {
			texts = append(texts, got.Text)
		}
	}
	return texts
}

// harnesses opens each supported harness through its production driver.
func harnesses() map[string]func(*testing.T, func(context.Context, Request) (Reply, error)) conversation {
	return map[string]func(*testing.T, func(context.Context, Request) (Reply, error)) conversation{
		"claude": func(t *testing.T, turn func(context.Context, Request) (Reply, error)) conversation {
			t.Helper()
			return openClaude(t, claudeConfig(t), turn)
		},
		"codex": func(t *testing.T, turn func(context.Context, Request) (Reply, error)) conversation {
			t.Helper()
			return openCodex(
				t,
				codex.Config{Dir: t.TempDir(), Model: "fixture-codex", ReadOnly: true},
				codexLaunch(),
				turn,
			)
		},
	}
}

func TestMainRejectsUnknownHarness(t *testing.T) {
	t.Parallel()
	var out strings.Builder
	if err := Main(t.Context(), "gemini", strings.NewReader(""), &out, nil); err == nil {
		t.Fatal("unknown harness accepted")
	}
	if out.Len() != 0 {
		t.Fatalf("unknown harness wrote frames: %q", out.String())
	}
}

// A scripted failure is a failed turn the production driver reports as an error, answering the prompt, and the
// peer keeps serving until shutdown. The prompt never appears in the reported failure.
func TestScriptedFailureEndsTheTurnInError(t *testing.T) {
	t.Parallel()
	for name, open := range harnesses() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rec := &recorder{reply: Reply{Text: "fixture refusal", Fail: true}}
			c := open(t, rec.turn)
			if err := c.prompt("p1", fixturePrompt); err != nil {
				t.Fatal(err)
			}
			ended := only[session.TurnEnded](t, turnEvents(t, c.lines))
			if !ended.IsError || ended.Error != "fixture refusal" || !slices.Equal(ended.Answered, []string{"p1"}) ||
				ended.Unanswered != 0 {
				t.Fatalf("failed turn: %+v", ended)
			}
			if strings.Contains(ended.Error, fixturePrompt) || len(rec.requests()) != 1 {
				t.Fatalf("failure leaked the prompt or made %d requests", len(rec.requests()))
			}
			awaitCleanExit(t, c)
		})
	}
}

// When the backend cannot answer, the peer fails with that cause and never quotes the prompt.
func TestBackendErrorStopsThePeerWithoutThePrompt(t *testing.T) {
	t.Parallel()
	for name, open := range harnesses() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cause := errors.New("fixture backend unavailable")
			rec := &recorder{err: cause}
			c := open(t, rec.turn)
			if err := c.prompt("p1", fixturePrompt); err != nil {
				t.Fatal(err)
			}
			<-c.process.done
			err := c.process.err
			if !errors.Is(err, cause) {
				t.Fatalf("peer error %v, want %v", err, cause)
			}
			if strings.Contains(err.Error(), "PRIVATE-7f3a") {
				t.Fatal("peer error quotes the prompt")
			}
			if got := rec.requests(); len(got) != 1 || got[0].Prompt != fixturePrompt {
				t.Fatalf("backend saw %d requests", len(got))
			}
		})
	}
}
