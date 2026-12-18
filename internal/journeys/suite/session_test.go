package suite

import (
	"context"
	"errors"
	"os/exec"
	"strings"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/device"
)

// Both worlds intentionally claim the same session, device, repository and
// listener. Different replies and edits make any cross-talk observable.
const sessionID = "0123456789abcdef0123456789abcdef"

func session(harness string) journeys.Scenario {
	rt := new(runtime)
	prompt := "Write a greeting from " + harness
	return journeys.Scenario{
		Name: "runtime-" + harness, Smoke: harness == "claude",
		Required: []string{"registered", "exact-prompt", "scoped-tool", "reply", "git-before", "git-after"},
		Setup: func(ctx context.Context, rec journeys.Recorder) error {
			return rt.start(ctx, rec, func(_ context.Context, t *turn) (string, error) {
				rec.Emit(
					journeys.Event{
						Source:  "peer",
						Kind:    journeys.Prompt,
						Name:    "turn",
						Phase:   "start",
						Harness: t.Harness,
						Model:   t.Model,
						Role:    "director",
						Bytes:   len(t.Prompt),
						Data:    []byte(t.Prompt),
					},
				)
				if t.Caller != sessionID || t.Harness != harness || !strings.Contains(t.Prompt, prompt) {
					return "", errors.New("unexpected turn")
				}
				start := rec.Emit(
					journeys.Event{Source: "peer", Kind: journeys.Tool, Name: "step-list", Phase: "start"},
				)
				out, err := t.run("/bin/orrery", "tool", "step_list")
				if err != nil {
					return "", err
				}
				rec.Emit(
					journeys.Event{
						Source: "peer",
						Kind:   journeys.Tool,
						Cause:  start.ID,
						Name:   "step-list",
						Phase:  "end",
						Data:   out,
					},
				)
				if _, err := t.call([]byte("Hello "+harness+"\n"), "tee", "greeting"); err != nil {
					return "", err
				}
				if _, err := t.run("git", "add", "greeting"); err != nil {
					return "", err
				}
				if _, err := t.run("git", "commit", "-m", "Add a greeting"); err != nil {
					return "", err
				}
				rec.Emit(journeys.Event{Source: "peer", Kind: journeys.Prompt, Name: "turn", Phase: "end"})
				return "Written by " + harness, nil
			})
		},
		Actor: func(ctx context.Context, rec journeys.Recorder) error {
			git := func(name string, args ...string) error {
				cmd := exec.CommandContext(ctx, "git", args...)
				cmd.Dir = rt.Repo
				out, err := cmd.Output()
				if err == nil {
					rec.Emit(
						journeys.Event{Source: "observer", Kind: journeys.Command, Name: name, Phase: "end", Data: out},
					)
				}
				return err
			}
			if err := git("before", "ls-tree", "HEAD", "--", "greeting"); err != nil {
				return err
			}
			rec.Emit(journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: "start", Phase: "start"})
			resp, err := rt.client.Control.Start(
				ctx,
				connect.NewRequest(
					&v1.StartRequest{
						Id:      sessionID,
						Dir:     rt.Repo,
						Harness: harness,
						Model:   "fixture-" + harness,
						Prompt:  prompt,
					},
				),
			)
			if err != nil {
				return err
			}
			if resp.Msg.GetId() != sessionID {
				return errors.New("wrong session")
			}
			rec.Emit(journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: "start", Phase: "end"})
			rt.client.Close()
			rt.client, err = device.New(rt.URL, "journey-device")
			if err != nil {
				return err
			}
			if err := watch(ctx, rt.client, rec); err != nil {
				return err
			}
			return git("after", "show", "HEAD:greeting")
		},
		Verdict: func(events []journeys.Event) []journeys.Check { return sessionChecks(events, harness, prompt) },
		Cleanup: rt.close,
	}
}

func watch(ctx context.Context, c *device.Client, rec journeys.Recorder) error {
	stream, err := c.Sessions.WatchConversation(
		ctx,
		connect.NewRequest(&v1.SessionsWatchConversationRequest{Id: sessionID}),
	)
	if err != nil {
		return err
	}
	defer stream.Close()
	for stream.Receive() {
		msg := stream.Msg()
		if msg.GetTranscript() != sessionID {
			return errors.New("unexpected transcript")
		}
		switch msg.GetState().GetSession().GetState() {
		case "failed", "interrupted":
			rec.Emit(journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: "session", Outcome: "failed"})
			return errors.New("session failed before reply")
		}
		seen := false
		for _, item := range msg.GetItems() {
			if item.GetKind() == "reply" {
				rec.Emit(
					journeys.Event{
						Source: "owner",
						Kind:   journeys.Protocol,
						Name:   "reply",
						Phase:  "end",
						Data:   []byte(item.GetText()),
					},
				)
				seen = true
			}
		}
		if seen {
			return nil
		}
	}
	return errors.Join(stream.Err(), errors.New("stream ended before reply"))
}

func sessionChecks(events []journeys.Event, harness, prompt string) []journeys.Check {
	unique := func(name, phase string, match func(journeys.Event) bool) bool {
		count := 0
		for _, e := range events {
			if e.Name == name && e.Phase == phase {
				if match != nil && !match(e) {
					return false
				}
				count++
			}
		}
		return count == 1
	}
	got := func(name, want string) bool {
		return unique(name, "end", func(e journeys.Event) bool { return string(e.Data) == want })
	}
	return []journeys.Check{
		{Name: "registered", Pass: unique("register", "end", nil) && unique("start", "end", nil)},
		{Name: "exact-prompt", Pass: unique("turn", "start", func(e journeys.Event) bool {
			return e.Harness == harness && e.Bytes > 0 && strings.Count(string(e.Data), prompt) == 1
		}) && unique("turn", "end", nil)},
		{
			Name: "scoped-tool",
			Pass: unique("step-list", "start", nil) && got("step-list", "This session started no steps.\n"),
		},
		{Name: "reply", Pass: got("reply", "Written by "+harness)},
		{Name: "git-before", Pass: got("before", "")},
		{Name: "git-after", Pass: got("after", "Hello "+harness+"\n")},
	}
}
